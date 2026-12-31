package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiRed     = "\x1b[31m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiCyan    = "\x1b[36m"
	ansiWhite   = "\x1b[37m"
	ansiBgRed   = "\x1b[41m"
	ansiBgCyan  = "\x1b[46m"
	ansiBgBlue  = "\x1b[44m"
	ansiFgBlack = "\x1b[30m"
)

type keyCode int

const (
	keyNone keyCode = iota
	keyChar
	keyUp
	keyDown
	keyLeft
	keyRight
	keyEnter
	keyEsc
	keyF10
)

type keyEvent struct {
	code keyCode
	ch   byte
}

type confirmKind int

const (
	confirmNone confirmKind = iota
	confirmReset
	confirmPowerShort
	confirmPowerLong
	confirmStopSvc
	confirmRestartSvc
)

type menuKind int

const (
	menuNone menuKind = iota
	menuControl
	menuConfig
	menuRefresh
	menuLog
	menuQuit
)

type menuItem struct {
	label string
	id    string
}

type TUI struct {
	cfg           Config
	api           *APIClient
	tel           *TelemetryReader
	logger        *AuditLogger
	gpio          GPIOState
	host          HostTelemetry
	showLogs      bool
	confirm       confirmKind
	confirmYes    bool
	activeMenu    menuKind
	menuIdx       int
	longPressSec  int
	editingDur    bool
	durInput      string
	status        string
	hddEventsWin  []time.Time
	lastRefresh   time.Time
	longPressEnd  time.Time
	longPressTotS float64
}

func NewTUI(cfg Config, api *APIClient, tel *TelemetryReader, logger *AuditLogger) *TUI {
	return &TUI{
		cfg:          cfg,
		api:          api,
		tel:          tel,
		logger:       logger,
		longPressSec: 5,
		status:       "Ready",
	}
}

func (t *TUI) Run(ctx context.Context) error {
	if TermLimited() {
		return t.runPlainFallback()
	}

	raw, err := EnterRawMode()
	if err != nil {
		return t.runPlainFallback()
	}
	defer func() {
		fmt.Print("\x1b[?25h\x1b[?1049l")
		raw.Restore()
	}()

	fmt.Print("\x1b[?1049h\x1b[?25l")

	gpioCh := make(chan GPIOState, 16)
	go t.api.StreamGPIOEvents(ctx, gpioCh)

	keyCh := make(chan keyEvent, 32)
	stopKeys, keysDone := startKeyReader(ctx, keyCh)
	defer func() {
		stopKeys()
		<-keysDone
	}()

	winchCh := make(chan os.Signal, 4)
	signal.Notify(winchCh, syscall.SIGWINCH)
	defer signal.Stop(winchCh)

	t.refresh()
	t.render()

	ticker := time.NewTicker(t.cfg.Interval)
	defer ticker.Stop()

	uiTicker := time.NewTicker(150 * time.Millisecond)
	defer uiTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case gs := <-gpioCh:
			t.gpio = gs
			if gs.HDD {
				t.hddEventsWin = append(t.hddEventsWin, gs.UpdatedAt)
			}
			t.pruneHDDEvents()
			t.render()
		case <-ticker.C:
			t.refresh()
			t.render()
		case <-uiTicker.C:
			if !t.longPressEnd.IsZero() {
				if time.Now().After(t.longPressEnd) {
					t.longPressEnd = time.Time{}
					t.status = fmt.Sprintf("Power long-press (%ds) complete", t.longPressSec)
				}
				t.render()
			}
		case <-winchCh:
			t.render()
		case ev := <-keyCh:
			quit, needLogin, needSerial := t.handleKeyEvent(ev)
			if quit {
				return nil
			}
			if needLogin {
				stopKeys()
				<-keysDone
				fmt.Print("\x1b[?25h\x1b[?1049l")
				raw.Restore()
				promptLogin(t.api, t.logger)
				if newRaw, err := EnterRawMode(); err == nil {
					raw = newRaw
				}
				fmt.Print("\x1b[?1049h\x1b[?25l")
				stopKeys, keysDone = startKeyReader(ctx, keyCh)
				t.refresh()
				if t.api.IsAuthed() {
					t.status = "API authenticated"
				} else {
					t.status = "API unauthenticated"
				}
			}
			if needSerial {
				stopKeys()
				<-keysDone
				fmt.Print("\x1b[?25h\x1b[?1049l")
				raw.Restore()
				t.status = RunSerialConsole(t.logger)
				if newRaw, err := EnterRawMode(); err == nil {
					raw = newRaw
				}
				fmt.Print("\x1b[?1049h\x1b[?25l")
				stopKeys, keysDone = startKeyReader(ctx, keyCh)
				t.refresh()
			}
			t.render()
		}
	}
}

