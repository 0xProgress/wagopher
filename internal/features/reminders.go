// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"log/slog"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
)

// ReminderMessenger is the bounded delivery surface used by the reminder worker.
type ReminderMessenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
}

// ReminderService delivers persisted reminders on a bounded polling interval.
type ReminderService struct {
	ctx       context.Context
	cancel    context.CancelFunc
	accountID string
	repo      store.ReminderStore
	messenger ReminderMessenger
	logger    *slog.Logger
	done      chan struct{}
}

// NewReminderService starts a worker that checks for due reminders every 30 seconds.
func NewReminderService(ctx context.Context, accountID string, repo store.ReminderStore, messenger ReminderMessenger, logger *slog.Logger) *ReminderService {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	serviceCtx, cancel := context.WithCancel(ctx)
	service := &ReminderService{
		ctx: serviceCtx, cancel: cancel, accountID: accountID,
		repo: repo, messenger: messenger, logger: logger, done: make(chan struct{}),
	}
	go service.run()
	return service
}

// Close stops the reminder worker and waits for it to exit.
func (s *ReminderService) Close() {
	s.cancel()
	<-s.done
}

func (s *ReminderService) run() {
	defer close(s.done)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.deliver(now)
		}
	}
}

func (s *ReminderService) deliver(now time.Time) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	due, err := s.repo.ClaimDueReminders(ctx, s.accountID, now)
	if err != nil {
		s.logger.Warn("could not load due reminders")
		return
	}
	for _, reminder := range due {
		chat, err := types.ParseJID(reminder.ChatJID)
		if err != nil {
			s.logger.Warn("skipping reminder with invalid chat")
			continue
		}
		sendCtx, sendCancel := context.WithTimeout(s.ctx, 10*time.Second)
		err = s.messenger.SendText(sendCtx, chat, "⏰ Reminder: "+reminder.Text)
		sendCancel()
		if err != nil {
			s.logger.Warn("could not send reminder")
		}
	}
}
