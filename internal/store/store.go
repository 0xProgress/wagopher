// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"context"
	"time"
)

// Store describes persistent account settings used by the bot and dashboard.
type Store interface {
	GetSetting(ctx context.Context, accountID, key string) (string, bool, error)
	SetSetting(ctx context.Context, accountID, key, value string) error
	AllSettings(ctx context.Context, accountID string) (map[string]string, error)
	EnsureDefaults(ctx context.Context, accountID string) error
	Close() error
}

// Reminder is one persisted message scheduled for delivery to a chat.
type Reminder struct {
	ID      int64
	ChatJID string
	Text    string
}

// ReminderStore is the persistence surface used by reminder commands and workers.
type ReminderStore interface {
	CreateReminder(ctx context.Context, accountID, chatJID, text string, dueAt time.Time) error
	ClaimDueReminders(ctx context.Context, accountID string, now time.Time) ([]Reminder, error)
}

// AuthorizedNumberStore persists extra numbers permitted to request dashboard login codes.
type AuthorizedNumberStore interface {
	ListAuthorizedNumbers(ctx context.Context, accountID string) ([]string, error)
	AddAuthorizedNumber(ctx context.Context, accountID, number string) error
	RemoveAuthorizedNumber(ctx context.Context, accountID, number string) error
}