func (t *TUI) runPlainFallback() error {
	t.refresh()
	authed, lastErr, atx := t.api.Status()
	fmt.Printf("nanokvm %s (plain fallback; TERM=%q)\n", appVersion, os.Getenv("TERM"))
	fmt.Printf("NanoKVM Hardware: %s | LAN: %s | VPN: %s | WG: %s (%s)\n",
		nz(t.host.Hostname, "-"), nz(t.host.LANIP, "-"), nz(t.host.VPNIP, "-"),
		t.host.WGState, t.host.WGHandshake)
	fmt.Printf("Load: %s | RAM: %d/%d MB | Uptime: %s",
		t.host.LoadAvg, t.host.MemUsedMB, t.host.MemTotalMB, t.host.Uptime)
	if t.host.HasTemp {
		fmt.Printf(" | Temp: %.1fC", t.host.TempC)
	}
	fmt.Println()
	fmt.Printf("Target Host API: %s (authed=%v err=%q) | ATX: %s | DryRun: %v\n",
		t.cfg.URL, authed, lastErr, atx, t.cfg.DryRun)
	return nil
}

func startKeyReader(parent context.Context, ch chan<- keyEvent) (func(), <-chan struct{}) {
	kctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		readKeyEvents(kctx, ch)
	}()
	return cancel, done
}

func readKeyEvents(ctx context.Context, ch chan<- keyEvent) {
	buf := make([]byte, 16)
	for {
		if ctx.Err() != nil {
			return
		}
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			continue
		}
		for i := 0; i < n; {
			b := buf[i]
			if b == 27 { // ESC or CSI sequence
				if i+4 < n && buf[i+1] == '[' && buf[i+2] == '2' && buf[i+3] == '1' && buf[i+4] == '~' {
					ch <- keyEvent{code: keyF10}
					i += 5
					continue
				}
				if i+2 < n && buf[i+1] == '[' {
					switch buf[i+2] {
					case 'A':
						ch <- keyEvent{code: keyUp}
					case 'B':
						ch <- keyEvent{code: keyDown}
					case 'C':
						ch <- keyEvent{code: keyRight}
					case 'D':
						ch <- keyEvent{code: keyLeft}
					default:
						ch <- keyEvent{code: keyEsc}
					}
					i += 3
					continue
				}
				ch <- keyEvent{code: keyEsc}
				i++
				continue
			}
			if b == '\r' || b == '\n' {
				ch <- keyEvent{code: keyEnter}
				i++
				continue
			}
			ch <- keyEvent{code: keyChar, ch: b}
			i++
		}
	}
}

func (t *TUI) refresh() {
	t.host = t.tel.Read()
	_, _ = t.api.Probe()
	t.pruneHDDEvents()
	t.lastRefresh = time.Now()
}

func (t *TUI) pruneHDDEvents() {
	cutoff := time.Now().Add(-3 * time.Second)
	i := 0
	for _, ts := range t.hddEventsWin {
		if ts.After(cutoff) {
			t.hddEventsWin[i] = ts
			i++
		}
	}
	t.hddEventsWin = t.hddEventsWin[:i]
}

