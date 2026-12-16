package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
	"golang.org/x/crypto/bcrypt"

	"github.com/0xProgress/wagopher/internal/plugin"
)

const maxOTPAttempts = 5

// AccountSettings holds per-account global preferences persisted in SQLite.
type AccountSettings struct {
	AccountJID    string   `json:"account_jid"`
	BotName       string   `json:"bot_name"`
	Prefix        string   `json:"prefix"`
	OwnerOnly     bool     `json:"owner_only"`
	AutoRead      bool     `json:"auto_read"`
	ReactOnCmd    bool     `json:"react_on_cmd"`
	SendToSelf    bool     `json:"send_to_self"`
	CacheTTLHours int      `json:"cache_ttl_hours"`
	CacheMedia    bool     `json:"cache_media"`
	SudoJIDs      []string `json:"sudo_jids"`
}

// CachedMessage stores recent incoming message metadata and optional disk media path
// for anti-delete and anti-edit recovery.
type CachedMessage struct {
	AccountJID string `json:"account_jid"`
	ChatJID    string `json:"chat_jid"`
	MessageID  string `json:"message_id"`
	SenderJID  string `json:"sender_jid"`
	TextBody   string `json:"text_body"`
	MediaType  string `json:"media_type"`
	MediaPath  string `json:"media_path"`
	CreatedAt  int64  `json:"created_at"`
}

// Store wraps SQLite, the whatsmeow sqlstore container, per-account settings,
// plugin configs, auth records, web sessions, and bounded message/media caching.
type Store struct {
	db        *sql.DB
	container *sqlstore.Container
	mediaDir  string
	stopGC    context.CancelFunc
}

func Open(ctx context.Context, dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil && filepath.Dir(dbPath) != "." {
		return nil, fmt.Errorf("create db directory: %w", err)
	}

	dsn := fmt.Sprintf("file:%s?_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000", dbPath)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)

	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate sqlite: %w", err)
	}

	container := sqlstore.NewWithDB(db, "sqlite3", waLog.Noop)
	if err := container.Upgrade(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("upgrade whatsmeow store: %w", err)
	}

	mediaDir := filepath.Join(filepath.Dir(dbPath), "wagopher_cache")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("create media cache dir: %w", err)
	}

	gcCtx, cancel := context.WithCancel(context.Background())
	s := &Store{
		db:        db,
		container: container,
		mediaDir:  mediaDir,
		stopGC:    cancel,
	}

	go s.runCleanupLoop(gcCtx)
	return s, nil
}

func (s *Store) Container() *sqlstore.Container {
	return s.container
}

func (s *Store) MediaDir() string {
	return s.mediaDir
}

func (s *Store) Close() error {
	if s.stopGC != nil {
		s.stopGC()
	}
	return s.db.Close()
}

func migrate(ctx context.Context, db *sql.DB) error {
	schema := `
	CREATE TABLE IF NOT EXISTS account_settings (
		account_jid     TEXT PRIMARY KEY,
		bot_name        TEXT NOT NULL DEFAULT 'Wagopher',
		prefix          TEXT NOT NULL DEFAULT '!',
		owner_only      INTEGER NOT NULL DEFAULT 0,
		auto_read       INTEGER NOT NULL DEFAULT 0,
		react_on_cmd    INTEGER NOT NULL DEFAULT 1,
		send_to_self    INTEGER NOT NULL DEFAULT 1,
		cache_ttl_hours INTEGER NOT NULL DEFAULT 24,
		cache_media     INTEGER NOT NULL DEFAULT 1,
		sudo_jids_json  TEXT NOT NULL DEFAULT '[]'
	);

	CREATE TABLE IF NOT EXISTS plugin_configs (
		account_jid TEXT NOT NULL,
		plugin_name TEXT NOT NULL,
		enabled     INTEGER NOT NULL,
		scope_json  TEXT NOT NULL DEFAULT '{}',
		config_json TEXT NOT NULL DEFAULT '{}',
		PRIMARY KEY (account_jid, plugin_name)
	);

	CREATE TABLE IF NOT EXISTS message_cache (
		account_jid TEXT NOT NULL,
		chat_jid    TEXT NOT NULL,
		message_id  TEXT NOT NULL,
		sender_jid  TEXT NOT NULL,
		text_body   TEXT NOT NULL DEFAULT '',
		media_type  TEXT NOT NULL DEFAULT '',
		media_path  TEXT NOT NULL DEFAULT '',
		created_at  INTEGER NOT NULL,
		PRIMARY KEY (account_jid, chat_jid, message_id)
	);

	CREATE TABLE IF NOT EXISTS auth_accounts (
		phone_digits  TEXT PRIMARY KEY,
		account_jid   TEXT NOT NULL DEFAULT '',
		password_hash TEXT NOT NULL,
		updated_at    INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS auth_login_codes (
		phone_digits TEXT NOT NULL,
		code         TEXT NOT NULL,
		expires_at   INTEGER NOT NULL,
		used         INTEGER NOT NULL DEFAULT 0,
		attempts     INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (phone_digits, code)
	);

	CREATE TABLE IF NOT EXISTS web_sessions (
		token        TEXT PRIMARY KEY,
		phone_digits TEXT NOT NULL,
		account_jid  TEXT NOT NULL DEFAULT '',
		expires_at   INTEGER NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_message_cache_created_at ON message_cache(created_at);
	CREATE INDEX IF NOT EXISTS idx_auth_login_codes_exp ON auth_login_codes(expires_at);
	CREATE INDEX IF NOT EXISTS idx_web_sessions_exp ON web_sessions(expires_at);
	`
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return err
	}
	_, _ = db.ExecContext(ctx, `ALTER TABLE auth_login_codes ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0`)
	_, _ = db.ExecContext(ctx, `ALTER TABLE web_sessions ADD COLUMN account_jid TEXT NOT NULL DEFAULT ''`)
	return nil
}

