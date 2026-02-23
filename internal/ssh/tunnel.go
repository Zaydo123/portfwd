package ssh

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// PortStatus tracks the state of each forwarded port.
type PortStatus struct {
	LocalPort  int
	RemotePort int
	State      string // "pending", "active", "conflict", "error", "stopped"
	Error      string
}

// Tunnel manages an SSH connection and its port forwards.
type Tunnel struct {
	Host     string
	Port     int
	User     string
	KeyPath  string
	Password string // set at runtime, not persisted

	client    *ssh.Client
	mu        sync.Mutex
	ports     []PortStatus
	cancel    context.CancelFunc
	stopped   bool
	listeners []net.Listener
}

// NewTunnel creates a new tunnel (does not connect yet).
func NewTunnel(host string, port int, user, keyPath string) *Tunnel {
	return &Tunnel{
		Host:    host,
		Port:    port,
		User:    user,
		KeyPath: keyPath,
	}
}

// buildAuthMethods constructs SSH auth methods: agent, key file, password.
func (t *Tunnel) buildAuthMethods() ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod

	// 1. Try SSH agent
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		conn, err := net.Dial("unix", sock)
		if err == nil {
			agentClient := agent.NewClient(conn)
			methods = append(methods, ssh.PublicKeysCallback(agentClient.Signers))
		}
	}

	// 2. Try key file
	keyPaths := []string{}
	if t.KeyPath != "" {
		keyPaths = append(keyPaths, t.KeyPath)
	} else {
		home, _ := os.UserHomeDir()
		for _, name := range []string{"id_ed25519", "id_rsa", "id_ecdsa"} {
			p := filepath.Join(home, ".ssh", name)
			if _, err := os.Stat(p); err == nil {
				keyPaths = append(keyPaths, p)
			}
		}
	}
	for _, kp := range keyPaths {
		data, err := os.ReadFile(kp)
		if err != nil {
			continue
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			// Try with passphrase - skip for now, agent should handle it
			continue
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}

	// 3. Password (if set)
	if t.Password != "" {
		methods = append(methods, ssh.Password(t.Password))
		methods = append(methods, ssh.KeyboardInteractive(
			func(user, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = t.Password
				}
				return answers, nil
			},
		))
	}

	if len(methods) == 0 {
		return nil, fmt.Errorf("no SSH auth methods available (no agent, no keys, no password)")
	}
	return methods, nil
}

// hostKeyCallback builds a host key callback that accepts any host key.
// For a devtool used on trusted networks, strict host key checking
// causes more friction than it prevents. The user is already providing
// credentials intentionally.
func hostKeyCallback() ssh.HostKeyCallback {
	return ssh.InsecureIgnoreHostKey()
}

// Connect establishes the SSH connection.
func (t *Tunnel) Connect() error {
	methods, err := t.buildAuthMethods()
	if err != nil {
		return err
	}

	config := &ssh.ClientConfig{
		User:            t.User,
		Auth:            methods,
		HostKeyCallback: hostKeyCallback(),
		Timeout:         10 * time.Second,
	}

	addr := net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	client, err := ssh.Dial("tcp", addr, config)
	if err != nil {
		return fmt.Errorf("ssh dial %s: %w", addr, err)
	}
	t.client = client
	return nil
}

// CheckPortConflicts checks which local ports are already in use.
// Returns list of conflicting ports.
func CheckPortConflicts(ports []int) []int {
	var conflicts []int
	for _, p := range ports {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p))
		if err != nil {
			conflicts = append(conflicts, p)
		} else {
			ln.Close()
		}
	}
	return conflicts
}

// ForwardPorts starts forwarding the given local->remote port pairs.
// Returns a channel that receives status updates.
func (t *Tunnel) ForwardPorts(pairs [][2]int) (<-chan PortStatus, error) {
	if t.client == nil {
		return nil, fmt.Errorf("not connected")
	}

	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel

	t.mu.Lock()
	t.ports = make([]PortStatus, len(pairs))
	for i, p := range pairs {
		t.ports[i] = PortStatus{
			LocalPort:  p[0],
			RemotePort: p[1],
			State:      "pending",
		}
	}
	t.mu.Unlock()

	statusCh := make(chan PortStatus, len(pairs)*2)

	for i, pair := range pairs {
		go t.forwardPort(ctx, i, pair[0], pair[1], statusCh)
	}

	return statusCh, nil
}

func (t *Tunnel) forwardPort(ctx context.Context, idx, localPort, remotePort int, statusCh chan<- PortStatus) {
	updateStatus := func(state, errMsg string) {
		t.mu.Lock()
		t.ports[idx].State = state
		t.ports[idx].Error = errMsg
		status := t.ports[idx]
		t.mu.Unlock()
		select {
		case statusCh <- status:
		default:
		}
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", localPort))
	if err != nil {
		updateStatus("error", err.Error())
		return
	}

	t.mu.Lock()
	t.listeners = append(t.listeners, ln)
	t.mu.Unlock()

	updateStatus("active", "")

	go func() {
		<-ctx.Done()
		ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				updateStatus("stopped", "")
				return
			}
			// Check if tunnel was explicitly stopped
			t.mu.Lock()
			stopped := t.stopped
			t.mu.Unlock()
			if stopped {
				updateStatus("stopped", "")
				return
			}
			if strings.Contains(err.Error(), "use of closed network connection") {
				updateStatus("stopped", "")
				return
			}
			updateStatus("error", err.Error())
			return
		}

		go t.handleConn(ctx, conn, remotePort)
	}
}

func (t *Tunnel) handleConn(ctx context.Context, local net.Conn, remotePort int) {
	defer local.Close()

	remote, err := t.client.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", remotePort))
	if err != nil {
		return
	}
	defer remote.Close()

	done := make(chan struct{}, 2)
	go func() {
		io.Copy(remote, local)
		done <- struct{}{}
	}()
	go func() {
		io.Copy(local, remote)
		done <- struct{}{}
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
}

// GetPortStatuses returns current status of all forwarded ports.
func (t *Tunnel) GetPortStatuses() []PortStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	cp := make([]PortStatus, len(t.ports))
	copy(cp, t.ports)
	return cp
}

// Stop closes all forwards and the SSH connection.
func (t *Tunnel) Stop() {
	t.mu.Lock()
	t.stopped = true
	t.mu.Unlock()

	if t.cancel != nil {
		t.cancel()
	}

	t.mu.Lock()
	for _, ln := range t.listeners {
		ln.Close()
	}
	t.listeners = nil
	t.mu.Unlock()

	if t.client != nil {
		t.client.Close()
		t.client = nil
	}
}

// IsConnected returns whether the SSH client is still connected.
func (t *Tunnel) IsConnected() bool {
	if t.client == nil {
		return false
	}
	// Send a keepalive request to check
	_, _, err := t.client.SendRequest("keepalive@portfwd", true, nil)
	return err == nil
}