func (t *TUI) menuItems(m menuKind) []menuItem {
	switch m {
	case menuControl:
		return []menuItem{
			{label: "Reset (800ms)                   [r]", id: "reset"},
			{label: "Power short press (800ms)       [p]", id: "power_short"},
			{label: fmt.Sprintf("Power long press (%2ds)         [P]", t.longPressSec), id: "power_long"},
			{label: "Serial Console (USB ttyGS0)     [s]", id: "serial_console"},
		}
	case menuConfig:
		return []menuItem{
			{label: fmt.Sprintf("Set long press time (%2ds)", t.longPressSec), id: "set_dur"},
			{label: "API Login", id: "login"},
			{label: "Start web service (NanoKVM-Server)", id: "svc_start"},
			{label: "Stop web service (NanoKVM-Server)", id: "svc_stop"},
			{label: "Restart web service", id: "svc_restart"},
			{label: "Toggle Log Tail                 [t]", id: "toggle_log"},
		}
	case menuRefresh:
		return []menuItem{
			{label: "Refresh status now              [f]", id: "refresh_now"},
		}
	case menuLog:
		return []menuItem{
			{label: "Toggle action/API log tail      [t]", id: "toggle_log"},
		}
	case menuQuit:
		return []menuItem{
			{label: "Quit nanokvm                  [F10]", id: "quit_app"},
		}
	default:
		return nil
	}
}

func (t *TUI) handleKeyEvent(ev keyEvent) (quit bool, needLogin bool, needSerial bool) {
	if ev.code == keyChar && ev.ch == 3 { // Ctrl-C
		return true, false, false
	}

	// Duration editor mode
	if t.editingDur {
		switch ev.code {
		case keyEsc:
			t.editingDur = false
			t.durInput = ""
			t.status = "Cancelled"
		case keyEnter:
			sec, err := strconv.Atoi(t.durInput)
			if err != nil || sec < 1 || sec > 30 {
				t.status = "Invalid duration (must be 1..30 seconds)"
			} else {
				t.longPressSec = sec
				t.status = fmt.Sprintf("Long press duration set to %ds", sec)
			}
			t.editingDur = false
			t.durInput = ""
		case keyChar:
			if ev.ch == 127 || ev.ch == 8 { // Backspace
				if len(t.durInput) > 0 {
					t.durInput = t.durInput[:len(t.durInput)-1]
				}
			} else if ev.ch >= '0' && ev.ch <= '9' && len(t.durInput) < 2 {
				t.durInput += string(ev.ch)
			}
		}
		return false, false, false
	}

	// Confirmation prompt mode
	if t.confirm != confirmNone {
		switch ev.code {
		case keyEsc:
			t.confirm = confirmNone
			t.confirmYes = false
			t.status = "Action cancelled"
			return false, false, false
		case keyLeft, keyRight:
			t.confirmYes = !t.confirmYes
			return false, false, false
		case keyEnter:
			kind := t.confirm
			yes := t.confirmYes
			t.confirm = confirmNone
			t.confirmYes = false
			if yes {
				t.executeConfirmed(kind)
			} else {
				t.status = "Action cancelled"
			}
			return false, false, false
		case keyChar:
			switch ev.ch {
			case '\t':
				t.confirmYes = !t.confirmYes
			case 'y', 'Y':
				kind := t.confirm
				t.confirm = confirmNone
				t.confirmYes = false
				t.executeConfirmed(kind)
			case 'n', 'N', 'q', 'Q':
				t.confirm = confirmNone
				t.confirmYes = false
				t.status = "Action cancelled"
			}
		}
		return false, false, false
	}

	// Submenu navigation mode (Midnight Commander style)
	if t.activeMenu != menuNone {
		items := t.menuItems(t.activeMenu)
		menuOrder := []menuKind{menuControl, menuConfig, menuRefresh, menuLog, menuQuit}
		switch ev.code {
		case keyEsc:
			t.activeMenu = menuNone
		case keyF10:
			return true, false, false
		case keyUp:
			t.menuIdx = (t.menuIdx - 1 + len(items)) % len(items)
		case keyDown:
			t.menuIdx = (t.menuIdx + 1) % len(items)
		case keyLeft:
			t.activeMenu = cycleMenu(menuOrder, t.activeMenu, -1)
			t.menuIdx = 0
		case keyRight:
			t.activeMenu = cycleMenu(menuOrder, t.activeMenu, 1)
			t.menuIdx = 0
		case keyEnter:
			sel := items[t.menuIdx].id
			t.activeMenu = menuNone
			return t.activateMenuItem(sel)
		case keyChar:
			switch ev.ch {
			case 'k':
				t.menuIdx = (t.menuIdx - 1 + len(items)) % len(items)
			case 'j':
				t.menuIdx = (t.menuIdx + 1) % len(items)
			case '1':
				t.activeMenu = menuControl
				t.menuIdx = 0
			case '2':
				t.activeMenu = menuConfig
				t.menuIdx = 0
			case '3':
				t.activeMenu = menuRefresh
				t.menuIdx = 0
			case '4':
				t.activeMenu = menuLog
				t.menuIdx = 0
			case 'q', 'Q':
				t.activeMenu = menuNone
			}
		}
		return false, false, false
	}

	// Top-level keys
	if ev.code == keyF10 {
		return true, false, false
	}
	if ev.code == keyChar {
		switch ev.ch {
		case 'q', 'Q':
			return true, false, false
		case '1', 'c':
			t.activeMenu = menuControl
			t.menuIdx = 0
		case '2', 'o':
			t.activeMenu = menuConfig
			t.menuIdx = 0
		case '3':
			t.activeMenu = menuRefresh
			t.menuIdx = 0
		case '4':
			t.activeMenu = menuLog
			t.menuIdx = 0
		case 'f':
			t.refresh()
			t.status = "Refreshed at " + time.Now().Format("15:04:05")
		case 't':
			t.showLogs = !t.showLogs
		case 'r':
			t.confirm = confirmReset
		case 'p':
			t.confirm = confirmPowerShort
		case 'P', 'l':
			t.confirm = confirmPowerLong
		case 's':
			if t.host.IsLocal {
				return false, false, true
			}
			t.status = "Serial console only available locally on NanoKVM"
		case 'S':
			if t.host.IsLocal {
				t.confirm = confirmRestartSvc
			} else {
				t.status = "Service control only available locally"
			}
		}
	}
	return false, false, false
}

