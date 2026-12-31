package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type AuditLogger struct {
	mu      sync.Mutex
	path    string
	entries []string
	maxMem  int
}

func NewAuditLogger(preferredPath string) (*AuditLogger, string) {
	candidates := []string{preferredPath, "/tmp/nanokvm.log", "./nanokvm.log"}
	chosen := ""
	var warn string
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if dir := filepath.Dir(p); dir != "" {
			_ = os.MkdirAll(dir, 0o755)
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
		if err == nil {
			_ = f.Close()
			chosen = p
			break
		}
	}
	if chosen != preferredPath && chosen != "" {
		warn = fmt.Sprintf("cannot write %s; logging to %s", preferredPath, chosen)
	} else if chosen == "" {
		warn = "audit log file unavailable; keeping logs in memory only"
	}
	return &AuditLogger{
		path:   chosen,
		maxMem: 100,
	}, warn
}

func (l *AuditLogger) Path() string {
	return l.path
}

func operatorIdentity() string {
	user := os.Getenv("SUDO_USER")
	if user == "" {
		user = os.Getenv("USER")
	}
	if user == "" {
		user = "unknown"
	}
	if sshConn := os.Getenv("SSH_CLIENT"); sshConn != "" {
		return user + "@" + sshConn
	}
	return user
}

func (l *AuditLogger) LogAction(target, action string, statusCode int, dryRun bool, detail string) {
	ts := time.Now().Format(time.RFC3339)
	mode := "LIVE"
	if dryRun {
		mode = "DRY-RUN"
	}
	line := fmt.Sprintf("%s [%s] operator=%q target=%q action=%s http=%d %s",
		ts, mode, operatorIdentity(), target, action, statusCode, detail)

	l.mu.Lock()
	defer l.mu.Unlock()

	l.entries = append(l.entries, line)
	if len(l.entries) > l.maxMem {
		l.entries = l.entries[len(l.entries)-l.maxMem:]
	}

	if l.path != "" {
		if f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640); err == nil {
			_, _ = fmt.Fprintln(f, line)
			_ = f.Close()
		}
	}
}

func (l *AuditLogger) LogEvent(msg string) {
	ts := time.Now().Format("15:04:05")
	line := fmt.Sprintf("%s [INFO] %s", ts, msg)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, line)
	if len(l.entries) > l.maxMem {
		l.entries = l.entries[len(l.entries)-l.maxMem:]
	}
}

func (l *AuditLogger) Tail(n int) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n <= 0 || len(l.entries) == 0 {
		return nil
	}
	if n > len(l.entries) {
		n = len(l.entries)
	}
	out := make([]string, n)
	copy(out, l.entries[len(l.entries)-n:])
	return out
}
