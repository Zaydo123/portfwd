package tui

import (
	"fmt"
	"portfwd/internal/config"
	"portfwd/internal/ssh"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// View states
type viewState int

const (
	viewSessionList viewState = iota
	viewAddSession
	viewEditSession
	viewForwarding
	viewConflict
	viewPassword
)

// Form field indices for add/edit
const (
	fieldName = iota
	fieldHost
	fieldPort
	fieldUser
	fieldKeyPath
	fieldForwards
	fieldCount
)

var fieldLabels = [fieldCount]string{
	"Name", "Host", "SSH Port", "User", "Key Path", "Forwards",
}

var fieldPlaceholders = [fieldCount]string{
	"my-server", "192.168.1.100", "22", "root", "~/.ssh/id_ed25519 (optional)", "8080, 3000-3005, 9090:9091",
}

// Messages
type tickMsg time.Time
type connectResultMsg struct{ err error }
type forwardStatusMsg ssh.PortStatus

// Model is the main bubbletea model.
type Model struct {
	cfg    *config.Config
	view   viewState
	width  int
	height int

	// Session list
	cursor   int
	sessions []config.Session

	// Form fields
	formFields [fieldCount]string
	formCursor int
	editIdx    int // -1 for new

	// Password input
	passwordInput string
	passwordFor   int // session index

	// Active forwarding
	tunnel        *ssh.Tunnel
	portStatuses  []ssh.PortStatus
	activeSession *config.Session
	statusTick    bool

	// Conflict handling
	conflicts      []int
	allPairs       [][2]int
	conflictChoice int // 0=skip conflicts, 1=cancel

	// Error/info flash
	flash    string
	flashErr bool
}

// NewModel creates the initial model.
func NewModel(cfg *config.Config) Model {
	return Model{
		cfg:      cfg,
		view:     viewSessionList,
		sessions: cfg.Sessions,
		editIdx:  -1,
	}
}

// Init starts the TUI.
func (m Model) Init() tea.Cmd {
	return nil
}

// Update handles all messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyMsg:
		// Global quit
		if msg.String() == "ctrl+c" {
			if m.tunnel != nil {
				m.tunnel.Stop()
			}
			return m, tea.Quit
		}

		switch m.view {
		case viewSessionList:
			return m.updateSessionList(msg)
		case viewAddSession, viewEditSession:
			return m.updateForm(msg)
		case viewForwarding:
			return m.updateForwarding(msg)
		case viewConflict:
			return m.updateConflict(msg)
		case viewPassword:
			return m.updatePassword(msg)
		}

	case connectResultMsg:
		if msg.err != nil {
			m.flash = fmt.Sprintf("Connection failed: %s", msg.err)
			m.flashErr = true
			m.view = viewSessionList
			return m, nil
		}
		// Connected, now check conflicts and start forwarding
		return m.startForwarding()

	case forwardStatusMsg:
		status := ssh.PortStatus(msg)
		m.updatePortStatus(status)
		return m, nil

	case tickMsg:
		if m.view == viewForwarding && m.tunnel != nil {
			m.portStatuses = m.tunnel.GetPortStatuses()
			return m, tickCmd()
		}
		return m, nil
	}

	return m, nil
}

func tickCmd() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// View renders the UI.
func (m Model) View() string {
	switch m.view {
	case viewSessionList:
		return m.viewSessionListView()
	case viewAddSession, viewEditSession:
		return m.viewFormView()
	case viewForwarding:
		return m.viewForwardingView()
	case viewConflict:
		return m.viewConflictView()
	case viewPassword:
		return m.viewPasswordView()
	default:
		return "Unknown view"
	}
}

// === Session List View ===

func (m Model) viewSessionListView() string {
	var b strings.Builder

	b.WriteString(titleStyle.Render("  portfwd") + "\n")
	b.WriteString(mutedStyle.Render("  SSH Port Forwarding Manager") + "\n\n")

	if m.flash != "" {
		style := successStyle
		if m.flashErr {
			style = dangerStyle
		}
		b.WriteString("  " + style.Render(m.flash) + "\n\n")
	}

	if len(m.sessions) == 0 {
		b.WriteString(mutedStyle.Render("  No sessions configured. Press 'a' to add one.") + "\n")
	} else {
		for i, s := range m.sessions {
			cursor := "  "
			style := normalStyle
			if i == m.cursor {
				cursor = "> "
				style = selectedStyle
			}

			portCount := 0
			for _, f := range s.Forwards {
				portCount += len(f.ExpandPorts())
			}

			line := fmt.Sprintf("%s%-16s %s@%s:%d  (%d ports)",
				cursor, s.Name, s.User, s.Host, s.Port, portCount)
			b.WriteString(style.Render(line) + "\n")

			// Show port summary on selected
			if i == m.cursor && len(s.Forwards) > 0 {
				fwds := make([]string, len(s.Forwards))
				for j, f := range s.Forwards {
					fwds[j] = f.String()
				}
				b.WriteString(mutedStyle.Render("    ports: "+strings.Join(fwds, ", ")) + "\n")
			}
		}
	}

	b.WriteString("\n")
	b.WriteString(helpStyle.Render("  enter connect  a add  e edit  d delete  q quit"))

	return b.String()
}