func (t *TUI) activateMenuItem(id string) (quit bool, needLogin bool, needSerial bool) {
	switch id {
	case "reset":
		t.confirm = confirmReset
	case "power_short":
		t.confirm = confirmPowerShort
	case "power_long":
		t.confirm = confirmPowerLong
	case "serial_console":
		if !t.host.IsLocal {
			t.status = "Serial console only available locally on NanoKVM"
			return false, false, false
		}
		return false, false, true
	case "set_dur":
		t.editingDur = true
		t.durInput = strconv.Itoa(t.longPressSec)
	case "login":
		return false, true, false
	case "svc_start":
		if !t.host.IsLocal {
			t.status = "Service control only available locally"
			return false, false, false
		}
		if t.cfg.DryRun {
			t.status = "[DRY-RUN] Simulated NanoKVM-Server start"
			t.logger.LogAction(t.cfg.URL, "server_start", 0, true, "simulated")
			return false, false, false
		}
		if err := StartNanoKVMServer(); err != nil {
			t.status = fmt.Sprintf("Start failed: %v", err)
			t.logger.LogAction(t.cfg.URL, "server_start", 1, false, "err="+err.Error())
		} else {
			t.status = "NanoKVM-Server started"
			t.logger.LogAction(t.cfg.URL, "server_start", 0, false, "ok")
		}
	case "svc_stop":
		if !t.host.IsLocal {
			t.status = "Service control only available locally"
		} else {
			t.confirm = confirmStopSvc
		}
	case "svc_restart":
		if !t.host.IsLocal {
			t.status = "Service control only available locally"
		} else {
			t.confirm = confirmRestartSvc
		}
	case "toggle_log":
		t.showLogs = !t.showLogs
	case "refresh_now":
		t.refresh()
		t.status = "Refreshed at " + time.Now().Format("15:04:05")
	case "quit_app":
		return true, false, false
	}
	return false, false, false
}

