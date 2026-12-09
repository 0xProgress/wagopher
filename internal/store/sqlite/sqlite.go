// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/0xProgress/wagopher/internal/store"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store implements the application settings store with SQLite persistence.
type Store struct {
	db            *sql.DB
	mu            sync.Mutex
	cachedFor     string
	settingsCache map[string]string
}

// Open opens the SQLite database and applies all embedded schema migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path must not be empty")
	}
	dsn := path
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		absolutePath, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve database path: %w", err)
		}
		dsnURL := url.URL{Scheme: "file", Path: filepath.ToSlash(absolutePath)}
		query := url.Values{}
		query.Add("_pragma", "foreign_keys(1)")
		query.Add("_pragma", "journal_mode(WAL)")
		query.Add("_pragma", "busy_timeout(5000)")
		query.Add("_pragma", "synchronous(NORMAL)")
		query.Add("_pragma", "cache_size(-2000)")
		dsnURL.RawQuery = query.Encode()
		dsn = dsnURL.String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open SQLite database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("connect to SQLite database: %w", err)
	}
	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_version (version INTEGER NOT NULL)`); err != nil {
		return fmt.Errorf("create migration version table: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO schema_version(version) SELECT 0 WHERE NOT EXISTS (SELECT 1 FROM schema_version)`); err != nil {
		return fmt.Errorf("initialize migration version: %w", err)
	}
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read embedded migrations: %w", err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&current); err != nil {
		return fmt.Errorf("read migration version: %w", err)
	}
	maxVersion := 0
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}
		versionText, _, ok := strings.Cut(file.Name(), "_")
		if !ok {
			return fmt.Errorf("invalid migration filename %q", file.Name())
		}
		version, err := strconv.Atoi(versionText)
		if err != nil || version < 1 {
			return fmt.Errorf("invalid migration version in %q", file.Name())
		}
		if version > maxVersion {
			maxVersion = version
		}
		if version <= current {
			continue
		}
		if version != current+1 {
			return fmt.Errorf("migration sequence gap before %q", file.Name())
		}
		migration, err := migrations.ReadFile(filepath.ToSlash(filepath.Join("migrations", file.Name())))
		if err != nil {
			return fmt.Errorf("read migration %q: %w", file.Name(), err)
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %q: %w", file.Name(), err)
		}
		for _, statement := range strings.Split(string(migration), ";") {
			statement = strings.TrimSpace(statement)
			if statement == "" {
				continue
			}
			if _, err = tx.ExecContext(ctx, statement); err != nil {
				break
			}
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO schema_version(version) VALUES (?)`, version)
		}
		if err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %q: %w", file.Name(), err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %q: %w", file.Name(), err)
		}
		current = version
	}
	if current > maxVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", current, maxVersion)
	}
	return nil
}

// EnsureDefaults inserts missing first-run settings without overwriting user values.
func (s *Store) EnsureDefaults(ctx context.Context, accountID string) error {
	if err := validateAccountID(accountID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin settings defaults: %w", err)
	}
	for key, value := range store.DefaultSettings() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO settings(account_id, key, value) VALUES (?, ?, ?) ON CONFLICT(account_id, key) DO NOTHING`, accountID, key, value); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("insert default setting: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit settings defaults: %w", err)
	}
	return s.loadCacheLocked(ctx, accountID)
}

// GetSetting reads one setting, using the bounded in-memory account cache when available.
func (s *Store) GetSetting(ctx context.Context, accountID, key string) (string, bool, error) {
	if err := validateAccountID(accountID); err != nil {
		return "", false, err
	}
	if !store.IsKnownSetting(key) {
		return "", false, fmt.Errorf("unknown setting %q", key)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedFor == accountID && s.settingsCache != nil {
		value, ok := s.settingsCache[key]
		return value, ok, nil
	}
	var value string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE account_id = ? AND key = ?`, accountID, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read setting: %w", err)
	}
	return value, true, nil
}

// SetSetting validates and writes a setting, refreshing the active cache.
func (s *Store) SetSetting(ctx context.Context, accountID, key, value string) error {
	if err := validateAccountID(accountID); err != nil {
		return err
	}
	if err := store.ValidateSetting(key, value); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO settings(account_id, key, value) VALUES (?, ?, ?) ON CONFLICT(account_id, key) DO UPDATE SET value = excluded.value`, accountID, key, value); err != nil {
		return fmt.Errorf("write setting: %w", err)
	}
	if s.cachedFor != accountID || s.settingsCache == nil {
		s.cachedFor = accountID
		s.settingsCache = make(map[string]string)
	}
	s.settingsCache[key] = value
	return nil
}

// AllSettings returns a copy of the account's current settings.
func (s *Store) AllSettings(ctx context.Context, accountID string) (map[string]string, error) {
	if err := validateAccountID(accountID); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cachedFor == accountID && s.settingsCache != nil {
		return cloneSettings(s.settingsCache), nil
	}
	if err := s.loadCacheLocked(ctx, accountID); err != nil {
		return nil, err
	}
	return cloneSettings(s.settingsCache), nil
}

func (s *Store) loadCacheLocked(ctx context.Context, accountID string) error {
	rows, err := s.db.QueryContext(ctx, `SELECT key, value FROM settings WHERE account_id = ? ORDER BY key`, accountID)
	if err != nil {
		return fmt.Errorf("read settings: %w", err)
	}
	defer rows.Close()
	settings := make(map[string]string, len(store.DefaultSettings()))
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return fmt.Errorf("scan setting: %w", err)
		}
		settings[key] = value
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate settings: %w", err)
	}
	s.cachedFor = accountID
	s.settingsCache = settings
	return nil
}

// Close closes the SQLite database handle.
func (s *Store) Close() error {
	if err := s.db.Close(); err != nil {
		return fmt.Errorf("close SQLite database: %w", err)
	}
	return nil
}

func validateAccountID(accountID string) error {
	if strings.TrimSpace(accountID) == "" || len(accountID) > 128 {
		return errors.New("account ID must contain between 1 and 128 characters")
	}
	return nil
}

func cloneSettings(settings map[string]string) map[string]string {
	copySettings := make(map[string]string, len(settings))
	for key, value := range settings {
		copySettings[key] = value
	}
	return copySettings
}
