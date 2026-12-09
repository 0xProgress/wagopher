// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/0xProgress/wagopher/internal/cmds"
	"github.com/0xProgress/wagopher/internal/config"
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

	manager, err := wa.New(ctx, cfg.DataDir, cfg.Debug, logger)
	if err != nil {
		return fmt.Errorf("initialize WhatsApp client: %w", err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			logger.Warn("could not close WhatsApp store")
		}
	}()

	dispatcher := cmds.NewDispatcher(nil, manager, cfg.CommandPrefix, true, logger)
	router := wa.NewRouter(ctx, dispatcher, logger)
	manager.AddEventHandler(router.Handle)

	if err := manager.Connect(ctx, cfg.PairPhone); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("connect WhatsApp client: %w", err)
	}
	<-ctx.Done()
	return nil
}