func cycleMenu(order []menuKind, cur menuKind, delta int) menuKind {
	for i, m := range order {
		if m == cur {
			return order[(i+delta+len(order))%len(order)]
		}
	}
	return order[0]
}

func (t *TUI) executeConfirmed(kind confirmKind) {
	target := t.cfg.URL
	if t.host.Hostname != "" {
		target = t.host.Hostname + " (" + t.cfg.URL + ")"
	}

	switch kind {
	case confirmReset:
		code, err := t.api.TriggerGPIO("reset", 800, t.cfg.DryRun)
		if err != nil {
			t.status = fmt.Sprintf("Reset failed: %v", err)
			t.logger.LogAction(target, "reset_800ms", code, t.cfg.DryRun, "err="+err.Error())
		} else {
			t.status = "ATX Reset pulsed (800ms)"
			if t.cfg.DryRun {
				t.status = "[DRY-RUN] Simulated ATX Reset (800ms)"
			}
			t.logger.LogAction(target, "reset_800ms", code, t.cfg.DryRun, "ok")
		}
	case confirmPowerShort:
		code, err := t.api.TriggerGPIO("power", 800, t.cfg.DryRun)
		if err != nil {
			t.status = fmt.Sprintf("Power short failed: %v", err)
			t.logger.LogAction(target, "power_short_800ms", code, t.cfg.DryRun, "err="+err.Error())
		} else {
			t.status = "ATX Power short-press pulsed (800ms)"
			if t.cfg.DryRun {
				t.status = "[DRY-RUN] Simulated ATX Power short-press (800ms)"
			}
			t.logger.LogAction(target, "power_short_800ms", code, t.cfg.DryRun, "ok")
		}
	case confirmPowerLong:
		durSec := t.longPressSec
		durMs := durSec * 1000
		t.longPressTotS = float64(durSec)
		t.longPressEnd = time.Now().Add(time.Duration(durSec) * time.Second)
		t.status = fmt.Sprintf("Pulsing ATX Power long-press (%ds)...", durSec)
		t.render()
		go func() {
			actionName := fmt.Sprintf("power_long_%dms", durMs)
			code, err := t.api.TriggerGPIO("power", durMs, t.cfg.DryRun)
			if err != nil {
				t.status = fmt.Sprintf("Power long-press failed: %v", err)
				t.logger.LogAction(target, actionName, code, t.cfg.DryRun, "err="+err.Error())
			} else {
				if t.cfg.DryRun {
					t.status = fmt.Sprintf("[DRY-RUN] Simulated ATX Power long-press (%ds)", durSec)
				} else {
					t.status = fmt.Sprintf("ATX Power long-press (%ds) sent", durSec)
				}
				t.logger.LogAction(target, actionName, code, t.cfg.DryRun, "ok")
			}
		}()
	case confirmStopSvc:
		if t.cfg.DryRun {
			t.status = "[DRY-RUN] Simulated NanoKVM-Server stop"
			t.logger.LogAction(target, "server_stop", 0, true, "simulated")
			return
		}
		if err := StopNanoKVMServer(); err != nil {
			t.status = fmt.Sprintf("Stop failed: %v", err)
			t.logger.LogAction(target, "server_stop", 1, false, "err="+err.Error())
		} else {
			t.status = "NanoKVM-Server stopped"
			t.logger.LogAction(target, "server_stop", 0, false, "ok")
		}
	case confirmRestartSvc:
		if t.cfg.DryRun {
			t.status = "[DRY-RUN] Simulated NanoKVM-Server restart"
			t.logger.LogAction(target, "server_restart", 0, true, "simulated")
			return
		}
		t.status = "Restarting NanoKVM-Server..."
		t.render()
		if err := RestartNanoKVMServer(); err != nil {
			t.status = fmt.Sprintf("Restart failed: %v", err)
			t.logger.LogAction(target, "server_restart", 1, false, "err="+err.Error())
		} else {
			t.status = "NanoKVM-Server restarted"
			t.logger.LogAction(target, "server_restart", 0, false, "ok")
		}
	}
}

