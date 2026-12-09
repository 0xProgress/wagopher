// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/0xProgress/wagopher/internal/store"
)

const maxCachedMessages = 10_000

// SaveMessage stores a message and evicts the oldest rows above the cache limit.
func (s *Store) SaveMessage(ctx context.Context, message store.CachedMessage) ([]store.CachedMessage, error) {
	if err := validateCachedMessage(message); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin cached message write: %w", err)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO messages
		(account_id, chat_jid, msg_id, sender_jid, from_me, ts, kind, body, media_path, media_mime, view_once, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_id, chat_jid, msg_id) DO UPDATE SET
		sender_jid = excluded.sender_jid,
		from_me = excluded.from_me,
		ts = excluded.ts,
		kind = excluded.kind,
		body = excluded.body,
		media_path = CASE WHEN excluded.media_path = '' THEN messages.media_path ELSE excluded.media_path END,
		media_mime = CASE WHEN excluded.media_mime = '' THEN messages.media_mime ELSE excluded.media_mime END,
		view_once = excluded.view_once,
		expires_at = excluded.expires_at`,
		message.AccountID, message.ChatJID, message.MessageID, message.SenderJID,
		boolToInt(message.FromMe), message.Timestamp, message.Kind, message.Body,
		message.MediaPath, message.MediaMIME, boolToInt(message.ViewOnce), message.ExpiresAt)
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("write cached message: %w", err)
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE account_id = ?`, message.AccountID).Scan(&count); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("count cached messages: %w", err)
	}
	evicted := make([]store.CachedMessage, 0)
	if overflow := count - maxCachedMessages; overflow > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT account_id, chat_jid, msg_id, sender_jid, from_me, ts, kind, body, media_path, media_mime, view_once, view_once_forwarded, expires_at
			FROM messages WHERE account_id = ? ORDER BY ts ASC, msg_id ASC LIMIT ?`, message.AccountID, overflow)
		if err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("select old cached messages: %w", err)
		}
		for rows.Next() {
			var old store.CachedMessage
			err := scanCachedMessage(rows, &old)
			if err != nil {
				_ = rows.Close()
				_ = tx.Rollback()
				return nil, fmt.Errorf("scan old cached message: %w", err)
			}
			evicted = append(evicted, old)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return nil, fmt.Errorf("iterate old cached messages: %w", err)
		}
		if err := rows.Close(); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("close old cached messages: %w", err)
		}
		for _, old := range evicted {
			if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, old.AccountID, old.ChatJID, old.MessageID); err != nil {
				_ = tx.Rollback()
				return nil, fmt.Errorf("evict old cached message: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, old.AccountID, old.ChatJID, old.MessageID); err != nil {
				_ = tx.Rollback()
				return nil, fmt.Errorf("evict old message edit history: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit cached message: %w", err)
	}
	return evicted, nil
}

// GetMessage retrieves one cached message by its WhatsApp identity.
func (s *Store) GetMessage(ctx context.Context, accountID, chatJID, messageID string) (store.CachedMessage, bool, error) {
	var message store.CachedMessage
	err := scanCachedMessage(s.db.QueryRowContext(ctx, `SELECT account_id, chat_jid, msg_id, sender_jid, from_me, ts, kind, body, media_path, media_mime, view_once, view_once_forwarded, expires_at
		FROM messages WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, accountID, chatJID, messageID), &message)
	if errors.Is(err, sql.ErrNoRows) {
		return store.CachedMessage{}, false, nil
	}
	if err != nil {
		return store.CachedMessage{}, false, fmt.Errorf("read cached message: %w", err)
	}
	return message, true, nil
}

// SetMediaPath associates a completed media file with a cached message.
func (s *Store) SetMediaPath(ctx context.Context, accountID, chatJID, messageID, path, mime string) error {
	if len(path) > 4096 || len(mime) > 255 {
		return errors.New("media metadata is too long")
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE messages SET media_path = ?, media_mime = ? WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, path, mime, accountID, chatJID, messageID); err != nil {
		return fmt.Errorf("set cached media path: %w", err)
	}
	return nil
}