func (m Model) updateSessionList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.flash = ""

	switch msg.String() {
	case "q", "esc":
		return m, tea.Quit

	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}

	case "down", "j":
		if m.cursor < len(m.sessions)-1 {
			m.cursor++
		}

	case "a":
		m.view = viewAddSession
		m.editIdx = -1
		m.formFields = [fieldCount]string{"", "", "22", "", "", ""}
		m.formCursor = 0

	case "e":
		if len(m.sessions) > 0 {
			s := m.sessions[m.cursor]
			m.view = viewEditSession
			m.editIdx = m.cursor
			fwds := make([]string, len(s.Forwards))
			for i, f := range s.Forwards {
				fwds[i] = f.String()
			}
			m.formFields = [fieldCount]string{
				s.Name,
				s.Host,
				fmt.Sprintf("%d", s.Port),
				s.User,
				s.KeyPath,
				strings.Join(fwds, ", "),
			}
			m.formCursor = 0
		}

	case "d":
		if len(m.sessions) > 0 {
			name := m.sessions[m.cursor].Name
			m.cfg.RemoveSession(name)
			m.cfg.Save()
			m.sessions = m.cfg.Sessions
			if m.cursor >= len(m.sessions) && m.cursor > 0 {
				m.cursor--
			}
			m.flash = fmt.Sprintf("Deleted session '%s'", name)
			m.flashErr = false
		}

	case "enter":
		if len(m.sessions) > 0 {
			m.passwordFor = m.cursor
			m.passwordInput = ""
			m.view = viewPassword
		}
	}

	return m, nil
}

// === Password View ===

func (m Model) viewPasswordView() string {
	var b strings.Builder
	s := m.sessions[m.passwordFor]

	b.WriteString(titleStyle.Render("  Connect to "+s.Name) + "\n\n")
	b.WriteString(normalStyle.Render(fmt.Sprintf("  %s@%s:%d", s.User, s.Host, s.Port)) + "\n\n")
	b.WriteString(inputLabelStyle.Render("  Password: "))
	b.WriteString(normalStyle.Render(strings.Repeat("*", len(m.passwordInput))+"_") + "\n")
	b.WriteString(mutedStyle.Render("\n  Enter password (leave empty for key/agent auth)") + "\n")
	b.WriteString(helpStyle.Render("  enter connect  esc cancel"))

	return b.String()
}

func (m Model) updatePassword(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.view = viewSessionList
		return m, nil

	case "enter":
		s := m.sessions[m.passwordFor]
		m.activeSession = &s
		m.tunnel = ssh.NewTunnel(s.Host, s.Port, s.User, s.KeyPath)
		m.tunnel.Password = m.passwordInput
		m.passwordInput = ""

		m.flash = "Connecting..."
		m.flashErr = false
		m.view = viewForwarding
		m.portStatuses = nil

		return m, func() tea.Msg {
			err := m.tunnel.Connect()
			return connectResultMsg{err: err}
		}

	case "backspace":
		if len(m.passwordInput) > 0 {
			m.passwordInput = m.passwordInput[:len(m.passwordInput)-1]
		}

	default:
		if len(msg.String()) == 1 {
			m.passwordInput += msg.String()
		}
	}

	return m, nil
}

// === Form View (Add/Edit) ===

func (m Model) viewFormView() string {
	var b strings.Builder

	title := "Add Session"
	if m.view == viewEditSession {
		title = "Edit Session"
	}
	b.WriteString(titleStyle.Render("  "+title) + "\n\n")

	for i := 0; i < fieldCount; i++ {
		cursor := "  "
		if i == m.formCursor {
			cursor = "> "
		}

		label := inputLabelStyle.Render(fieldLabels[i] + ":")
		value := m.formFields[i]
		if value == "" {
			value = mutedStyle.Render(fieldPlaceholders[i])
		} else if i == m.formCursor {
			value = selectedStyle.Render(value + "_")
		} else {
			value = normalStyle.Render(value)
		}

		b.WriteString(cursor + label + " " + value + "\n")
	}

	b.WriteString("\n")
	if m.formFields[fieldForwards] != "" {
		b.WriteString(mutedStyle.Render("  Format: port, local:remote, start-end, start-end:rstart-rend") + "\n")
	}
	b.WriteString(helpStyle.Render("  tab/shift+tab navigate  enter save  esc cancel"))

	return b.String()
}