func (t *TUI) render() {
	cols, rows := GetTermSize()
	if cols < 40 {
		cols = 40
	}
	var b strings.Builder
	b.WriteString("\x1b[H")

	authed, lastErr, atx := t.api.Status()
	apiBadge := ansiGreen + "API:OK" + ansiReset
	if !authed {
		apiBadge = ansiRed + "API:UNAUTH" + ansiReset
		if lastErr != "" && !strings.Contains(lastErr, "401") {
			apiBadge = ansiRed + "API:DOWN" + ansiReset
		}
	}
	dryBadge := ""
	if t.cfg.DryRun {
		dryBadge = " " + ansiBgCyan + ansiFgBlack + " DRY-RUN " + ansiReset
	}

	// Row 1: Midnight Commander style top menu bar
	menuBar := " " +
		mcItem("1", "Control", t.activeMenu == menuControl) + "  " +
		mcItem("2", "Config", t.activeMenu == menuConfig) + "  " +
		mcItem("3", "Refresh", t.activeMenu == menuRefresh) + "  " +
		mcItem("4", "Log", t.activeMenu == menuLog || t.showLogs) + "  " +
		mcItem("F10", "Quit", t.activeMenu == menuQuit)
	b.WriteString(padLine(menuBar))
	b.WriteByte('\n')

	usedRows := 1

	// Optional Midnight Commander submenu popup right below top menu bar
	if t.activeMenu != menuNone {
		title := " Control "
		switch t.activeMenu {
		case menuConfig:
			title = " Configuration "
		case menuRefresh:
			title = " Refresh "
		case menuLog:
			title = " Log "
		case menuQuit:
			title = " Quit "
		}
		items := t.menuItems(t.activeMenu)
		w := 40
		b.WriteString(padLine(" "+ansiBgBlue+ansiWhite+"┌"+title+strings.Repeat("─", w-len(title)-1)+"┐"+ansiReset) + "\n")
		usedRows++
		for i, it := range items {
			line := fmt.Sprintf(" %-*s ", w-2, it.label)
			if i == t.menuIdx {
				b.WriteString(padLine(" "+ansiBgBlue+ansiWhite+"│"+ansiBgCyan+ansiFgBlack+line+ansiBgBlue+ansiWhite+"│"+ansiReset) + "\n")
			} else {
				b.WriteString(padLine(" "+ansiBgBlue+ansiWhite+"│"+line+"│"+ansiReset) + "\n")
			}
			usedRows++
		}
		b.WriteString(padLine(" "+ansiBgBlue+ansiWhite+"└"+strings.Repeat("─", w)+"┘"+ansiReset) + "\n")
		usedRows++
	}

	b.WriteString(ansiDim + strings.Repeat("─", cols) + ansiReset + "\n")
	usedRows++

	// Header bar with BOTH LAN IP and VPN IP
	hdr := fmt.Sprintf(" %s%snanokvm%s | Host:%s | LAN:%s | VPN:%s | WG:%s(%s) | %s",
		ansiBold, ansiCyan, ansiReset,
		nz(t.host.Hostname, "-"), nz(t.host.LANIP, "-"), nz(t.host.VPNIP, "-"),
		t.host.WGState, t.host.WGHandshake,
		t.lastRefresh.Format("15:04:05"))
	b.WriteString(padLine(hdr))
	b.WriteByte('\n')
	usedRows++

	// API & Target URL bar
	b.WriteString(padLine(fmt.Sprintf(" Target: %s  [%s]%s  ATX:%s  LongPress:%ds  Log:%s",
		t.cfg.URL, apiBadge, dryBadge, atxOrLocal(atx, t.host.LocalATXFile), t.longPressSec, nz(t.logger.Path(), "mem"))))
	b.WriteByte('\n')
	usedRows++

	// Separator
	b.WriteString(ansiDim + strings.Repeat("─", cols) + ansiReset + "\n")
	usedRows++

	// NanoKVM Device Hardware (BMC) telemetry
	b.WriteString(padLine(fmt.Sprintf(" %sNANOKVM DEVICE (BMC)%s   WebSvc: %s", ansiBold, ansiReset, svcBadge(t.host))))
	b.WriteByte('\n')
	usedRows++

	barW := 20
	if cols < 70 {
		barW = 12
	}
	cpuBar := renderBar(t.host.CPUPercent, 100, barW, ansiGreen)
	memPct := 0.0
	if t.host.MemTotalMB > 0 {
		memPct = float64(t.host.MemUsedMB) * 100.0 / float64(t.host.MemTotalMB)
	}
	memBar := renderBar(memPct, 100, barW, ansiCyan)
	tempStr := "-"
	if t.host.HasTemp {
		tempStr = fmt.Sprintf("%.1f°C", t.host.TempC)
	}
	b.WriteString(padLine(fmt.Sprintf("   BMC CPU [%s %5.1f%%]   Load: %s   SoC Temp: %s",
		cpuBar, t.host.CPUPercent, t.host.LoadAvg, tempStr)))
	b.WriteByte('\n')
	usedRows++
	b.WriteString(padLine(fmt.Sprintf("   BMC Mem [%s %4d/%4dMB]   Uptime: %s",
		memBar, t.host.MemUsedMB, t.host.MemTotalMB, t.host.Uptime)))
	b.WriteByte('\n')
	usedRows++

	// Separator
	b.WriteString(ansiDim + strings.Repeat("─", cols) + ansiReset + "\n")
	usedRows++

	// Target Host (ATX) status
	pwrBadge := ansiYellow + "● UNKNOWN" + ansiReset
	hddBadge := ansiYellow + "○ UNKNOWN" + ansiReset
	if t.gpio.Known {
		if t.gpio.Pwr {
			pwrBadge = ansiBold + ansiGreen + "● ON " + ansiReset
		} else {
			pwrBadge = ansiRed + "○ OFF" + ansiReset
		}
		rate := float64(len(t.hddEventsWin)) / 3.0
		if t.gpio.HDD {
			hddBadge = fmt.Sprintf("%s%s● ACTIVE%s (%.1f/s)", ansiBold, ansiRed, ansiReset, rate)
		} else {
			hddBadge = fmt.Sprintf("%s○ IDLE%s (%.1f/s)", ansiDim, ansiReset, rate)
		}
	}
	b.WriteString(padLine(fmt.Sprintf(" %sTARGET HOST (ATX)%s", ansiBold, ansiReset)))
	b.WriteByte('\n')
	usedRows++
	b.WriteString(padLine(fmt.Sprintf("   Power LED (Pwr): %s        HDD Activity LED (HDD): %s", pwrBadge, hddBadge)))
	b.WriteByte('\n')
	usedRows++

	if t.editingDur {
		b.WriteString(padLine(fmt.Sprintf("   %s%sSet Long Press Duration (1-30s): %s_   [Enter=Save, Esc=Cancel]%s",
			ansiBold, ansiCyan, t.durInput, ansiReset)))
	} else if !t.longPressEnd.IsZero() {
		rem := time.Until(t.longPressEnd).Seconds()
		if rem < 0 {
			rem = 0
		}
		tot := t.longPressTotS
		if tot <= 0 {
			tot = 5
		}
		pct := (tot - rem) * 100.0 / tot
		b.WriteString(padLine(fmt.Sprintf("   Long-Press (%ds): [%s] %.1fs remaining",
			int(tot), renderBar(pct, 100, 24, ansiRed), rem)))
	} else {
		b.WriteString(padLine(fmt.Sprintf("   Status: %s", t.status)))
	}
	b.WriteByte('\n')
	usedRows++

	// Midnight Commander style modal confirmation window
	if t.confirm != confirmNone {
		msg := confirmPrompt(t.confirm, t.longPressSec)
		mw := len(msg) + 4
		if mw < 48 {
			mw = 48
		}
		title := " Confirm Action "
		yesBtn := " [ Yes (y) ] "
		noBtn := " [ No (N) ] "
		if t.confirmYes {
			yesBtn = ansiBgCyan + ansiFgBlack + yesBtn + ansiBgRed + ansiWhite
		} else {
			noBtn = ansiBgCyan + ansiFgBlack + noBtn + ansiBgRed + ansiWhite
		}
		btnRow := yesBtn + "   " + noBtn
		btnPlainLen := len(" [ Yes (y) ] ") + 3 + len(" [ No (N) ] ")
		leftPad := (mw - btnPlainLen) / 2
		if leftPad < 0 {
			leftPad = 0
		}
		rightPad := mw - btnPlainLen - leftPad
		if rightPad < 0 {
			rightPad = 0
		}
		indent := "   "
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"┌"+title+strings.Repeat("─", mw-len(title))+"┐"+ansiReset) + "\n")
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"│"+strings.Repeat(" ", mw)+"│"+ansiReset) + "\n")
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"│  "+fmt.Sprintf("%-*s", mw-2, msg)+"│"+ansiReset) + "\n")
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"│"+strings.Repeat(" ", mw)+"│"+ansiReset) + "\n")
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"│"+strings.Repeat(" ", leftPad)+btnRow+strings.Repeat(" ", rightPad)+"│"+ansiReset) + "\n")
		b.WriteString(padLine(indent+ansiBold+ansiBgRed+ansiWhite+"└"+strings.Repeat("─", mw)+"┘"+ansiReset) + "\n")
		usedRows += 6
	}

	// Optional Log Tail panel
	if t.showLogs && rows > usedRows+4 {
		b.WriteString(ansiDim + strings.Repeat("─", cols) + ansiReset + "\n")
		usedRows++
		avail := rows - usedRows - 2
		if avail > 8 {
			avail = 8
		}
		b.WriteString(padLine(fmt.Sprintf(" %sRECENT LOGS%s", ansiBold, ansiReset)) + "\n")
		usedRows++
		lines := t.logger.Tail(avail)
		for _, ln := range lines {
			b.WriteString(padLine(" "+ln) + "\n")
			usedRows++
		}
	}

	for usedRows < rows-1 {
		b.WriteString("\x1b[K\n")
		usedRows++
	}
	b.WriteString("\x1b[K")

	fmt.Print(b.String())
}

