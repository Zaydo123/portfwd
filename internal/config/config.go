package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// PortForward represents a single port or port range to forward.
// Format examples: "8080", "8080:8080", "3000-3005", "3000-3005:4000-4005"
type PortForward struct {
	// Local port or range start
	LocalStart int `json:"local_start"`
	LocalEnd   int `json:"local_end"` // 0 means same as LocalStart (single port)

	// Remote port or range start
	RemoteStart int `json:"remote_start"`
	RemoteEnd   int `json:"remote_end"` // 0 means same as RemoteStart (single port)
}

// ExpandPorts returns all individual local->remote port pairs from this forward rule.
func (pf PortForward) ExpandPorts() [][2]int {
	localEnd := pf.LocalEnd
	if localEnd == 0 {
		localEnd = pf.LocalStart
	}
	remoteEnd := pf.RemoteEnd
	if remoteEnd == 0 {
		remoteEnd = pf.RemoteStart
	}

	count := localEnd - pf.LocalStart + 1
	pairs := make([][2]int, 0, count)
	for i := 0; i < count; i++ {
		pairs = append(pairs, [2]int{pf.LocalStart + i, pf.RemoteStart + i})
	}
	return pairs
}

// String returns a human-readable representation.
func (pf PortForward) String() string {
	localEnd := pf.LocalEnd
	if localEnd == 0 {
		localEnd = pf.LocalStart
	}
	remoteEnd := pf.RemoteEnd
	if remoteEnd == 0 {
		remoteEnd = pf.RemoteStart
	}

	if pf.LocalStart == localEnd {
		if pf.LocalStart == pf.RemoteStart {
			return fmt.Sprintf("%d", pf.LocalStart)
		}
		return fmt.Sprintf("%d:%d", pf.LocalStart, pf.RemoteStart)
	}
	if pf.LocalStart == pf.RemoteStart && localEnd == remoteEnd {
		return fmt.Sprintf("%d-%d", pf.LocalStart, localEnd)
	}
	return fmt.Sprintf("%d-%d:%d-%d", pf.LocalStart, localEnd, pf.RemoteStart, remoteEnd)
}

// Session represents a saved SSH session with port forwards.
type Session struct {
	Name     string        `json:"name"`
	Host     string        `json:"host"`
	Port     int           `json:"port"`
	User     string        `json:"user"`
	KeyPath  string        `json:"key_path,omitempty"`
	Forwards []PortForward `json:"forwards"`
}

// Config is the top-level configuration persisted to disk.
type Config struct {
	Sessions []Session `json:"sessions"`
	path     string
}

// DefaultPath returns ~/.config/portfwd/config.json
func DefaultPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "portfwd", "config.json")
}

// Load reads the config from disk. Returns empty config if file doesn't exist.
func Load(path string) (*Config, error) {
	if path == "" {
		path = DefaultPath()
	}
	cfg := &Config{path: path}

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			cfg.Sessions = []Session{}
			return cfg, nil
		}
		return nil, fmt.Errorf("reading config: %w", err)
	}
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	cfg.path = path
	return cfg, nil
}

// Save writes the config to disk.
func (c *Config) Save() error {
	dir := filepath.Dir(c.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("creating config dir: %w", err)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling config: %w", err)
	}
	return os.WriteFile(c.path, data, 0600)
}

// AddSession adds or updates a session by name.
func (c *Config) AddSession(s Session) {
	for i, existing := range c.Sessions {
		if existing.Name == s.Name {
			c.Sessions[i] = s
			return
		}
	}
	c.Sessions = append(c.Sessions, s)
}

// RemoveSession removes a session by name.
func (c *Config) RemoveSession(name string) {
	for i, s := range c.Sessions {
		if s.Name == name {
			c.Sessions = append(c.Sessions[:i], c.Sessions[i+1:]...)
			return
		}
	}
}

// ParsePortForward parses a string like "8080", "8080:9090", "3000-3005", "3000-3005:4000-4005"
func ParsePortForward(s string) (PortForward, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return PortForward{}, fmt.Errorf("empty port forward spec")
	}

	parts := strings.SplitN(s, ":", 2)

	parseRange := func(r string) (int, int, error) {
		rangeParts := strings.SplitN(r, "-", 2)
		start, err := strconv.Atoi(strings.TrimSpace(rangeParts[0]))
		if err != nil {
			return 0, 0, fmt.Errorf("invalid port %q: %w", rangeParts[0], err)
		}
		if start < 1 || start > 65535 {
			return 0, 0, fmt.Errorf("port %d out of range", start)
		}
		if len(rangeParts) == 1 {
			return start, 0, nil // single port, end=0
		}
		end, err := strconv.Atoi(strings.TrimSpace(rangeParts[1]))
		if err != nil {
			return 0, 0, fmt.Errorf("invalid port %q: %w", rangeParts[1], err)
		}
		if end < 1 || end > 65535 {
			return 0, 0, fmt.Errorf("port %d out of range", end)
		}
		if end < start {
			return 0, 0, fmt.Errorf("range end %d < start %d", end, start)
		}
		return start, end, nil
	}

	localStart, localEnd, err := parseRange(parts[0])
	if err != nil {
		return PortForward{}, fmt.Errorf("local %w", err)
	}

	pf := PortForward{
		LocalStart:  localStart,
		LocalEnd:    localEnd,
		RemoteStart: localStart,
		RemoteEnd:   localEnd,
	}

	if len(parts) == 2 {
		remoteStart, remoteEnd, err := parseRange(parts[1])
		if err != nil {
			return PortForward{}, fmt.Errorf("remote %w", err)
		}
		pf.RemoteStart = remoteStart
		pf.RemoteEnd = remoteEnd

		// Validate range lengths match
		localCount := 1
		if pf.LocalEnd > 0 {
			localCount = pf.LocalEnd - pf.LocalStart + 1
		}
		remoteCount := 1
		if pf.RemoteEnd > 0 {
			remoteCount = pf.RemoteEnd - pf.RemoteStart + 1
		}
		if localCount != remoteCount {
			return PortForward{}, fmt.Errorf("local range size (%d) != remote range size (%d)", localCount, remoteCount)
		}
	}

	return pf, nil
}