// SaveMessageEdit appends a bounded edit-history version and updates cached text.
func (s *Store) SaveMessageEdit(ctx context.Context, accountID, chatJID, messageID, body string, editedAt int64) error {
	if len(body) > 4096 || editedAt <= 0 {
		return errors.New("edited message content is invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin message edit: %w", err)
	}
	var nextVersion int
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) + 1 FROM message_edits
		WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, accountID, chatJID, messageID).Scan(&nextVersion)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("read message edit version: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO message_edits(account_id, chat_jid, msg_id, version, body, ts)
		VALUES (?, ?, ?, ?, ?, ?)`, accountID, chatJID, messageID, nextVersion, body, editedAt); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("write message edit history: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?
		AND version <= ?`, accountID, chatJID, messageID, nextVersion-10); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("trim message edit history: %w", err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE messages SET body = ? WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`,
		body, accountID, chatJID, messageID)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("update cached message edit: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("check cached message edit: %w", err)
	}
	if updated == 0 {
		_ = tx.Rollback()
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit message edit: %w", err)
	}
	return nil
}

// MarkViewOnceForwarded atomically records successful one-time forwarding.
func (s *Store) MarkViewOnceForwarded(ctx context.Context, accountID, chatJID, messageID string) (bool, error) {
	result, err := s.db.ExecContext(ctx, `UPDATE messages SET view_once_forwarded = 1
		WHERE account_id = ? AND chat_jid = ? AND msg_id = ? AND view_once = 1 AND view_once_forwarded = 0`,
		accountID, chatJID, messageID)
	if err != nil {
		return false, fmt.Errorf("mark view-once message forwarded: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check view-once forwarding state: %w", err)
	}
	return updated > 0, nil
}

// ClearMediaPath removes a stale media-file reference without deleting message text.
func (s *Store) ClearMediaPath(ctx context.Context, accountID, chatJID, messageID string) error {
	return s.SetMediaPath(ctx, accountID, chatJID, messageID, "", "")
}

// DeleteExpiredMessages removes expired rows and returns them for file cleanup.
func (s *Store) DeleteExpiredMessages(ctx context.Context, now int64) ([]store.CachedMessage, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin expired message cleanup: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT account_id, chat_jid, msg_id, sender_jid, from_me, ts, kind, body, media_path, media_mime, view_once, view_once_forwarded, expires_at
		FROM messages WHERE expires_at <= ?`, now)
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("select expired messages: %w", err)
	}
	expired := make([]store.CachedMessage, 0)
	for rows.Next() {
		var message store.CachedMessage
		err := scanCachedMessage(rows, &message)
		if err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return nil, fmt.Errorf("scan expired message: %w", err)
		}
		expired = append(expired, message)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return nil, fmt.Errorf("iterate expired messages: %w", err)
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("close expired messages: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE expires_at <= ?`, now); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("delete expired messages: %w", err)
	}
	for _, message := range expired {
		if _, err := tx.ExecContext(ctx, `DELETE FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, message.AccountID, message.ChatJID, message.MessageID); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("delete expired message edit history: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit expired message cleanup: %w", err)
	}
	return expired, nil
}

// ListMessages returns the bounded cache rows for one account.
func (s *Store) ListMessages(ctx context.Context, accountID string) ([]store.CachedMessage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account_id, chat_jid, msg_id, sender_jid, from_me, ts, kind, body, media_path, media_mime, view_once, view_once_forwarded, expires_at
		FROM messages WHERE account_id = ? ORDER BY ts ASC, msg_id ASC LIMIT ?`, accountID, maxCachedMessages)
	if err != nil {
		return nil, fmt.Errorf("list cached messages: %w", err)
	}
	defer rows.Close()
	messages := make([]store.CachedMessage, 0)
	for rows.Next() {
		var message store.CachedMessage
		err := scanCachedMessage(rows, &message)
		if err != nil {
			return nil, fmt.Errorf("scan cached message: %w", err)
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cached messages: %w", err)
	}
	return messages, nil
}

// DeleteMessages removes an account's cached rows and returns paths for cleanup.
func (s *Store) DeleteMessages(ctx context.Context, accountID string) ([]store.CachedMessage, error) {
	messages, err := s.ListMessages(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM messages WHERE account_id = ?`, accountID); err != nil {
		return nil, fmt.Errorf("delete cached messages: %w", err)
	}
	return messages, nil
}

// DeleteMessage removes one cached row and returns no media-file cleanup information.
func (s *Store) DeleteMessage(ctx context.Context, accountID, chatJID, messageID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin cached message delete: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, accountID, chatJID, messageID); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("delete cached message: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, accountID, chatJID, messageID); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("delete cached message edit history: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit cached message delete: %w", err)
	}
	return nil
}

func scanCachedMessage(row interface{ Scan(...any) error }, message *store.CachedMessage) error {
	var fromMe, viewOnce, forwarded int
	err := row.Scan(
		&message.AccountID, &message.ChatJID, &message.MessageID, &message.SenderJID,
		&fromMe, &message.Timestamp, &message.Kind, &message.Body, &message.MediaPath,
		&message.MediaMIME, &viewOnce, &forwarded, &message.ExpiresAt,
	)
	message.FromMe = fromMe != 0
	message.ViewOnce = viewOnce != 0
	message.Forwarded = forwarded != 0
	return err
}

func validateCachedMessage(message store.CachedMessage) error {
	if strings.TrimSpace(message.AccountID) == "" || message.ChatJID == "" || message.MessageID == "" || message.SenderJID == "" {
		return errors.New("cached message identifiers must not be empty")
	}
	if len(message.AccountID) > 128 || len(message.ChatJID) > 512 || len(message.MessageID) > 256 || len(message.SenderJID) > 512 {
		return errors.New("cached message identifier is too long")
	}
	if len(message.Body) > 4096 || len(message.MediaPath) > 4096 || len(message.MediaMIME) > 255 {
		return errors.New("cached message content is too long")
	}
	if message.Timestamp <= 0 || message.ExpiresAt <= message.Timestamp {
		return errors.New("cached message timestamp is invalid")
	}
	switch message.Kind {
	case "text", "image", "video", "audio", "document", "sticker", "other":
		return nil
	default:
		return errors.New("cached message kind is invalid")
	}
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
