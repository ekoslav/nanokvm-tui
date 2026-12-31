package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type HostTelemetry struct {
	Hostname      string
	LANIP         string
	VPNIP         string
	WGInterface   string
	WGState       string
	WGHandshake   string
	LoadAvg       string
	CPUPercent    float64
	MemUsedMB     uint64
	MemTotalMB    uint64
	Uptime        string
	TempC         float64
	HasTemp       bool
	ServerRunning bool
	LocalATXFile  string
	IsLocal       bool
}

type cpuSample struct {
	total uint64
	idle  uint64
	valid bool
}

type TelemetryReader struct {
	isLocal bool
	prevCPU cpuSample
}

func NewTelemetryReader(baseURL string) *TelemetryReader {
	local := strings.Contains(baseURL, "127.0.0.1") ||
		strings.Contains(baseURL, "localhost") ||
		strings.Contains(baseURL, "[::1]")
	return &TelemetryReader{isLocal: local}
}

func (r *TelemetryReader) Read() HostTelemetry {
	t := HostTelemetry{IsLocal: r.isLocal}
	if !r.isLocal {
		t.Hostname = "(remote)"
		t.WGState = "remote"
		return t
	}

	if h, err := os.Hostname(); err == nil {
		t.Hostname = h
	}
	t.LANIP, t.VPNIP = readIPs()
	t.WGInterface, t.WGState, t.WGHandshake = readWireGuard()
	t.LoadAvg = readLoadAvg()
	t.CPUPercent = r.readCPUPercent()
	t.MemUsedMB, t.MemTotalMB = readMemMB()
	t.Uptime = readUptime()
	t.TempC, t.HasTemp = readTempC()
	t.ServerRunning = isProcessRunning("NanoKVM-Server")
	if b, err := os.ReadFile("/run/nanokvm/atx"); err == nil {
		t.LocalATXFile = strings.TrimSpace(string(b))
	}
	return t
}

func readIPs() (lan string, vpn string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return "", ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil {
				continue
			}
			s := v4.String()
			if strings.HasPrefix(s, "10.254.") || strings.HasPrefix(iface.Name, "nk") || strings.HasPrefix(iface.Name, "wg") {
				if vpn == "" {
					vpn = s
				}
			} else if lan == "" {
				lan = s
			}
		}
	}
	return lan, vpn
}

func readWireGuard() (iface, state, handshake string) {
	out, err := exec.Command("wg", "show").Output()
	if err != nil {
		return "-", "down", "-"
	}
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "interface:") {
			iface = strings.TrimSpace(strings.TrimPrefix(trim, "interface:"))
			state = "up"
		} else if strings.HasPrefix(trim, "latest handshake:") {
			handshake = strings.TrimSpace(strings.TrimPrefix(trim, "latest handshake:"))
		}
	}
	if iface == "" {
		return "-", "none", "-"
	}
	if handshake == "" {
		handshake = "no-hs"
	}
	return iface, state, handshake
}

func readLoadAvg() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "-"
	}
	fields := strings.Fields(string(b))
	if len(fields) >= 3 {
		return fields[0] + " " + fields[1] + " " + fields[2]
	}
	return "-"
}

func (r *TelemetryReader) readCPUPercent() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0
	}
	firstLine, _, _ := strings.Cut(string(b), "\n")
	fields := strings.Fields(firstLine)
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0
	}
	var vals [8]uint64
	for i := 1; i < len(fields) && i <= 8; i++ {
		vals[i-1], _ = strconv.ParseUint(fields[i], 10, 64)
	}
	idle := vals[3] + vals[4]
	var total uint64
	for _, v := range vals {
		total += v
	}
	cur := cpuSample{total: total, idle: idle, valid: true}
	defer func() { r.prevCPU = cur }()
	if !r.prevCPU.valid || cur.total <= r.prevCPU.total {
		return 0
	}
	dt := cur.total - r.prevCPU.total
	di := cur.idle - r.prevCPU.idle
	if dt == 0 {
		return 0
	}
	return float64(dt-di) * 100.0 / float64(dt)
}

func readMemMB() (used, total uint64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	var totalKB, availKB uint64
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "MemTotal:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				totalKB, _ = strconv.ParseUint(fields[1], 10, 64)
			}
		} else if strings.HasPrefix(line, "MemAvailable:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				availKB, _ = strconv.ParseUint(fields[1], 10, 64)
			}
		}
	}
	if totalKB == 0 {
		return 0, 0
	}
	return (totalKB - availKB) / 1024, totalKB / 1024
}

func readUptime() string {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return "-"
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return "-"
	}
	secsFloat, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return "-"
	}
	d := time.Duration(secsFloat) * time.Second
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	mins := int(d.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%dd %02dh%02dm", days, hours, mins)
	}
	return fmt.Sprintf("%02dh%02dm", hours, mins)
}

func readTempC() (float64, bool) {
	b, err := os.ReadFile("/sys/class/thermal/thermal_zone0/temp")
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil {
		return 0, false
	}
	if v > 1000 {
		v /= 1000.0
	}
	return v, true
}

func isProcessRunning(name string) bool {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join("/proc", e.Name(), "comm"))
		if err == nil && strings.TrimSpace(string(b)) == name {
			return true
		}
	}
	return false
}

func serviceAction(action string) error {
	if _, err := os.Stat("/kvmapp/system/init.d/S95nanokvm"); err == nil {
		out, err := exec.Command("/kvmapp/system/init.d/S95nanokvm", action).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return fmt.Errorf("/kvmapp/system/init.d/S95nanokvm not found")
}

func RestartNanoKVMServer() error { return serviceAction("restart") }
func StopNanoKVMServer() error    { return serviceAction("stop") }
func StartNanoKVMServer() error   { return serviceAction("start") }