func mcItem(num, label string, active bool) string {
	if active {
		return ansiBold + ansiBgCyan + ansiFgBlack + " [" + num + "] " + label + " " + ansiReset
	}
	return ansiBold + ansiCyan + "[" + num + "]" + ansiReset + " " + ansiBgBlue + ansiWhite + " " + label + " " + ansiReset
}

func confirmPrompt(c confirmKind, longSec int) string {
	switch c {
	case confirmReset:
		return "Execute ATX RESET (800ms)?"
	case confirmPowerShort:
		return "Execute ATX POWER SHORT PRESS (800ms)?"
	case confirmPowerLong:
		return fmt.Sprintf("Execute ATX POWER LONG PRESS (%ds force off)?", longSec)
	case confirmStopSvc:
		return "Stop NanoKVM-Server web service?"
	case confirmRestartSvc:
		return "Restart NanoKVM-Server web service?"
	default:
		return ""
	}
}

func renderBar(val, max float64, width int, color string) string {
	if max <= 0 {
		max = 100
	}
	ratio := val / max
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	filled := int(ratio * float64(width))
	return color + strings.Repeat("|", filled) + ansiReset + ansiDim + strings.Repeat(" ", width-filled) + ansiReset
}

func padLine(s string) string {
	return s + "\x1b[K"
}

func atxOrLocal(apiATX, localATX string) string {
	if apiATX != "" && apiATX != "unknown" {
		return apiATX
	}
	if localATX == "1" {
		return "on(local)"
	}
	if localATX != "" {
		return localATX + "(local)"
	}
	return "unknown"
}

func svcBadge(h HostTelemetry) string {
	if !h.IsLocal {
		return "remote"
	}
	if h.ServerRunning {
		return ansiGreen + "up" + ansiReset
	}
	return ansiRed + "down" + ansiReset
}

func nz(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}
