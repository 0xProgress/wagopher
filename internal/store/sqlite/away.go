// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/0xProgress/wagopher/internal/store"
)

const maxAwayChats = 10_000

// CanSendAway claims the chat cooldown and prunes old chats beyond the account cap.
func (s *Store) CanSendAway(ctx context.Context, accountID, chatJID string, now, cooldownSeconds int64) (bool, error) {
	if strings.TrimSpace(accountID) == "" || len(accountID) > 128 ||
		strings.TrimSpace(chatJID) == "" || len(chatJID) > 512 || now <= 0 ||
		cooldownSeconds < 1 || cooldownSeconds > 168*60*60 {
		return false, errors.New("away cooldown request is invalid")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin away cooldown: %w", err)
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO away_log(account_id, chat_jid, last_reply)
		VALUES (?, ?, ?)
		ON CONFLICT(account_id, chat_jid) DO UPDATE SET last_reply = excluded.last_reply
		WHERE away_log.last_reply <= ?`, accountID, chatJID, now, now-cooldownSeconds)
	if err != nil {
		_ = tx.Rollback()
		return false, fmt.Errorf("claim away cooldown: %w", err)
	}
	claimedRows, err := result.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return false, fmt.Errorf("check away cooldown: %w", err)
	}
	if claimedRows > 0 {
		_, err = tx.ExecContext(ctx, `DELETE FROM away_log
			WHERE account_id = ? AND chat_jid IN (
				SELECT chat_jid FROM away_log WHERE account_id = ?
				ORDER BY last_reply DESC, chat_jid ASC LIMIT -1 OFFSET ?
			)`, accountID, accountID, maxAwayChats)
		if err != nil {
			_ = tx.Rollback()
			return false, fmt.Errorf("prune away cooldowns: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit away cooldown: %w", err)
	}
	return claimedRows > 0, nil
}

var _ store.AwayStore = (*Store)(nil)
