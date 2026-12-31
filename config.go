package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const appVersion = "0.1.0"

type Config struct {
	URL        string
	Username   string
	Password   string
	Token      string
	ConfigPath string
	LogFile    string
	Interval   time.Duration
	DryRun     bool
	Insecure   bool
	NoPrompt   bool
	ShowVer    bool
}

func defaultConfigPaths() []string {
	paths := []string{"/etc/nanokvm.conf"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		paths = append(paths, filepath.Join(home, ".config", "nanokvm.conf"))
	}
	paths = append(paths, "./nanokvm.conf")
	return paths
}

func LoadConfig() (Config, []string, error) {
	cfg := Config{
		URL:      "https://127.0.0.1",
		LogFile:  "/var/log/nanokvm.log",
		Interval: 1 * time.Second,
		Insecure: true,
	}
	var warnings []string

	var intervalStr string
	flag.StringVar(&cfg.URL, "url", cfg.URL, "NanoKVM base URL (e.g. https://127.0.0.1 or https://10.254.0.2)")
	flag.StringVar(&cfg.ConfigPath, "config", "", "Path to 0600 config file")
	flag.StringVar(&cfg.LogFile, "log-file", cfg.LogFile, "Audit log file path")
	flag.StringVar(&intervalStr, "interval", "1s", "Telemetry poll interval (e.g. 500ms, 1s, 2s)")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "Simulate power/reset actions without pulsing ATX relays")
	flag.BoolVar(&cfg.Insecure, "insecure", true, "Skip TLS certificate verification (for self-signed NanoKVM certs)")
	flag.BoolVar(&cfg.NoPrompt, "no-prompt", false, "Do not prompt interactively for web credentials")
	flag.BoolVar(&cfg.ShowVer, "version", false, "Print version and exit")
	flag.Parse()

	if cfg.ShowVer {
		return cfg, warnings, nil
	}

	// Track which flags were explicitly passed on CLI so CLI wins over env/file.
	explicit := map[string]bool{}
	flag.Visit(func(f *flag.Flag) {
		explicit[f.Name] = true
	})

	// 1. Load config file if present.
	fileToRead := cfg.ConfigPath
	if fileToRead == "" {
		for _, p := range defaultConfigPaths() {
			if _, err := os.Stat(p); err == nil {
				fileToRead = p
				break
			}
		}
	}
	if fileToRead != "" {
		if info, err := os.Stat(fileToRead); err == nil {
			if mode := info.Mode().Perm(); mode&0o077 != 0 {
				warnings = append(warnings, fmt.Sprintf("config %s has permissions %04o (recommend 0600)", fileToRead, mode))
			}
			if err := parseConfigFile(fileToRead, &cfg, explicit); err != nil {
				return cfg, warnings, err
			}
			cfg.ConfigPath = fileToRead
		} else if cfg.ConfigPath != "" {
			return cfg, warnings, fmt.Errorf("config file %s: %w", cfg.ConfigPath, err)
		}
	}

	// 2. Environment variables override config file (but not explicit CLI flags).
	if v := os.Getenv("NANOKVM_URL"); v != "" && !explicit["url"] {
		cfg.URL = v
	}
	if v := os.Getenv("NANOKVM_USER"); v != "" {
		cfg.Username = v
	}
	if v := os.Getenv("NANOKVM_PASS"); v != "" {
		cfg.Password = v
	}
	if v := os.Getenv("NANOKVM_TOKEN"); v != "" {
		cfg.Token = v
	}
	if v := os.Getenv("NANOKVM_LOG_FILE"); v != "" && !explicit["log-file"] {
		cfg.LogFile = v
	}
	if v := os.Getenv("NANOKVM_DRY_RUN"); (v == "1" || strings.EqualFold(v, "true")) && !explicit["dry-run"] {
		cfg.DryRun = true
	}

	if d, err := time.ParseDuration(intervalStr); err == nil && d >= 200*time.Millisecond {
		cfg.Interval = d
	} else if explicit["interval"] {
		return cfg, warnings, fmt.Errorf("invalid --interval %q (must be >= 200ms)", intervalStr)
	}

	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return cfg, warnings, nil
}

func parseConfigFile(path string, cfg *Config, explicit map[string]bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch k {
		case "NANOKVM_URL":
			if !explicit["url"] && v != "" {
				cfg.URL = v
			}
		case "NANOKVM_USER":
			if v != "" {
				cfg.Username = v
			}
		case "NANOKVM_PASS":
			if v != "" {
				cfg.Password = v
			}
		case "NANOKVM_TOKEN":
			if v != "" {
				cfg.Token = v
			}
		case "NANOKVM_LOG_FILE":
			if !explicit["log-file"] && v != "" {
				cfg.LogFile = v
			}
		case "NANOKVM_INSECURE":
			if !explicit["insecure"] {
				cfg.Insecure = (v == "1" || strings.EqualFold(v, "true"))
			}
		case "NANOKVM_DRY_RUN":
			if !explicit["dry-run"] {
				cfg.DryRun = (v == "1" || strings.EqualFold(v, "true"))
			}
		}
	}
	return scanner.Err()
}
