//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"log/slog"

	"github.com/0xProgress/wagopher/internal/config"
	"github.com/0xProgress/wagopher/internal/devfake"
	"github.com/0xProgress/wagopher/internal/wa"
)

func newBackend(ctx context.Context, cfg config.Config, logger *slog.Logger) (botBackend, error) {
	if cfg.DevFake {
		return devfake.New(logger), nil
	}
	return wa.New(ctx, cfg.DataDir, cfg.Debug, logger)
}
