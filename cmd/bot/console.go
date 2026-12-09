// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/0xProgress/wagopher/internal/config"
	"github.com/0xProgress/wagopher/internal/web"
)

func runRecoveryCommand(command string, cfg config.Config) error {
	if command == "setup-token" {
		return printSetupToken(cfg, nil)
	}
	ctx := context.Background()
	manager, err := newBackend(ctx, cfg, slog.Default())
	if err != nil {
		return fmt.Errorf("initialize WhatsApp client: %w", err)
	}
	defer func() { _ = manager.Close() }()
	if !manager.IsLinked() {
		return errors.New("WhatsApp account is not linked; use setup-token instead")
	}
	auth, err := web.NewAuthManager(web.AuthOptions{
		OwnerNumberFunc: func() string { return manager.OwnJID().User },
		DefaultCountry:  cfg.DefaultCountryCode, Sender: manager,
	})
	if err != nil {
		return fmt.Errorf("initialize recovery login: %w", err)
	}
	code, expires, err := auth.IssueRecoveryCode()
	if err != nil {
		return fmt.Errorf("create recovery login code: %w", err)
	}
	fmt.Println("One-time dashboard login code (valid for 10 minutes):")
	fmt.Println(code)
	fmt.Printf("Expires at %s\n", expires.Local().Format(time.RFC3339))
	return nil
}

func startConsole(ctx context.Context, auth *web.AuthManager, cfg config.Config, logger *slog.Logger) {
	go func() {
		defer func() {
			if recover() != nil {
				logger.Error("console command handler panicked")
			}
		}()
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 1024), 4096)
		for scanner.Scan() {
			if ctx.Err() != nil {
				return
			}
			fields := strings.Fields(scanner.Text())
			if len(fields) == 0 {
				continue
			}
			switch fields[0] {
			case "help":
				fmt.Println("Console commands: help, login-code, setup-token")
			case "login-code":
				code, expires, err := auth.IssueRecoveryCode()
				if err != nil {
					fmt.Println("Could not create a login code; confirm WhatsApp is linked.")
					continue
				}
				fmt.Println("One-time dashboard login code (valid for 10 minutes):")
				fmt.Println(code)
				fmt.Printf("Expires at %s\n", expires.Local().Format(time.RFC3339))
			case "setup-token":
				if err := printSetupToken(cfg, auth); err != nil {
					fmt.Println("Could not create a setup token.")
				}
			default:
				fmt.Println("Unknown command. Type help for console commands.")
			}
		}
		if err := scanner.Err(); err != nil {
			logger.Warn("console input stopped")
		}
	}()
}

func printSetupToken(cfg config.Config, auth *web.AuthManager) error {
	token, path, err := web.PrepareSetupToken(cfg.DataDir, "")
	if err != nil {
		return fmt.Errorf("prepare setup token: %w", err)
	}
	if auth != nil {
		if err := auth.ResetSetupToken(token, path); err != nil {
			return fmt.Errorf("activate setup token: %w", err)
		}
	}
	fmt.Printf("One-time setup link: http://%s:%d/setup?token=%s\n",
		cfg.Host, cfg.Port, url.QueryEscape(token))
	fmt.Println("Keep this link private; it expires after WhatsApp is linked.")
	return nil
}
