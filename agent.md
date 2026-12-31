Create an htop/Midnight-Commander-style SSH terminal TUI utility called `nanokvm` for NanoKVM OS.
This utility mimics the web version controls to monitor ATX/device status, trigger power/reset actions, manage the local web service, and attach to the host USB serial console.

Requirements & Implemented Architecture:
1. Discovery first (do not guess paths/endpoints):
   - Inspected the running `NanoKVM-Server` service, listening ports (`:80`, `:443`), auth/session mechanism (`POST /api/auth/login` + `X-NanoKVM-Return-Token: 1`, `/api/ws` input lease `X-NanoKVM-Input-Lease`), SSE GPIO stream (`/api/vm/gpio/events`), and USB CDC ACM gadget (`/dev/ttyGS0`).
   - Created a `./backups` snapshot of referenced device configs/scripts before making changes.
2. Live TUI (static `linux/riscv64` Go binary using stdlib + ANSI/termios so zero runtime dependencies are needed on NanoKVM OS; falls back cleanly if `TERM` is limited):
   - Top Midnight Commander-style menu bar: `[1] Control`, `[2] Config`, `[3] Refresh`, `[4] Log`, `[F10] Quit` with arrow-key navigable submenus.
   - Header bar: hostname, both LAN IP and WireGuard VPN IP, WireGuard link/handshake state, target URL, API/ATX status, and last-update timestamp.
   - `NANOKVM DEVICE (BMC)` telemetry section: BMC CPU%, load average, RAM usage, uptime, SoC temperature, and `NanoKVM-Server` service state.
   - `TARGET HOST (ATX)` status panel:
     * Power LED (`Pwr`: on/off/unknown)
     * HDD activity LED (`HDD`: active/idle/unknown, with event rate indicator)
   - Controls & hotkeys:
     * `r` -> Reset (ATX reset, `800ms`) — Midnight Commander-style `Confirm Action` modal (`y/N` or `Left`/`Right` + `Enter`)
     * `p` -> Power short press (`800ms`) — `Confirm Action` modal
     * `P` (or `l`) -> Power long press (default `5s`, configurable `1-30s` in Config) — `Confirm Action` modal + live countdown bar
     * `s` -> USB Serial Console (`/dev/ttyGS0` at `115200` 8N1, `Ctrl-]` to detach back to TUI)
     * `S` / Config menu -> Start / Stop / Restart `NanoKVM-Server`, API Login, Set long press duration, Toggle log tail (`t`), Refresh (`f`), Quit (`F10` / `q`)
3. Auth & safety:
   - Supports credentials/token via env vars or a `0600` config file (never hardcodes secrets), with interactive username/password prompt fallback when API auth is required.
   - Automatically claims/releases `X-NanoKVM-Input-Lease` via `/api/ws` when another session holds input control (`API code -4`).
   - Logs every power/reset, service, and serial console action with timestamp, operator/SSH user, target host, and HTTP/result code to `/var/log/nanokvm.log` (or `/tmp/nanokvm.log` fallback).
   - Includes `--dry-run` flag for testing UI/keybindings without pulsing ATX relays.
4. Deliverables:
   - `/usr/local/bin/nanokvm` (static `linux/riscv64` executable + GitHub Actions release workflow `.github/workflows/release.yml`)
   - Example config template (`nanokvm.conf.example`)
   - `README.md` covering discovery notes, TUI screenshots, `wget` prebuilt install, source build, verification against the web UI Power menu, and fleet deployment over SSH.
