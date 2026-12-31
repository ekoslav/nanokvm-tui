Create an htop-style SSH terminal TUI utility called `nanokvm` for NanoKVM OS.
This utility should mimic the web version controls to see the current status and perform actions like pressing reset or power button.
There is a live system available at root@10.254.0.2 - it can be used for non invasive testing (no actual reset / power comands for develomenet use).
I will provide a different target for invasive testing later on.



Requirements:
1. Discovery first (do not guess paths/endpoints):
   - Inspect the running NanoKVM service, listening ports, auth/session mechanism, OpenAPI/route strings or config files, and any GPIO/sysfs or USB gadget indicators on the device.
   - Before modifying any files on the target or repo, create a manual `./backups` snapshot of any existing scripts/configs being referenced.
2. Live `htop`-style TUI (static `riscv64` Go binary using stdlib + ANSI/termios so no runtime dependencies are needed on NanoKVM OS; fallback cleanly if `TERM` is limited):
   - Header bar: hostname, NanoKVM IP/VPN IP (e.g. `10.254.0.x`), WireGuard/network link state, poll interval, and last-update timestamp.
   - Status panel matching the web UI indicators:
     * Power LED (`Pwr`: on/off/unknown)
     * HDD activity LED (`HDD`: active/idle/unwired, with rate/blink indicator if polled fast)
     * USB HID lock indicators if available (`Num`, `Caps`, `Scr`)
     * Compact NanoKVM host telemetry (CPU/load, RAM, uptime, temp if exposed)
   - Controls & hotkeys (footer bar like htop):
     * `r` -> Reset (ATX reset) — require explicit confirmation (`y/N` or double-press)
     * `p` -> Power (short press) — require explicit confirmation
     * `P` (or `l`) -> Power (long press, 5s) — require explicit confirmation + countdown
     * `f` -> Force/refresh now; `t` -> toggle tail of recent action/API log; `q` -> quit
3. Auth & safety:
   - Support credentials/token via env vars or a `0600` config file (never hardcode secrets).
   - Log every power/reset action with timestamp, operator/SSH user, target host, and API/HTTP response code to `/var/log/nanokvm.log` (or local fallback).
   - Include a `--dry-run` flag for testing UI/keybindings without pulsing ATX relays.
4. Deliverables:
   - `/usr/local/bin/nanokvm` (executable)
   - Example config template (`nanokvm.conf.example`)
   - Brief README covering discovery notes, how to verify against the web UI Power menu (Reset, Power short press, Power long press 5s), and fleet deployment over SSH.
