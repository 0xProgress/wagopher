// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/0xProgress/wagopher/internal/cache"
	"github.com/0xProgress/wagopher/internal/cmds"
	"github.com/0xProgress/wagopher/internal/config"
	"github.com/0xProgress/wagopher/internal/features"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"github.com/0xProgress/wagopher/internal/wa"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "wagopher:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	if cfg.Version {
		fmt.Println(version)
		return nil
	}

	level := slog.LevelWarn
	if cfg.Debug {
		level = slog.LevelDebug
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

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

	if err := manager.Connect(ctx, cfg.PairPhone); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("connect WhatsApp client: %w", err)
	}
	<-ctx.Done()
	return nil
}
