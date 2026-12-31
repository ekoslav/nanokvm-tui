package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseConfigFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "nanokvm.conf")
	content := `
# comment
NANOKVM_URL=https://10.254.0.9
NANOKVM_USER="admin"
NANOKVM_PASS='s3cr3t'
NANOKVM_DRY_RUN=true
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var cfg Config
	if err := parseConfigFile(p, &cfg, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if cfg.URL != "https://10.254.0.9" || cfg.Username != "admin" || cfg.Password != "s3cr3t" || !cfg.DryRun {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}
}

func TestDryRunTriggerGPIO(t *testing.T) {
	api, err := NewAPIClient("https://127.0.0.1:1", "", true)
	if err != nil {
		t.Fatal(err)
	}
	code, err := api.TriggerGPIO("power", 5000, true)
	if err != nil || code != 200 {
		t.Fatalf("expected dry-run 200 nil, got code=%d err=%v", code, err)
	}
}

func TestAuditLogger(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "nanokvm.log")
	l, warn := NewAuditLogger(logPath)
	if warn != "" {
		t.Fatalf("unexpected warn: %s", warn)
	}
	l.LogAction("lcllaptop", "power_short_800ms", 200, true, "ok")
	tail := l.Tail(5)
	if len(tail) != 1 || !strings.Contains(tail[0], "DRY-RUN") || !strings.Contains(tail[0], "power_short_800ms") {
		t.Fatalf("unexpected tail: %v", tail)
	}
	raw, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(raw), "http=200") {
		t.Fatalf("unexpected log file content: %q err=%v", string(raw), err)
	}
}