func (m Model) updateForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.view = viewSessionList
		return m, nil

	case "tab", "down":
		m.formCursor = (m.formCursor + 1) % fieldCount

	case "shift+tab", "up":
		m.formCursor = (m.formCursor - 1 + fieldCount) % fieldCount

	case "enter":
		return m.saveForm()

	case "backspace":
		f := m.formFields[m.formCursor]
		if len(f) > 0 {
			m.formFields[m.formCursor] = f[:len(f)-1]
		}

	default:
		if len(msg.String()) == 1 {
			m.formFields[m.formCursor] += msg.String()
		}
	}

	return m, nil
}

func (m Model) saveForm() (tea.Model, tea.Cmd) {
	name := strings.TrimSpace(m.formFields[fieldName])
	host := strings.TrimSpace(m.formFields[fieldHost])
	portStr := strings.TrimSpace(m.formFields[fieldPort])
	user := strings.TrimSpace(m.formFields[fieldUser])
	keyPath := strings.TrimSpace(m.formFields[fieldKeyPath])
	fwdStr := strings.TrimSpace(m.formFields[fieldForwards])

	if name == "" || host == "" || user == "" {
		m.flash = "Name, host, and user are required"
		m.flashErr = true
		return m, nil
	}

	port := 22
	if portStr != "" {
		fmt.Sscanf(portStr, "%d", &port)
	}

	var forwards []config.PortForward
	if fwdStr != "" {
		parts := strings.Split(fwdStr, ",")
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			pf, err := config.ParsePortForward(p)
			if err != nil {
				m.flash = fmt.Sprintf("Invalid forward '%s': %s", p, err)
				m.flashErr = true
				return m, nil
			}
			forwards = append(forwards, pf)
		}
	}

	session := config.Session{
		Name:     name,
		Host:     host,
		Port:     port,
		User:     user,
		KeyPath:  keyPath,
		Forwards: forwards,
	}

	m.cfg.AddSession(session)
	if err := m.cfg.Save(); err != nil {
		m.flash = fmt.Sprintf("Failed to save: %s", err)
		m.flashErr = true
		return m, nil
	}

	m.sessions = m.cfg.Sessions
	m.view = viewSessionList
	m.flash = fmt.Sprintf("Saved session '%s'", name)
	m.flashErr = false

	return m, nil
}

// === Forwarding View ===

func (m Model) startForwarding() (tea.Model, tea.Cmd) {
	if m.activeSession == nil || m.tunnel == nil {
		return m, nil
	}

	// Collect all port pairs
	var allPairs [][2]int
	for _, fwd := range m.activeSession.Forwards {
		allPairs = append(allPairs, fwd.ExpandPorts()...)
	}

	if len(allPairs) == 0 {
		m.flash = "No ports configured for this session"
		m.flashErr = true
		m.view = viewSessionList
		m.tunnel.Stop()
		return m, nil
	}

	// Check for conflicts
	localPorts := make([]int, len(allPairs))
	for i, p := range allPairs {
		localPorts[i] = p[0]
	}
	conflicts := ssh.CheckPortConflicts(localPorts)

	if len(conflicts) > 0 {
		m.conflicts = conflicts
		m.allPairs = allPairs
		m.conflictChoice = 0
		m.view = viewConflict
		return m, nil
	}

	return m.doForward(allPairs)
}

func (m Model) doForward(pairs [][2]int) (tea.Model, tea.Cmd) {
	m.view = viewForwarding
	m.flash = ""

	statusCh, err := m.tunnel.ForwardPorts(pairs)
	if err != nil {
		m.flash = fmt.Sprintf("Forward error: %s", err)
		m.flashErr = true
		m.view = viewSessionList
		return m, nil
	}

	// Start reading statuses
	cmds := []tea.Cmd{tickCmd()}

	// Drain initial statuses
	go func() {
		for range statusCh {
			// statuses are read via GetPortStatuses on tick
		}
	}()

	m.portStatuses = m.tunnel.GetPortStatuses()
	return m, tea.Batch(cmds...)
}

