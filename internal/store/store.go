// SPDX-License-Identifier: AGPL-3.0-only

package store

import "context"

// Store describes persistent account settings used by the bot and dashboard.
type Store interface {
	GetSetting(ctx context.Context, accountID, key string) (string, bool, error)
	SetSetting(ctx context.Context, accountID, key, value string) error
	AllSettings(ctx context.Context, accountID string) (map[string]string, error)
	EnsureDefaults(ctx context.Context, accountID string) error
	Close() error
}
