// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"log/slog"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type statusReadMessenger interface {
	MarkStatusRead(ctx context.Context, message *events.Message) error
}

// StatusHandler marks incoming status updates as read only while the feature is enabled.
type StatusHandler struct {
	accountID string
	settings  store.Store
	messenger statusReadMessenger
	logger    *slog.Logger
}

// NewStatusHandler creates a status auto-view handler backed by shared settings.
func NewStatusHandler(accountID string, settings store.Store, messenger statusReadMessenger, logger *slog.Logger) *StatusHandler {
	if logger == nil {
		logger = slog.Default()
	}
	return &StatusHandler{accountID: accountID, settings: settings, messenger: messenger, logger: logger}
}

// HandleEvent ignores non-status messages and marks incoming statuses read when enabled.
func (h *StatusHandler) HandleEvent(message *events.Message) {
	if h == nil || h.settings == nil || h.messenger == nil || message == nil ||
		message.Info.Chat != types.StatusBroadcastJID || message.Info.IsFromMe {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	enabled, ok, err := h.settings.GetSetting(ctx, h.accountID, "status_auto_view")
	if err != nil {
		h.logger.Debug("could not read status-view setting")
		return
	}
	if !ok || enabled != "on" {
		return
	}
	if err := h.messenger.MarkStatusRead(ctx, message); err != nil {
		h.logger.Debug("could not mark status as read")
	}
}
