# dockertui

A cross-platform Terminal UI for managing Docker containers, images, networks, and volumes.

> Security notice: `dockertui` accesses the Docker API, and a local Docker socket generally carries root-equivalent privileges on the host. Run it strictly as a local CLI tool and never expose it remotely as root. Remote Docker endpoints must use TLS.

## Features

- Container lifecycle: list, start, stop, restart, remove, inspect
- Interactive container shell (`e`) via exec, plus one-shot command capture
- Non-TTY/TTY logs with `stdcopy` demultiplexing, follow mode, and bounded buffering
- Live CPU, memory, network, block I/O, and PID statistics
- Image, network, and volume lists with removal and prune
- Image pull with streamed progress and in-stream error reporting
- Multi-host profiles with lazy clients and safe switching
- Docker event notifications with resource-list refresh
- Search filters, confirmation dialogs, help, and configurable keybindings

## Build and test

```bash
make build      # CGO_ENABLED=0 binary at bin/dockertui
make test-race  # Unit tests with the race detector
make vet        # go vet ./...
make fmt-check  # Verify gofmt formatting
```

Optional real-daemon smoke tests. These are read-only: they list resources, tail logs, subscribe to events without mutating anything, and the exec test runs `sh -c echo ...` / `stty size` inside a container that is **already running** (it never creates or removes containers, and skips when no running container exists):

```bash
DOCKER_INTEGRATION=1 go test -race -run TestIntegration ./internal/dockerx/
```

The exec suite covers one-shot output capture, shell detection, and interactive resize — after `Resize(30, 100)` the container's own `stty size` must report `30 100`.

## Run

```bash
./bin/dockertui
./bin/dockertui --host prod
./bin/dockertui --config /path/to/config.yaml
```

When no configuration file exists, dockertui uses safe defaults and probes the platform-appropriate local Docker endpoint.

## Configuration

Default path: `~/.config/dockertui/config.yaml` (or the platform equivalent returned by `os.UserConfigDir`).

```yaml
default_host: local
refresh_interval: 2s
auto_start_docker: false
exec_detach_keys: "ctrl+],esc"

hosts:
  # Empty URL: detect DOCKER_HOST, then common local socket/npipe locations.
  - name: local
    url: ""

  # Explicit local endpoint. TLS fields must be omitted for unix:// / npipe://.
  - name: desktop
    url: unix:///var/run/docker.sock

  # Remote endpoint: TLS is mandatory and all certificate files must exist.
  - name: prod
    url: tcp://10.0.0.5:2376
    tls: true
    tls_ca: /path/to/ca.pem
    tls_cert: /path/to/client-cert.pem
    tls_key: /path/to/client-key.pem

theme: {}
keybindings: {}
```

Host switching is available in the TUI with `h`. Clients are created lazily; switching succeeds only after the new daemon answers `Ping`. A failed switch leaves the previous host active.

### Keybindings

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Next/previous resource tab; in container details, next/previous detail tab |
| `j` / `k`, arrows | Move or scroll |
| `g` / `G` | First/last item |
| `Enter` | Open details |
| `h` | Host picker |
| `E` | Reconnect/toggle Docker event notifications |
| `/` | Filter current list |
| `s`, `S`/`x`, `r`, `d` | Start, stop, restart, remove container |
| `l`, `t` | Container logs/stats |
| `e` | Container exec: empty line = interactive shell (probing `/bin/bash`, `/bin/sh`, ...); one word = TTY program; several words = one-shot command shown in the TUI |
| `P` | Pull image (Images tab) |
| `p` | Prune current resource; on the Containers tab opens the system-prune checklist (Volumes default off) |
| `n` | Create a network or volume (Networks/Volumes tab) |
| `b` | Build an image (Images tab) |
| `T` | Tag the selected image (Images tab) |
| `D` | Fetch disk usage and backfill real sizes |
| `PgUp` / `PgDn` | Page through long lists |
| `R` / `Ctrl+R` | Refresh current list |
| `?` | Help |
| `Esc` / `q` | Back/close/quit depending on context |
| `Ctrl+C` | Force quit |

Mouse is supported in the list views: click a row to select it, click a tab to switch, and scroll to move the cursor. Mouse events are ignored while any modal, form, or prompt is open.

## Container exec

`e` on the Containers tab (or in the container detail view) opens a command prompt:

- **Empty line + Enter** probes the container for a shell (`$SHELL` if absolute, then `/bin/bash`, `/bin/sh`, `/usr/bin/bash`, `/usr/bin/sh`, `sh`) and hands the terminal over to an interactive session. distroless images report a clear error and suggest a fallback such as `/bin/busybox sh`.
- **One word** (for example `bash`, `top`, `psql`) starts that program in a TTY session.
- **Several words** (for example `ls -la /`) runs the command without a TTY and shows stdout/stderr in a scrollable overlay with the exit code.

While a session is live the TUI is fully suspended (`tea.Exec`), raw mode and `SIGWINCH` handling belong to the session, and Docker event notifications plus log/stats streams are paused; they resume when the terminal comes back.

Detach keys default to `Ctrl+]` anywhere, plus a *standalone* `Esc` (escape sequences such as arrow keys and `Alt+key` still reach the container). Configure them with:

```yaml
# Ctrl+] only, so Esc stays usable inside vim/less
exec_detach_keys: "ctrl+]"
```

Supported names: `ctrl+]`, `ctrl+^`, `ctrl+\`, `esc`.


Custom keys are configured with the existing `keybindings` map. Phase 3 adds host/event keys, and Phase 4A adds create/build/tag/disk-usage/pagination:

```yaml
keybindings:
  switch_host: "ctrl+h"
  events_toggle: "ctrl+e"
  exec: "e"
  create: "n"
  build: "b"
  tag: "T"
  disk_usage: "D"
  page_up: "pgup"
  page_down: "pgdown"
```

Comma-separated keys are supported, for example `switch_host: "h,ctrl+h"`.

## Docker events

After a successful host connection, dockertui subscribes to Docker Events. Common container/image/network/volume events produce toast notifications and refresh the corresponding loaded list. If the event stream ends or fails, dockertui does not spin in a reconnect loop; press `E` or reconnect by switching hosts.
