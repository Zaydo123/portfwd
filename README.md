# portfwd

A terminal UI for managing SSH port forwards. Save sessions with port configs, connect, and all your ports forward automatically.

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea).

## Install

```bash
go install github.com/anomalyco/portfwd@latest
```

Or build from source:

```bash
git clone https://github.com/anomalyco/portfwd.git
cd portfwd
go build -o portfwd .
```

## Usage

```bash
./portfwd
```

### Add a session

Press `a` to create a new session. Configure:

- **Name** — label for the session
- **Host** — remote IP or hostname
- **SSH Port** — defaults to 22
- **User** — SSH username
- **Key Path** — path to private key (optional, uses agent/default keys)
- **Forwards** — comma-separated port specs

### Port forward formats

| Format | Example | Description |
|---|---|---|
| Single port | `8080` | Forward local 8080 to remote 8080 |
| Mapped port | `8080:9090` | Forward local 8080 to remote 9090 |
| Port range | `3000-3005` | Forward local 3000-3005 to remote 3000-3005 |
| Mapped range | `3000-3005:4000-4005` | Forward local 3000-3005 to remote 4000-4005 |
| Mixed | `8080, 3000-3005, 9090:9091` | Combine any of the above |

### Connect

Select a session and press `enter`. Enter your password (or leave blank for key/agent auth). portfwd will:

1. Establish the SSH connection
2. Check if any local ports are already in use
3. If conflicts are found, pause and let you skip them or cancel
4. Forward all remaining ports

The forwarding view shows live status per port:

```
  portfwd - my-server
  Status: connected

  LOCAL       REMOTE      STATUS
  3000        3000        ● active
  3001        3001        ● active
  8080        8080        ● active
  5432        5432        ✗ error - address already in use
```

### Keybindings

| Key | Action |
|---|---|
| `enter` | Connect to selected session |
| `a` | Add session |
| `e` | Edit session |
| `d` | Delete session |
| `j/k` / arrows | Navigate |
| `tab` / `shift+tab` | Next/prev form field |
| `q` / `esc` | Back / disconnect |
| `ctrl+c` | Quit |

## Config

Sessions are saved to `~/.config/portfwd/config.json`. Example:

```json
{
  "sessions": [
    {
      "name": "my-server",
      "host": "192.168.1.100",
      "port": 22,
      "user": "ubuntu",
      "forwards": [
        { "local_start": 3000, "local_end": 3005, "remote_start": 3000, "remote_end": 3005 },
        { "local_start": 8080, "local_end": 0, "remote_start": 8080, "remote_end": 0 }
      ]
    }
  ]
}
```

## Auth

Tries in order:
1. SSH agent (`SSH_AUTH_SOCK`)
2. Key files (`~/.ssh/id_ed25519`, `id_rsa`, `id_ecdsa`) or custom path
3. Password / keyboard-interactive

## License

MIT
