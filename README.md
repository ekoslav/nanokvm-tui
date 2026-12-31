# `nanokvm` — SSH TUI for NanoKVM OS

A standalone, zero-dependency static `riscv64` Go binary for monitoring NanoKVM host/ATX status and triggering ATX power/reset actions over SSH, mirroring the NanoKVM Web UI Power menu.

## Discovery Notes (NanoKVM OS 4.3.2 / Alpine 3.24 `riscv64`)

- **Service**: `/kvmapp/server/NanoKVM-Server` listens on `:80` and `:443` (self-signed `/etc/kvm/server.crt`, `authentication: enable` in `/etc/kvm/server.yaml`).
- **Auth**: `POST /api/auth/login` with `{"username": "...", "passwordEncoding": "plain", "password": "..."}` and header `X-NanoKVM-Return-Token: 1` returns a JWT (`data.token`) and sets the `nano-kvm-token` cookie.
- **LED / GPIO State**: `GET /api/vm/gpio/events` (SSE stream) emits `{"pwr": bool, "hdd": bool}` in real time.
- **ATX Controls & Input Lease**: `POST /api/vm/gpio` with `{"type": "power" | "reset", "duration": <ms>}`:
  - Reset: `{"type": "reset", "duration": 800}`
  - Power short press: `{"type": "power", "duration": 800}`
  - Power long press (default 5s, configurable 1–30s): `{"type": "power", "duration": 5000}`
  - If another session holds input control (`API code -4`), `nanokvm` temporarily claims `X-NanoKVM-Input-Lease` via `/api/ws` (`[3, 1]`), executes the GPIO action, and releases control (`[3, 0]`).
- **USB Serial Console**: Attaches directly to the NanoKVM USB CDC ACM gadget (`/dev/ttyGS0` at `115200` 8N1) when enabled, with `Ctrl-]` to detach back to the TUI.
- **Hardware Ownership**: `NanoKVM-Server` holds the three `gpio-line` descriptors (`anon_inode:gpio-line`) exclusively while running, so `nanokvm` uses the local HTTP API (`https://127.0.0.1`) to avoid `EBUSY` conflicts and coexists with the web UI.
- **Host Telemetry**: Read directly from `/proc/loadavg`, `/proc/stat`, `/proc/meminfo`, `/proc/uptime`, `/sys/class/thermal/thermal_zone0/temp`, and `wg show`.

## Screenshots

### Main Dashboard
```text
 [1] Control   [2] Config   [3] Refresh   [4] Log   [F10] Quit
────────────────────────────────────────────────────────────────────────────────
 nanokvm | Host:kvm-4de7 | LAN:192.168.1.50 | VPN:10.254.0.2 | WG:up(12s ago) | 20:15:02
 Target: https://127.0.0.1  [API:OK]  ATX:on  LongPress:5s  Log:/var/log/nanokvm.log
────────────────────────────────────────────────────────────────────────────────
 NANOKVM DEVICE (BMC)   WebSvc: up
   BMC CPU [|||                 14.2%]   Load: 0.39 0.35 0.29   SoC Temp: 44.8°C
   BMC Mem [||||||              79/242MB]   Uptime: 1d 04h00m
────────────────────────────────────────────────────────────────────────────────
 TARGET HOST (ATX)
   Power LED (Pwr): ● ON         HDD Activity LED (HDD): ● ACTIVE (2.3/s)
   Status: Ready
```

### Control Submenu & Confirmation Modal
```text
 [1] Control   [2] Config   [3] Refresh   [4] Log   [F10] Quit
 ┌ Control ─────────────────────────────┐
 │ Reset (800ms)                   [r]  │
 │ Power short press (800ms)       [p]  │
 │ Power long press ( 5s)          [P]  │
 │ Serial Console (USB ttyGS0)     [s]  │
 └──────────────────────────────────────┘
────────────────────────────────────────────────────────────────────────────────
 ...
 TARGET HOST (ATX)
   Power LED (Pwr): ● ON         HDD Activity LED (HDD): ○ IDLE (0.0/s)
   ┌ Confirm Action ──────────────────────────────┐
   │                                              │
   │  Execute ATX POWER LONG PRESS (5s force off)?│
   │                                              │
   │         [ Yes (y) ]      [ No (N) ]          │
   └──────────────────────────────────────────────┘
```

### Configuration Submenu & Audit Log Tail (`[4] Log` / `t`)
```text
 [1] Control   [2] Config   [3] Refresh   [4] Log   [F10] Quit
 ┌ Configuration ───────────────────────┐
 │ Set long press time ( 5s)            │
 │ API Login                            │
 │ Start web service (NanoKVM-Server)   │
 │ Stop web service (NanoKVM-Server)    │
 │ Restart web service                  │
 │ Toggle Log Tail                 [t]  │
 └──────────────────────────────────────┘
────────────────────────────────────────────────────────────────────────────────
 ...
 RECENT LOGS
 2026-12-30T20:14:10-05:00 [LIVE] operator="root@192.168.1.10" target="kvm-4de7 (https://127.0.0.1)" action=power_short_800ms http=200 ok
 2026-12-30T20:15:02-05:00 [LIVE] operator="root@192.168.1.10" target="/dev/ttyGS0" action=serial_console_attach http=0 115200 8N1
```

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
