// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	_ "net/http/pprof"

	"github.com/0xProgress/wagopher/internal/cache"
	"github.com/0xProgress/wagopher/internal/cmds"
	"github.com/0xProgress/wagopher/internal/config"
	"github.com/0xProgress/wagopher/internal/features"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"github.com/0xProgress/wagopher/internal/tools"
	"github.com/0xProgress/wagopher/internal/wa"
	"github.com/0xProgress/wagopher/internal/web"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "wagopher:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "doctor" {
		cfg, err := config.Load(args[1:])
		if err != nil {
			return err
		}
		return runDoctor(cfg, version)
	}
	if len(args) > 0 && (args[0] == "login-code" || args[0] == "setup-token") {
		cfg, err := config.Load(args[1:])
		if err != nil {
			return err
		}
		return runRecoveryCommand(args[0], cfg)
	}
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	if cfg.Version {
		fmt.Println(version)
		return nil
	}

	level := slog.LevelWarn
	if cfg.Debug || cfg.LogLevel == "debug" {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	toolStatuses := tools.DetectAll(ctx)
	for name, status := range toolStatuses {
		if !status.Available {
			logger.Warn("optional tool unavailable", "tool", name)
		}
	}

	manager, err := newBackend(ctx, cfg, logger)
	if err != nil {
		return fmt.Errorf("initialize WhatsApp client: %w", err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			logger.Warn("could not close WhatsApp store")
		}
	}()

	settings, err := sqlite.Open(ctx, filepath.Join(cfg.DataDir, "whatsapp.db"))
	if err != nil {
		return fmt.Errorf("initialize settings store: %w", err)
	}
	defer func() {
		if err := settings.Close(); err != nil {
			logger.Warn("could not close settings store")
		}
	}()
	const accountID = "owner"
	if err := settings.EnsureDefaults(ctx, accountID); err != nil {
		return fmt.Errorf("initialize account settings: %w", err)
	}
	cacheService, err := cache.NewService(ctx, cfg.DataDir, accountID, settings, settings, manager, logger, cache.Options{})
	if err != nil {
		return fmt.Errorf("initialize message cache: %w", err)
	}
	defer cacheService.Close()
	stickerService, err := features.NewStickerService(ctx, cfg.DataDir, manager, logger, features.StickerOptions{})
	if err != nil {
		return fmt.Errorf("initialize sticker service: %w", err)
	}
	defer stickerService.Close()
	downloadService, err := features.NewDownloaderService(ctx, cfg.DataDir, manager, logger, features.DownloaderOptions{})
	if err != nil {
		return fmt.Errorf("initialize downloader: %w", err)
	}
	defer downloadService.Close()
	dispatcher := cmds.NewDispatcher(nil, manager, "/", true, logger)
	dispatcher.SetAvailableTools(tools.Availability(toolStatuses))
	dispatcher.SetSettingsStore(settings, accountID)
	dispatcher.SetDefaultCountryCode(cfg.DefaultCountryCode)
	dispatcher.SetMediaQueue(stickerService)
	dispatcher.SetDownloadQueue(downloadService)
	dispatcher.SetReminderStore(settings)
	privacyHandler, err := features.NewPrivacyHandler(ctx, accountID, settings, settings, manager, logger)
	if err != nil {
		return fmt.Errorf("initialize privacy handlers: %w", err)
	}
	defer privacyHandler.Close()
	awayHandler, err := features.NewAwayHandler(ctx, accountID, settings, settings, manager, logger, features.AwayOptions{})
	if err != nil {
		return fmt.Errorf("initialize away handler: %w", err)
	}
	defer awayHandler.Close()
	statusHandler := features.NewStatusHandler(accountID, settings, manager, logger)
	reminderService := features.NewReminderService(ctx, accountID, settings, manager, logger)
	defer reminderService.Close()
	router := wa.NewRouter(ctx, dispatcher, logger)
	router.SetCacheHandler(cacheService.HandleEvent)
	router.AddPrivacyHandler(privacyHandler.HandleEvent)
	router.AddPrivacyHandler(statusHandler.HandleEvent)
	router.SetAwayHandler(awayHandler.HandleEvent)
	manager.AddEventHandler(router.Handle)

	var setupToken, setupTokenPath string
	var setupTokenHash [32]byte
	hasSetupHash := false
	if !manager.IsLinked() {
		if cfg.SetupToken != "" {
			setupToken, setupTokenPath, err = web.PrepareSetupToken(cfg.DataDir, cfg.SetupToken)
			if err != nil {
				return fmt.Errorf("prepare dashboard setup token: %w", err)
			}
		} else {
			setupTokenHash, setupTokenPath, err = web.LoadSetupTokenHash(cfg.DataDir)
			if errors.Is(err, os.ErrNotExist) {
				setupToken, setupTokenPath, err = web.PrepareSetupToken(cfg.DataDir, "")
			} else if err == nil {
				hasSetupHash = true
			}
			if err != nil {
				return fmt.Errorf("prepare dashboard setup token: %w", err)
			}
		}
	}
	ownerNumber := func() string {
		return manager.OwnJID().User
	}
	auth, err := web.NewAuthManager(web.AuthOptions{
		AccountID: accountID, OwnerNumberFunc: ownerNumber, DefaultCountry: cfg.DefaultCountryCode,
		ProjectName: "wagopher", SetupToken: setupToken, SetupTokenPath: setupTokenPath,
		SetupTokenHash: setupTokenHash, HasSetupHash: hasSetupHash,
		Numbers: settings, Sender: manager,
	})
	if err != nil {
		return fmt.Errorf("initialize dashboard authentication: %w", err)
	}
	pairing := newPairingBridge(manager, auth.InvalidateSetupToken)
	startConsole(ctx, auth, cfg, logger)
	dashboard, err := web.NewServer(web.APIOptions{
		Auth: auth, Settings: settings, Numbers: settings, AccountID: accountID,
		OwnerNumberFunc: ownerNumber, CountryCode: cfg.DefaultCountryCode,
		Pairing: pairing, Linked: manager.IsLinked, Connected: manager.IsConnected, Chats: manager.ListChats,
		Stats: cacheService.DashboardStats, WipeCache: cacheService.Wipe,
		Reconnect: manager.Reconnect, LogoutAccount: manager.Logout,
		ResetSetupToken: func() error {
			token, path, err := web.PrepareSetupToken(cfg.DataDir, "")
			if err != nil {
				return err
			}
			if err := auth.ResetSetupToken(token, path); err != nil {
				return err
			}
			fmt.Printf("One-time setup link: http://%s:%d/setup?token=%s\n",
				cfg.Host, cfg.Port, url.QueryEscape(token))
			fmt.Println("Keep this link private; it expires after WhatsApp is linked.")
			return nil
		},
		Version: version, Logger: logger,
		Tools: func() map[string]tools.Status { return toolStatuses },
		Doctor: func(ctx context.Context) string {
			report, err := doctorReport(ctx, cfg, version)
			if err != nil {
				logger.Warn("doctor reported an issue")
			}
			return report
		},
	})
	if err != nil {
		return fmt.Errorf("initialize dashboard server: %w", err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port)))
	if err != nil {
		return fmt.Errorf("listen for dashboard connections: %w", err)
	}
	httpServer := &http.Server{
		Handler: dashboard.Handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	if cfg.Debug {
		debugListener, listenErr := net.Listen("tcp", "127.0.0.1:6060")
		if listenErr != nil {
			logger.Warn("debug profiler is unavailable")
		} else {
			debugServer := &http.Server{Handler: http.DefaultServeMux, ReadHeaderTimeout: 5 * time.Second}
			go func() {
				if err := debugServer.Serve(debugListener); err != nil && err != http.ErrServerClosed {
					logger.Warn("debug profiler stopped")
				}
			}()
			defer func() {
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				if err := debugServer.Shutdown(shutdownCtx); err != nil {
					logger.Warn("could not shut down debug profiler cleanly")
				}
			}()
		}
	}
	serveErrors := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			serveErrors <- err
		}
	}()
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Warn("could not shut down dashboard server cleanly")
		}
	}()
	fmt.Printf("Dashboard listening on http://%s:%d\n", cfg.Host, cfg.Port)
	if setupToken != "" {
		fmt.Printf("One-time setup link: http://%s:%d/setup?token=%s\n", cfg.Host, cfg.Port, url.QueryEscape(setupToken))
		fmt.Println("Keep this link private; it expires after WhatsApp is linked.")
	}

	if err := manager.Connect(ctx, cfg.PairPhone); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("connect WhatsApp client: %w", err)
	}
	select {
	case <-ctx.Done():
	case err := <-serveErrors:
		return fmt.Errorf("dashboard server stopped: %w", err)
	}
	return nil
}
