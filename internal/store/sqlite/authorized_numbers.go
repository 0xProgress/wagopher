// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
)

// ListAuthorizedNumbers returns extra login-code recipients for an account.
func (s *Store) ListAuthorizedNumbers(ctx context.Context, accountID string) ([]string, error) {
	if err := validateAccountID(accountID); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT phone_number FROM authorized_numbers WHERE account_id = ? ORDER BY phone_number`, accountID,
	)
	if err != nil {
		return nil, fmt.Errorf("read authorized numbers: %w", err)
	}
	defer rows.Close()
	numbers := make([]string, 0)
	for rows.Next() {
		var number string
		if err := rows.Scan(&number); err != nil {
			return nil, fmt.Errorf("scan authorized number: %w", err)
		}
		numbers = append(numbers, number)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate authorized numbers: %w", err)
	}
	return numbers, nil
}

// AddAuthorizedNumber adds an extra E.164-style login-code recipient.
func (s *Store) AddAuthorizedNumber(ctx context.Context, accountID, number string) error {
	if err := validateAccountID(accountID); err != nil {
		return err
	}
	if !validPhoneDigits(number) {
		return errors.New("authorized number is invalid")
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO authorized_numbers(account_id, phone_number, created_at) VALUES (?, ?, ?)
		ON CONFLICT(account_id, phone_number) DO NOTHING`,
		accountID, number, time.Now().Unix(),
	)
	if err != nil {
		return fmt.Errorf("add authorized number: %w", err)
	}
	return nil
}

// RemoveAuthorizedNumber removes an extra login-code recipient.
func (s *Store) RemoveAuthorizedNumber(ctx context.Context, accountID, number string) error {
	if err := validateAccountID(accountID); err != nil {
		return err
	}
	if !validPhoneDigits(number) {
		return errors.New("authorized number is invalid")
	}
	if _, err := s.db.ExecContext(ctx,
		`DELETE FROM authorized_numbers WHERE account_id = ? AND phone_number = ?`, accountID, number,
	); err != nil {
		return fmt.Errorf("remove authorized number: %w", err)
	}
	return nil
}

func validPhoneDigits(number string) bool {
	if len(number) < 6 || len(number) > 15 || strings.TrimSpace(number) != number {
		return false
	}
	for _, digit := range number {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

var _ store.AuthorizedNumberStore = (*Store)(nil)

func sortedNumbers(numbers []string) []string {
	sort.Strings(numbers)
	return numbers
}
