# `nanokvm` — htop-style SSH TUI for NanoKVM OS

A standalone, zero-dependency static `riscv64` Go binary for monitoring NanoKVM host/ATX status and triggering ATX power/reset actions over SSH, mirroring the NanoKVM Web UI Power menu.

## Discovery Notes (NanoKVM OS 4.3.2 / Alpine 3.24 `riscv64`)

- **Service**: `/kvmapp/server/NanoKVM-Server` listens on `:80` and `:443` (self-signed `/etc/kvm/server.crt`, `authentication: enable` in `/etc/kvm/server.yaml`).
- **Auth**: `POST /api/auth/login` with `{"username": "...", "passwordEncoding": "plain", "password": "..."}` sets the `nano-kvm-token` session cookie.
- **LED / GPIO State**: `GET /api/vm/gpio/events` (SSE stream) emits `{"pwr": bool, "hdd": bool}` in real time.
- **ATX Controls**: `POST /api/vm/gpio` with `{"type": "power" | "reset", "duration": <ms>}`:
  - Reset: `{"type": "reset", "duration": 800}`
  - Power short press: `{"type": "power", "duration": 800}`
  - Power long press (5s): `{"type": "power", "duration": 5000}`
- **Hardware Ownership**: `NanoKVM-Server` holds the three `gpio-line` descriptors (`anon_inode:gpio-line`) exclusively while running, so `nanokvm` uses the local HTTP API (`https://127.0.0.1`) to avoid `EBUSY` conflicts and coexists with the web UI.
- **Host Telemetry**: Read directly from `/proc/loadavg`, `/proc/stat`, `/proc/meminfo`, `/proc/uptime`, `/sys/class/thermal/thermal_zone0/temp`, and `wg show`.

## Quick Install on NanoKVM (Prebuilt Binary)

Download the latest static `linux/riscv64` release directly onto the NanoKVM (no compiler or extra packages needed):

```sh
wget -O /usr/local/bin/nanokvm https://github.com/ekoslav/nanokvm-tui/releases/latest/download/nanokvm && chmod 0755 /usr/local/bin/nanokvm
```

*(Or with `curl`: `curl -fsSL https://github.com/ekoslav/nanokvm-tui/releases/latest/download/nanokvm -o /usr/local/bin/nanokvm && chmod 0755 /usr/local/bin/nanokvm`)*

## Build from Source

Requires Go 1.24+ on the build host (zero external Go module dependencies):

```sh
make build        # produces static linux/riscv64 binary ./nanokvm
make test         # runs unit tests
```

## Fleet Deployment over SSH

Copy the single static binary to `/usr/local/bin/nanokvm` on any NanoKVM OS device (`lite`, `pcie`, `alpha`, `beta`) — no `apk add` or runtime dependencies required:

```sh
make deploy HOST=root@nanokvm
```

Optionally install a `0600` config file:

```sh
scp nanokvm.conf.example root@nanokvm:/etc/nanokvm.conf
ssh root@nanokvm 'chmod 0600 /etc/nanokvm.conf'
```

If credentials are not set in `/etc/nanokvm.conf` or env vars (`NANOKVM_USER` / `NANOKVM_PASS` / `NANOKVM_TOKEN`), `nanokvm` prompts interactively for the web username/password when API auth is required (or lets you type `skip` for telemetry-only mode).

## Controls & Hotkeys

Top Midnight Commander-style menu bar: `[1] Control`, `[2] Config`, `[3] Refresh`, `[4] Log`, `[F10] Quit` (use `Left`/`Right`/`Up`/`Down`, `Enter`, `Esc` to navigate submenus).

Direct hotkeys:
- `r` — ATX Reset (`800ms`, requires `y/N` confirmation)
- `p` — ATX Power short press (`800ms`, requires `y/N` confirmation)
- `P` or `l` — ATX Power long press (`5000ms` default, configurable `1-30s` in Config, requires `y/N` confirmation + countdown)
- `s` — Attach to USB Serial Console (`/dev/ttyGS0` at `115200` 8N1; press `Ctrl-]` to return to `nanokvm`)
- `S` — Restart `NanoKVM-Server` (`/kvmapp/system/init.d/S95nanokvm restart`, local root only, requires `y/N`)
- `f` — Force refresh now
- `t` — Toggle recent audit/API log tail
- `F10` or `q` — Quit

Every power/reset action is logged to `/var/log/nanokvm.log` (or `/tmp/nanokvm.log` fallback) with timestamp, SSH operator, target host, mode (`LIVE` / `DRY-RUN`), and HTTP status.

## Verification Against Web UI Power Menu

1. Run `nanokvm --dry-run` on the target first to verify login, live `Pwr`/`HDD` LED state, keybindings, and `/var/log/nanokvm.log` entries without pulsing relays.
2. Open the NanoKVM Web UI Power menu side-by-side with `nanokvm`:
   - Confirm `Pwr` and `HDD` LEDs match the web UI indicators.
   - Trigger **Reset** (`r` -> `y`), **Power short press** (`p` -> `y`), and **Power long press 5s** (`P` -> `y`) and verify HTTP `200` in the `t` log tail and matching state changes in the Web UI.