func (s *Store) EnsureAccount(ctx context.Context, accountJID string) (AccountSettings, error) {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO account_settings (account_jid) VALUES (?)
	`, accountJID)
	if err != nil {
		return AccountSettings{}, fmt.Errorf("ensure account: %w", err)
	}
	return s.GetAccount(ctx, accountJID)
}

func (s *Store) GetAccount(ctx context.Context, accountJID string) (AccountSettings, error) {
	var (
		out      AccountSettings
		sudoJSON string
	)

	err := s.db.QueryRowContext(ctx, `
		SELECT account_jid, bot_name, prefix, owner_only, auto_read, react_on_cmd,
		       send_to_self, cache_ttl_hours, cache_media, sudo_jids_json
		FROM account_settings
		WHERE account_jid = ?
	`, accountJID).Scan(
		&out.AccountJID,
		&out.BotName,
		&out.Prefix,
		&out.OwnerOnly,
		&out.AutoRead,
		&out.ReactOnCmd,
		&out.SendToSelf,
		&out.CacheTTLHours,
		&out.CacheMedia,
		&sudoJSON,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return s.EnsureAccount(ctx, accountJID)
	}
	if err != nil {
		return AccountSettings{}, fmt.Errorf("get account %s: %w", accountJID, err)
	}

	if err := json.Unmarshal([]byte(sudoJSON), &out.SudoJIDs); err != nil {
		out.SudoJIDs = []string{}
	}
	if out.SudoJIDs == nil {
		out.SudoJIDs = []string{}
	}
	return out, nil
}

func (s *Store) SaveAccount(ctx context.Context, cfg AccountSettings) error {
	if cfg.BotName == "" {
		cfg.BotName = "Wagopher"
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "!"
	}
	if cfg.CacheTTLHours <= 0 {
		cfg.CacheTTLHours = 24
	}
	if cfg.SudoJIDs == nil {
		cfg.SudoJIDs = []string{}
	}

	sudoBytes, err := json.Marshal(cfg.SudoJIDs)
	if err != nil {
		return fmt.Errorf("marshal sudo jids: %w", err)
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO account_settings (
			account_jid, bot_name, prefix, owner_only, auto_read, react_on_cmd,
			send_to_self, cache_ttl_hours, cache_media, sudo_jids_json
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_jid) DO UPDATE SET
			bot_name        = excluded.bot_name,
			prefix          = excluded.prefix,
			owner_only      = excluded.owner_only,
			auto_read       = excluded.auto_read,
			react_on_cmd    = excluded.react_on_cmd,
			send_to_self    = excluded.send_to_self,
			cache_ttl_hours = excluded.cache_ttl_hours,
			cache_media     = excluded.cache_media,
			sudo_jids_json  = excluded.sudo_jids_json
	`,
		cfg.AccountJID,
		cfg.BotName,
		cfg.Prefix,
		cfg.OwnerOnly,
		cfg.AutoRead,
		cfg.ReactOnCmd,
		cfg.SendToSelf,
		cfg.CacheTTLHours,
		cfg.CacheMedia,
		string(sudoBytes),
	)
	return err
}

