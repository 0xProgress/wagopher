// SPDX-License-Identifier: AGPL-3.0-only

package store

import "context"

// CachedMessage holds an expiring message record and its optional media file path.
type CachedMessage struct {
	AccountID string
	ChatJID   string
	MessageID string
	SenderJID string
	FromMe    bool
	Timestamp int64
	Kind      string
	Body      string
	MediaPath string
	MediaMIME string
	ViewOnce  bool
	Forwarded bool
	ExpiresAt int64
}

// MessageStore persists message metadata and media-file references.
type MessageStore interface {
	SaveMessage(ctx context.Context, message CachedMessage) ([]CachedMessage, error)
	GetMessage(ctx context.Context, accountID, chatJID, messageID string) (CachedMessage, bool, error)
	SetMediaPath(ctx context.Context, accountID, chatJID, messageID, path, mime string) error
	SaveMessageEdit(ctx context.Context, accountID, chatJID, messageID, body string, editedAt int64) error
	MarkViewOnceForwarded(ctx context.Context, accountID, chatJID, messageID string) (bool, error)
	ClearMediaPath(ctx context.Context, accountID, chatJID, messageID string) error
	DeleteExpiredMessages(ctx context.Context, now int64) ([]CachedMessage, error)
	ListMessages(ctx context.Context, accountID string) ([]CachedMessage, error)
	DeleteMessage(ctx context.Context, accountID, chatJID, messageID string) error
	DeleteMessages(ctx context.Context, accountID string) ([]CachedMessage, error)
}

// AwayStore atomically limits away replies per chat and account.
type AwayStore interface {
	CanSendAway(ctx context.Context, accountID, chatJID string, now, cooldownSeconds int64) (bool, error)
}
