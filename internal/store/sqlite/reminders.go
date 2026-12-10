// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
)

const maxPendingReminders = 1000

// CreateReminder persists a bounded reminder for later delivery.
func (s *Store) CreateReminder(ctx context.Context, accountID, chatJID, text string, dueAt time.Time) error {
	if strings.TrimSpace(accountID) == "" || len(accountID) > 128 ||
		strings.TrimSpace(chatJID) == "" || len(chatJID) > 512 ||
		strings.TrimSpace(text) == "" || len([]rune(text)) > 500 ||
		dueAt.Before(time.Now()) || dueAt.After(time.Now().Add(31*24*time.Hour)) {
		return errors.New("reminder details are invalid")
	}
	var pending int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM reminders WHERE account_id = ? AND sent_at IS NULL`, accountID,
	).Scan(&pending); err != nil {
		return fmt.Errorf("count pending reminders: %w", err)
	}
	if pending >= maxPendingReminders {
		return errors.New("pending reminder limit reached")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO reminders(account_id, chat_jid, message, due_at) VALUES (?, ?, ?, ?)`,
		accountID, chatJID, text, dueAt.Unix(),
	)
	if err != nil {
		return fmt.Errorf("save reminder: %w", err)
	}
	return nil
}

// ClaimDueReminders atomically marks due reminders sent before returning them.
func (s *Store) ClaimDueReminders(ctx context.Context, accountID string, now time.Time) ([]store.Reminder, error) {
	if strings.TrimSpace(accountID) == "" || len(accountID) > 128 {
		return nil, errors.New("reminder account is invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin reminder claim: %w", err)
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT id, chat_jid, message FROM reminders
		WHERE account_id = ? AND sent_at IS NULL AND due_at <= ?
		ORDER BY due_at, id LIMIT 100`, accountID, now.Unix(),
	)
	if err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("select due reminders: %w", err)
	}
	var due []store.Reminder
	for rows.Next() {
		var reminder store.Reminder
		if err := rows.Scan(&reminder.ID, &reminder.ChatJID, &reminder.Text); err != nil {
			_ = rows.Close()
			_ = tx.Rollback()
			return nil, fmt.Errorf("read due reminder: %w", err)
		}
		due = append(due, reminder)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		_ = tx.Rollback()
		return nil, fmt.Errorf("iterate due reminders: %w", err)
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("close due reminders: %w", err)
	}
	for _, reminder := range due {
		if _, err := tx.ExecContext(ctx, `UPDATE reminders SET sent_at = ? WHERE id = ? AND sent_at IS NULL`, now.Unix(), reminder.ID); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("claim due reminder: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM reminders WHERE account_id = ? AND sent_at < ?`,
		accountID, now.Add(-7*24*time.Hour).Unix(),
	); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("prune sent reminders: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit reminder claim: %w", err)
	}
	return due, nil
}

var _ store.ReminderStore = (*Store)(nil)