func (s *Store) GetPluginConfig(
	ctx context.Context,
	accountJID string,
	p plugin.Plugin,
) (enabled bool, scope plugin.ChatScope, merged map[string]any, err error) {
	enabled = p.DefaultEnabled()
	scope = p.DefaultScope()
	merged = plugin.DefaultMap(p)

	var (
		dbEnabled  bool
		scopeJSON  string
		configJSON string
	)

	queryErr := s.db.QueryRowContext(ctx, `
		SELECT enabled, scope_json, config_json
		FROM plugin_configs
		WHERE account_jid = ? AND plugin_name = ?
	`, accountJID, strings.ToLower(p.Name())).Scan(&dbEnabled, &scopeJSON, &configJSON)

	if errors.Is(queryErr, sql.ErrNoRows) {
		return enabled, scope, merged, nil
	}
	if queryErr != nil {
		return false, scope, nil, fmt.Errorf("get plugin config: %w", queryErr)
	}

	enabled = dbEnabled

	if scopeJSON != "" && scopeJSON != "{}" {
		var savedScope plugin.ChatScope
		if unmarshalErr := json.Unmarshal([]byte(scopeJSON), &savedScope); unmarshalErr == nil {
			scope = savedScope
		}
	}

	if configJSON != "" && configJSON != "{}" {
		var overrides map[string]any
		if unmarshalErr := json.Unmarshal([]byte(configJSON), &overrides); unmarshalErr == nil {
			maps.Copy(merged, overrides)
		}
	}

	return enabled, scope, merged, nil
}

func (s *Store) SavePluginConfig(
	ctx context.Context,
	accountJID string,
	pluginName string,
	enabled bool,
	scope plugin.ChatScope,
	values map[string]any,
) error {
	if values == nil {
		values = map[string]any{}
	}
	scopeBytes, err := json.Marshal(scope)
	if err != nil {
		return fmt.Errorf("marshal scope: %w", err)
	}
	cfgBytes, err := json.Marshal(values)
	if err != nil {
		return fmt.Errorf("marshal plugin config: %w", err)
	}

	_, err = s.db.ExecContext(ctx, `
		INSERT INTO plugin_configs (account_jid, plugin_name, enabled, scope_json, config_json)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(account_jid, plugin_name) DO UPDATE SET
			enabled     = excluded.enabled,
			scope_json  = excluded.scope_json,
			config_json = excluded.config_json
	`, accountJID, strings.ToLower(pluginName), enabled, string(scopeBytes), string(cfgBytes))
	return err
}

