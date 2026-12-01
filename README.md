# dockertui

A cross-platform Terminal UI for managing Docker containers, images, networks, and volumes.

> Security notice: `dockertui` accesses the Docker API, and a local Docker socket generally carries root-equivalent privileges on the host. Run it strictly as a local CLI tool and never expose it remotely as root. Remote Docker endpoints must use TLS.

## Features

- Container lifecycle: list, start, stop, restart, remove, inspect
- Interactive container shell (`e`) via exec, plus one-shot command capture
- Non-TTY/TTY logs with `stdcopy` demultiplexing, follow mode, and bounded buffering
- Live CPU, memory, network, block I/O, and PID statistics
- Image, network, and volume lists with removal and prune
- Run a container from an image (`r` on the Images tab): a form for name, ports, environment, mounts, restart policy, network, and entrypoint; creates and starts it detached
- Image pull with streamed progress and in-stream error reporting
- Multi-host profiles with lazy clients and safe switching
- Compose view: inspect a project's services and states, then `u` up / `d` down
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

# Optional Compose file for the `C` view. Empty auto-detects one in the startup
# directory; a relative path also resolves against that directory.
compose_file: ""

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
| `C` | Compose overlay: list services, `u` up, `d` down |
| `P` | Pull image (Images tab) |
| `p` | Prune current resource; on the Containers tab opens the system-prune checklist (Volumes default off) |
| `n` | Create a network or volume (Networks/Volumes tab) |
| `b` | Build an image (Images tab) |
| `T` | Tag the selected image (Images tab) |
| `D` | Fetch disk usage and backfill real sizes |
| `r` | Context-dependent: restarts the selected container (Containers tab), opens the run form for the selected image (Images tab; name, ports, env, mounts, restart, network, entrypoint, then creates and starts it detached), and retries the connection probe on the daemon error page. |
| `PgUp` / `PgDn` | Page through long lists |
| `R` / `Ctrl+R` | Refresh current list |
| `?` | Help |
| `Esc` / `q` | Back/close/quit depending on context |
| `Ctrl+C` | Force quit |

Mouse is supported in the list views: click a row to select it, click a tab to switch, and scroll to move the cursor. Mouse events are ignored while any modal, form, or prompt is open.

## Run container

`r` on the Images tab opens a centered form and creates the container with `docker run -d` semantics (create, then start):

| Field | Syntax | Default |
|---|---|---|
| Name | any container name | empty = daemon-generated |
| Ports | `[host:]container[/tcp\|udp\|sctp]`, comma-separated | empty |
| Environment | `KEY=VALUE`, comma-separated | empty |
| Mounts | `source:target[:ro\|rw]`, comma-separated | empty |
| restart | `no`, `always`, `unless-stopped`, `on-failure[:N]` | `no` |
| Network | network name | daemon default |
| entrypoint | space-separated executable and args | image default |

`Tab` / `Shift+Tab` cycle fields, `Enter` submits, `Esc` cancels. Invalid fields are reported inline and focus jumps to the field that needs fixing; the daemon's own errors (missing network, port already allocated, bad mount) keep the form open so parameters can be corrected and resubmitted. On success the container list opens with the new container highlighted; if create succeeds but start fails, the container is highlighted with an explicit "created but not started" toast.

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


Custom keys are configured with the existing `keybindings` map. Phase 3 adds host/event keys, Phase 4A adds create/build/tag/disk-usage/pagination, and Phase 4B adds exec/compose:

```yaml
keybindings:
  switch_host: "ctrl+h"
  events_toggle: "ctrl+e"
  exec: "e"
  compose: "C"
  create: "n"
  build: "b"
  tag: "T"
  disk_usage: "D"
  page_up: "pgup"
  page_down: "pgdown"
```

Comma-separated keys are supported, for example `switch_host: "h,ctrl+h"`.

## Compose view

Press `C` on any list tab to open a full-screen overlay for the Compose project in the directory where dockertui was started.

**Project detection.** Without configuration, dockertui probes the startup directory for `compose.yaml`, `compose.yml`, `docker-compose.yaml`, then `docker-compose.yml`; the first regular file wins. Set the optional `compose_file` config key to point elsewhere; a relative path resolves against the startup directory. If no file is found, the overlay lists the four candidate names and suggests setting `compose_file`.

**Service list.** Services come from `docker compose config --services`, merged with container state, image, and published ports from `docker compose ps --all --format json`. A service with no container yet is shown as `未启动` (not started). If `ps` cannot be queried the service names are still listed as `未启动`; only a `config --services` failure is shown as an error. Move with `j`/`k`, `g`/`G`, and `PgUp`/`PgDn`; `r` reloads the list (and retries project detection if no compose file was found).

**Actions.**

- `u` runs `docker compose up -d` immediately, with no confirmation.
- `d` asks for confirmation, then runs `docker compose down`. The confirmation notes that the project's containers and networks are removed while named volumes are kept by default.
- `Esc` or `q` closes the overlay.

Both actions run through `tea.Exec`: the TUI is suspended and the terminal is handed to the Compose CLI, so its progress is visible live. The last 256 KiB of each output stream is also kept. On failure dockertui restores the TUI, shows an error toast, and opens a read-only overlay titled `Compose 命令输出` with stdout, stderr, and the exit code; on success it toasts and refreshes the service list.

**Host targeting.** Compose commands target the currently selected Docker host. When that host has a URL, dockertui passes `--host` (plus `--tlsverify` and the certificate flags when TLS is enabled) to the `docker compose` CLI, so the command cannot reach a different daemon by accident. An empty URL leaves the Docker CLI's default endpoint resolution unchanged.

## Docker events

After a successful host connection, dockertui subscribes to Docker Events. Common container/image/network/volume events produce toast notifications and refresh the corresponding loaded list. If the event stream ends or fails, dockertui does not spin in a reconnect loop; press `E` or reconnect by switching hosts.