func (m *Model) updatePortStatus(status ssh.PortStatus) {
	for i, ps := range m.portStatuses {
		if ps.LocalPort == status.LocalPort {
			m.portStatuses[i] = status
			return
		}
	}
}

func (m Model) viewForwardingView() string {
	var b strings.Builder

	name := ""
	if m.activeSession != nil {
		name = m.activeSession.Name
	}

	b.WriteString(titleStyle.Render("  portfwd - "+name) + "\n")

	if m.flash != "" {
		style := successStyle
		if m.flashErr {
			style = dangerStyle
		}
		b.WriteString("  " + style.Render(m.flash) + "\n")
	}

	connected := "connected"
	connStyle := successStyle
	if m.tunnel != nil && !m.tunnel.IsConnected() {
		connected = "disconnected"
		connStyle = dangerStyle
	}
	b.WriteString("  " + statusBarStyle.Render("Status: ") + connStyle.Render(connected) + "\n\n")

	if len(m.portStatuses) == 0 {
		b.WriteString(mutedStyle.Render("  Starting port forwards...") + "\n")
	} else {
		b.WriteString(subtitleStyle.Render("  LOCAL       REMOTE      STATUS") + "\n")
		for _, ps := range m.portStatuses {
			var stateStyle lipgloss.Style
			var indicator string
			switch ps.State {
			case "active":
				stateStyle = successStyle
				indicator = "●"
			case "pending":
				stateStyle = warningStyle
				indicator = "○"
			case "error":
				stateStyle = dangerStyle
				indicator = "✗"
			case "conflict":
				stateStyle = warningStyle
				indicator = "!"
			case "stopped":
				stateStyle = mutedStyle
				indicator = "■"
			default:
				stateStyle = mutedStyle
				indicator = "?"
			}

			line := fmt.Sprintf("  %-10d  %-10d  %s %s",
				ps.LocalPort, ps.RemotePort,
				indicator, ps.State)
			if ps.Error != "" {
				line += " - " + ps.Error
			}
			b.WriteString(stateStyle.Render(line) + "\n")
		}
	}

	b.WriteString(helpStyle.Render("\n  q/esc disconnect and return"))
	return b.String()
}

func (m Model) updateForwarding(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc":
		if m.tunnel != nil {
			m.tunnel.Stop()
			m.tunnel = nil
		}
		m.view = viewSessionList
		m.flash = "Disconnected"
		m.flashErr = false
		m.activeSession = nil
		m.portStatuses = nil
	}
	return m, nil
}

// === Conflict View ===

func (m Model) viewConflictView() string {
	var b strings.Builder

	b.WriteString(titleStyle.Render("  Port Conflicts Detected") + "\n\n")
	b.WriteString(warningStyle.Render("  The following local ports are already in use:") + "\n\n")

	for _, p := range m.conflicts {
		b.WriteString(dangerStyle.Render(fmt.Sprintf("    ● port %d", p)) + "\n")
	}

	b.WriteString("\n")

	choices := []string{"Skip conflicting ports and continue", "Cancel and go back"}
	for i, c := range choices {
		cursor := "  "
		style := normalStyle
		if i == m.conflictChoice {
			cursor = "> "
			style = selectedStyle
		}
		b.WriteString(cursor + style.Render(c) + "\n")
	}

	b.WriteString(helpStyle.Render("\n  up/down select  enter confirm"))
	return b.String()
}

func (m Model) updateConflict(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.conflictChoice > 0 {
			m.conflictChoice--
		}
	case "down", "j":
		if m.conflictChoice < 1 {
			m.conflictChoice++
		}
	case "enter":
		if m.conflictChoice == 1 {
			// Cancel
			if m.tunnel != nil {
				m.tunnel.Stop()
				m.tunnel = nil
			}
			m.view = viewSessionList
			m.flash = "Cancelled"
			m.flashErr = false
			return m, nil
		}

		// Skip conflicts
		conflictSet := make(map[int]bool)
		for _, p := range m.conflicts {
			conflictSet[p] = true
		}
		var filtered [][2]int
		for _, pair := range m.allPairs {
			if !conflictSet[pair[0]] {
				filtered = append(filtered, pair)
			}
		}
		if len(filtered) == 0 {
			if m.tunnel != nil {
				m.tunnel.Stop()
				m.tunnel = nil
			}
			m.view = viewSessionList
			m.flash = "All ports conflicted, nothing to forward"
			m.flashErr = true
			return m, nil
		}
		return m.doForward(filtered)

	case "esc":
		if m.tunnel != nil {
			m.tunnel.Stop()
			m.tunnel = nil
		}
		m.view = viewSessionList
		return m, nil
	}
	return m, nil
}