func hashLoginCode(code string) string {
	sum := sha256.Sum256([]byte("wagopher-otp:" + strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func (s *Store) SetAccountPassword(ctx context.Context, phoneDigits, accountJID, plainPassword string) error {
	digits := DigitsOnly(phoneDigits)
	if digits == "" {
		return errors.New("invalid phone number")
	}
	if len(plainPassword) < 6 {
		return errors.New("password must be at least 6 characters")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(plainPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx, `
		INSERT INTO auth_accounts (phone_digits, account_jid, password_hash, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(phone_digits) DO UPDATE SET
			account_jid   = CASE WHEN excluded.account_jid != '' THEN excluded.account_jid ELSE auth_accounts.account_jid END,
			password_hash = excluded.password_hash,
			updated_at    = excluded.updated_at
	`, digits, accountJID, string(hash), time.Now().Unix())
	if err != nil {
		return err
	}

	if accountJID != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM web_sessions WHERE phone_digits = ? OR account_jid = ?`, digits, accountJID); err != nil {
			return err
		}
	} else {
		if _, err := tx.ExecContext(ctx, `DELETE FROM web_sessions WHERE phone_digits = ?`, digits); err != nil {
			return err
		}
	}

	return tx.Commit()
}

func (s *Store) HasAccountPassword(ctx context.Context, phoneDigits string) (bool, error) {
	digits := DigitsOnly(phoneDigits)
	if digits == "" {
		return false, nil
	}
	var exists int
	err := s.db.QueryRowContext(ctx, `
		SELECT 1 FROM auth_accounts WHERE phone_digits = ?
	`, digits).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) VerifyAccountPassword(ctx context.Context, phoneDigits, plainPassword string) (bool, error) {
	digits := DigitsOnly(phoneDigits)
	if digits == "" {
		return false, nil
	}
	var hash string
	err := s.db.QueryRowContext(ctx, `
		SELECT password_hash FROM auth_accounts WHERE phone_digits = ?
	`, digits).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("query auth account: %w", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(plainPassword)); err != nil {
		return false, nil
	}
	return true, nil
}

func (s *Store) CreateLoginCode(ctx context.Context, phoneDigits string, ttl time.Duration) (string, error) {
	digits := DigitsOnly(phoneDigits)
	if digits == "" {
		return "", errors.New("invalid phone number")
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("generate login code: %w", err)
	}
	code := fmt.Sprintf("%06d", n.Int64())
	hashedCode := hashLoginCode(code)
	expiresAt := time.Now().Add(ttl).Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		UPDATE auth_login_codes SET used = 1 WHERE phone_digits = ? AND used = 0
	`, digits); err != nil {
		return "", fmt.Errorf("expire old login codes: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO auth_login_codes (phone_digits, code, expires_at, used, attempts)
		VALUES (?, ?, ?, 0, 0)
		ON CONFLICT(phone_digits, code) DO UPDATE SET
			expires_at = excluded.expires_at,
			used       = 0,
			attempts   = 0
	`, digits, hashedCode, expiresAt); err != nil {
		return "", fmt.Errorf("save login code: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return "", fmt.Errorf("commit login code: %w", err)
	}
	return code, nil
}

func (s *Store) ConsumeLoginCode(ctx context.Context, phoneDigits, code string) (bool, error) {
	digits := DigitsOnly(phoneDigits)
	cleanCode := strings.TrimSpace(code)
	if digits == "" || cleanCode == "" {
		return false, nil
	}

	now := time.Now().Unix()
	hashedInput := hashLoginCode(cleanCode)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var (
		storedHash string
		expiresAt  int64
		used       int
		attempts   int
	)
	err = tx.QueryRowContext(ctx, `
		SELECT code, expires_at, used, attempts
		FROM auth_login_codes
		WHERE phone_digits = ? AND used = 0 AND expires_at >= ?
		ORDER BY expires_at DESC
		LIMIT 1
	`, digits, now).Scan(&storedHash, &expiresAt, &used, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("lookup login code: %w", err)
	}

	if attempts >= maxOTPAttempts {
		if _, err := tx.ExecContext(ctx, `UPDATE auth_login_codes SET used = 1 WHERE phone_digits = ? AND code = ?`, digits, storedHash); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}

	if storedHash != hashedInput {
		nextAttempts := attempts + 1
		markUsed := 0
		if nextAttempts >= maxOTPAttempts {
			markUsed = 1
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE auth_login_codes SET attempts = ?, used = CASE WHEN ? = 1 THEN 1 ELSE used END
			WHERE phone_digits = ? AND code = ?
		`, nextAttempts, markUsed, digits, storedHash); err != nil {
			return false, err
		}
		if err := tx.Commit(); err != nil {
			return false, err
		}
		return false, nil
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE auth_login_codes SET used = 1 WHERE phone_digits = ? AND code = ? AND used = 0
	`, digits, storedHash)
	if err != nil {
		return false, fmt.Errorf("consume login code: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return rows > 0, nil
}

func (s *Store) CreateWebSessionWithJID(ctx context.Context, phoneDigits, accountJID string, ttl time.Duration) (string, time.Time, error) {
	digits := DigitsOnly(phoneDigits)
	if digits == "" {
		digits = "session"
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, fmt.Errorf("generate session token: %w", err)
	}
	token := hex.EncodeToString(raw)
	exp := time.Now().Add(ttl)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO web_sessions (token, phone_digits, account_jid, expires_at)
		VALUES (?, ?, ?, ?)
	`, token, digits, strings.TrimSpace(accountJID), exp.Unix())
	if err != nil {
		return "", time.Time{}, fmt.Errorf("save web session: %w", err)
	}
	return token, exp, nil
}

func (s *Store) CreateWebSession(ctx context.Context, phoneDigits string, ttl time.Duration) (string, time.Time, error) {
	return s.CreateWebSessionWithJID(ctx, phoneDigits, "", ttl)
}

func (s *Store) ValidateWebSessionWithJID(ctx context.Context, token string) (phoneDigits, accountJID string, valid bool, err error) {
	cleanToken := strings.TrimSpace(token)
	if cleanToken == "" {
		return "", "", false, nil
	}

	var expiresAt int64
	err = s.db.QueryRowContext(ctx, `
		SELECT phone_digits, account_jid, expires_at FROM web_sessions WHERE token = ?
	`, cleanToken).Scan(&phoneDigits, &accountJID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, fmt.Errorf("validate web session: %w", err)
	}
	if expiresAt < time.Now().Unix() {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token = ?`, cleanToken)
		return "", "", false, nil
	}
	return phoneDigits, accountJID, true, nil
}

func (s *Store) ValidateWebSession(ctx context.Context, token string) (string, bool, error) {
	phone, _, ok, err := s.ValidateWebSessionWithJID(ctx, token)
	return phone, ok, err
}

func (s *Store) DeleteWebSession(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token = ?`, strings.TrimSpace(token))
	return err
}

func (s *Store) SaveCachedMessage(ctx context.Context, msg CachedMessage) error {
	if msg.CreatedAt == 0 {
		msg.CreatedAt = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO message_cache (
			account_jid, chat_jid, message_id, sender_jid, text_body, media_type, media_path, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(account_jid, chat_jid, message_id) DO UPDATE SET
			text_body  = excluded.text_body,
			media_type = CASE WHEN excluded.media_type != '' THEN excluded.media_type ELSE message_cache.media_type END,
			media_path = CASE WHEN excluded.media_path != '' THEN excluded.media_path ELSE message_cache.media_path END
	`, msg.AccountJID, msg.ChatJID, msg.MessageID, msg.SenderJID, msg.TextBody, msg.MediaType, msg.MediaPath, msg.CreatedAt)
	return err
}

func (s *Store) GetCachedMessage(ctx context.Context, accountJID, chatJID, messageID string) (CachedMessage, bool, error) {
	var out CachedMessage
	err := s.db.QueryRowContext(ctx, `
		SELECT account_jid, chat_jid, message_id, sender_jid, text_body, media_type, media_path, created_at
		FROM message_cache
		WHERE account_jid = ? AND chat_jid = ? AND message_id = ?
	`, accountJID, chatJID, messageID).Scan(
		&out.AccountJID,
		&out.ChatJID,
		&out.MessageID,
		&out.SenderJID,
		&out.TextBody,
		&out.MediaType,
		&out.MediaPath,
		&out.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedMessage{}, false, nil
	}
	if err != nil {
		return CachedMessage{}, false, fmt.Errorf("get cached message: %w", err)
	}
	return out, true, nil
}

func (s *Store) SaveMediaFile(accountJID, messageID, ext string, data []byte) (string, error) {
	safeAcct := sanitizePathPart(accountJID)
	safeMsg := sanitizePathPart(messageID)
	safeExt := sanitizeExt(ext)

	dir := filepath.Join(s.mediaDir, safeAcct)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create account media dir: %w", err)
	}

	fullPath := filepath.Join(dir, safeMsg+safeExt)
	if err := os.WriteFile(fullPath, data, 0o600); err != nil {
		return "", fmt.Errorf("write cached media: %w", err)
	}
	return fullPath, nil
}

func (s *Store) CleanupExpired(ctx context.Context) error {
	now := time.Now().Unix()

	rows, err := s.db.QueryContext(ctx, `
		SELECT mc.account_jid, mc.chat_jid, mc.message_id, mc.media_path
		FROM message_cache mc
		LEFT JOIN account_settings ac ON mc.account_jid = ac.account_jid
		WHERE mc.created_at < (? - COALESCE(ac.cache_ttl_hours, 24) * 3600)
	`, now)
	if err != nil {
		return fmt.Errorf("query expired cache: %w", err)
	}
	defer rows.Close()

	type expiredItem struct {
		accountJID string
		chatJID    string
		messageID  string
		mediaPath  string
	}
	var expired []expiredItem

	for rows.Next() {
		var item expiredItem
		if scanErr := rows.Scan(&item.accountJID, &item.chatJID, &item.messageID, &item.mediaPath); scanErr != nil {
			return scanErr
		}
		expired = append(expired, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, item := range expired {
		if item.mediaPath != "" {
			_ = os.Remove(item.mediaPath)
		}
		_, _ = s.db.ExecContext(ctx, `
			DELETE FROM message_cache
			WHERE account_jid = ? AND chat_jid = ? AND message_id = ?
		`, item.accountJID, item.chatJID, item.messageID)
	}

	_, _ = s.db.ExecContext(ctx, `DELETE FROM auth_login_codes WHERE expires_at < ? OR used = 1`, now)
	_, _ = s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at < ?`, now)
	return nil
}

func (s *Store) runCleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cleanupCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			_ = s.CleanupExpired(cleanupCtx)
			cancel()
		}
	}
}

func DigitsOnly(in string) string {
	var b strings.Builder
	for _, r := range in {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sanitizeExt(ext string) string {
	trimmed := strings.TrimSpace(ext)
	trimmed = strings.TrimPrefix(trimmed, ".")
	if trimmed == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range trimmed {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "." + strings.ToLower(b.String())
}

func sanitizePathPart(in string) string {
	var b strings.Builder
	for _, r := range in {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}
