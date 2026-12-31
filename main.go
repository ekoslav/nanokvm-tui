package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func main() {
	cfg, warnings, err := LoadConfig()
	if err != nil {
		fmt.Fprintf(os.Stderr, "nanokvm: %v\n", err)
		os.Exit(1)
	}
	if cfg.ShowVer {
		fmt.Printf("nanokvm %s\n", appVersion)
		return
	}

	logger, logWarn := NewAuditLogger(cfg.LogFile)
	for _, w := range warnings {
		logger.LogEvent("WARN: " + w)
	}
	if logWarn != "" {
		logger.LogEvent("WARN: " + logWarn)
	}

	api, err := NewAPIClient(cfg.URL, cfg.Token, cfg.Insecure)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nanokvm: %v\n", err)
		os.Exit(1)
	}

	// Authenticate if credentials are configured, or probe & optionally prompt.
	if cfg.Token == "" && cfg.Username != "" && cfg.Password != "" {
		if err := api.Login(cfg.Username, cfg.Password); err != nil {
			logger.LogEvent("Login failed for configured user: " + err.Error())
		} else {
			logger.LogEvent("Authenticated as " + cfg.Username)
		}
	} else if cfg.Token == "" {
		_, err := api.Probe()
		if errors.Is(err, ErrUnauthorized) && !cfg.NoPrompt && IsTTY() {
			promptLogin(api, logger)
		}
	}

	tel := NewTelemetryReader(cfg.URL)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	tui := NewTUI(cfg, api, tel, logger)
	if err := tui.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "nanokvm: %v\n", err)
		os.Exit(1)
	}
}

func promptLogin(api *APIClient, logger *AuditLogger) {
	reader := bufio.NewReader(os.Stdin)
	fmt.Printf("NanoKVM API requires authentication (%s).\n", api.baseURL)
	for {
		fmt.Print("Web username [admin] (type 'skip' to continue without API): ")
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		user := strings.TrimSpace(line)
		if strings.EqualFold(user, "skip") {
			logger.LogEvent("Skipped API authentication (telemetry-only)")
			return
		}
		if user == "" {
			user = "admin"
		}
		pass, err := ReadPassword(reader, "Web password: ")
		if err != nil {
			return
		}
		if err := api.Login(user, pass); err != nil {
			fmt.Fprintf(os.Stderr, "Login failed: %v\n", err)
			logger.LogEvent("Interactive login failed: " + err.Error())
			continue
		}
		logger.LogEvent("Authenticated interactively as " + user)
		return
	}
}
