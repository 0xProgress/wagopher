// SPDX-License-Identifier: AGPL-3.0-only

package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/0xProgress/wagopher/internal/cmds"
	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
)

const (
	authCodeTTL       = 5 * time.Minute
	authCodeLen       = 8
	maxCodeAttempts   = 5
	maxAuthEntries    = 4096
	maxSessionEntries = 1000
)

var errInvalidAuth = errors.New("invalid or expired code")

// AuthSender delivers one-time login codes through the linked WhatsApp account.
type AuthSender interface {
	SendText(ctx context.Context, chat types.JID, text string) error
}

// LoadSetupTokenHash reads the persisted setup-token digest without exposing the token.
func LoadSetupTokenHash(dataDir string) ([32]byte, string, error) {
	path := filepath.Join(dataDir, "setup-token.hash")
	info, err := os.Stat(path)
	if err != nil {
		return [32]byte{}, path, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return [32]byte{}, path, errors.New("setup token hash permissions are too broad")
	}
	encoded, err := os.ReadFile(path)
	if err != nil {
		return [32]byte{}, path, fmt.Errorf("read setup token hash: %w", err)
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(encoded)))
	if err != nil || len(raw) != 32 {
		return [32]byte{}, path, errors.New("setup token hash is invalid")
	}
	var hash [32]byte
	copy(hash[:], raw)
	return hash, path, nil
}

// AuthOptions configures code delivery, authorized numbers, and first-run setup.
type AuthOptions struct {
	AccountID       string
	OwnerNumber     string
	OwnerNumberFunc func() string
	DefaultCountry  string
	ProjectName     string
	SetupToken      string
	SetupTokenPath  string
	SetupTokenHash  [32]byte
	HasSetupHash    bool
	Numbers         store.AuthorizedNumberStore
	Sender          AuthSender
}

type codeChallenge struct {
	salt      [16]byte
	hash      [32]byte
	expiresAt time.Time
	attempts  int
}

type authSession struct {
	hash      string
	csrf      string
	createdAt time.Time
	expiresAt time.Time
	remember  bool
	setup     bool
}

// SessionView contains safe session information for the account API.
type SessionView struct {
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Current   bool      `json:"current"`
}

type rateWindow struct {
	times []time.Time
}

// AuthManager handles short-lived codes, setup redemption, sessions, and limits.
type AuthManager struct {
	mu              sync.Mutex
	ownerNumber     string
	ownerNumberFunc func() string
	accountID       string
	defaultCountry  string
	projectName     string
	setupTokenPath  string
	setupHash       [32]byte
	setupValid      bool
	numbers         store.AuthorizedNumberStore
	sender          AuthSender
	codes           map[string]*codeChallenge
	rates           map[string]rateWindow
	sessions        map[string]*authSession
	now             func() time.Time
}

// PrepareSetupToken creates a random token and persists only its SHA-256 hash.
func PrepareSetupToken(dataDir, override string) (string, string, error) {
	token := override
	if token == "" {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return "", "", fmt.Errorf("generate setup token: %w", err)
		}
		token = base64.RawURLEncoding.EncodeToString(raw)
	}
	if len(token) < 24 || len(token) > 256 {
		return "", "", errors.New("setup token must contain between 24 and 256 characters")
	}
	path := filepath.Join(dataDir, "setup-token.hash")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create setup token directory: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return "", "", fmt.Errorf("secure setup token directory: %w", err)
	}
	hash := sha256.Sum256([]byte(token))
	temp, err := os.CreateTemp(dataDir, "setup-token-*")
	if err != nil {
		return "", "", fmt.Errorf("create setup token hash: %w", err)
	}
	tempPath := temp.Name()
	if _, err := temp.WriteString(hex.EncodeToString(hash[:])); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", "", fmt.Errorf("write setup token hash: %w", err)
	}
	if err := temp.Chmod(0o600); err != nil {
		_ = temp.Close()
		_ = os.Remove(tempPath)
		return "", "", fmt.Errorf("secure setup token hash: %w", err)
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempPath)
		return "", "", fmt.Errorf("close setup token hash: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		_ = os.Remove(tempPath)
		return "", "", fmt.Errorf("persist setup token hash: %w", err)
	}
	return token, path, nil
}

// NewAuthManager creates the in-memory OTP and session manager.
func NewAuthManager(options AuthOptions) (*AuthManager, error) {
	if options.Sender == nil {
		return nil, errors.New("authentication requires a message sender")
	}
	if options.ProjectName == "" {
		options.ProjectName = "wagopher"
	}
	if options.AccountID == "" {
		options.AccountID = "owner"
	}
	if options.OwnerNumber != "" {
		normalized, err := cmds.NormalizePhoneNumber(options.OwnerNumber, options.DefaultCountry)
		if err != nil {
			return nil, fmt.Errorf("normalize owner number: %w", err)
		}
		options.OwnerNumber = normalized
	}
	manager := &AuthManager{
		ownerNumber: options.OwnerNumber, ownerNumberFunc: options.OwnerNumberFunc,
		accountID: options.AccountID, defaultCountry: options.DefaultCountry,
		projectName: options.ProjectName, setupTokenPath: options.SetupTokenPath,
		numbers: options.Numbers, sender: options.Sender,
		codes: make(map[string]*codeChallenge), rates: make(map[string]rateWindow),
		sessions: make(map[string]*authSession), now: time.Now,
	}
	if options.SetupToken != "" {
		manager.setupHash = sha256.Sum256([]byte(options.SetupToken))
		manager.setupValid = true
	} else if options.HasSetupHash {
		manager.setupHash = options.SetupTokenHash
		manager.setupValid = true
	}
	return manager, nil
}

// RequestCode sends an OTP only to authorized numbers, preserving a generic response.
func (a *AuthManager) RequestCode(ctx context.Context, ip, rawNumber string) (time.Duration, error) {
	number, numberErr := cmds.NormalizePhoneNumber(rawNumber, a.defaultCountry)
	now := a.now()
	a.mu.Lock()
	allowed, retryAfter := a.allowLocked("global", 10, time.Hour, now)
	if ip != "" {
		ipAllowed, ipWait := a.allowLocked("ip:"+ip, 20, time.Hour, now)
		allowed = ipAllowed && allowed
		if ipWait > retryAfter {
			retryAfter = ipWait
		}
	}
	if numberErr == nil {
		numberAllowed, numberWait := a.allowLocked("number:"+number, 3, 15*time.Minute, now)
		allowed = numberAllowed && allowed
		if numberWait > retryAfter {
			retryAfter = numberWait
		}
	}
	a.mu.Unlock()

	if numberErr != nil || !allowed || !a.isAuthorized(ctx, number) {
		time.Sleep(120 * time.Millisecond)
		return retryAfter, nil
	}
	code, err := generateCode()
	if err != nil {
		return 0, err
	}
	if err := a.storeCode(number, code, authCodeTTL, now); err != nil {
		return 0, err
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	message := fmt.Sprintf("Your %s dashboard login code: %s (valid 5 minutes). If this wasn't you, ignore this message.", a.projectName, code)
	if err := a.sender.SendText(sendCtx, types.NewJID(number, types.DefaultUserServer), message); err != nil {
		a.mu.Lock()
		delete(a.codes, number)
		a.mu.Unlock()
		return 0, fmt.Errorf("send dashboard login code: %w", err)
	}
	return 0, nil
}

func (a *AuthManager) storeCode(number, code string, ttl time.Duration, now time.Time) error {
	challenge := &codeChallenge{expiresAt: now.Add(ttl)}
	if _, err := rand.Read(challenge.salt[:]); err != nil {
		return fmt.Errorf("salt login code: %w", err)
	}
	challenge.hash = hashCode(challenge.salt, code)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pruneCodesLocked(now)
	if len(a.codes) >= maxAuthEntries {
		return errors.New("too many pending authentication codes")
	}
	a.codes[number] = challenge
	return nil
}

// IssueRecoveryCode creates a console-only code that remains valid for ten minutes.
func (a *AuthManager) IssueRecoveryCode() (string, time.Time, error) {
	number := a.ownerNumber
	if a.ownerNumberFunc != nil {
		number = a.ownerNumberFunc()
	}
	number, err := cmds.NormalizePhoneNumber(number, a.defaultCountry)
	if err != nil {
		return "", time.Time{}, errors.New("WhatsApp owner number is unavailable")
	}
	code, err := generateCode()
	if err != nil {
		return "", time.Time{}, err
	}
	now := a.now()
	if err := a.storeCode(number, code, 10*time.Minute, now); err != nil {
		return "", time.Time{}, err
	}
	return code, now.Add(10 * time.Minute), nil
}

// ResetSetupToken replaces the setup token hash after account logout or recovery.
func (a *AuthManager) ResetSetupToken(token, path string) error {
	if len(token) < 24 || len(token) > 256 {
		return errors.New("setup token must contain between 24 and 256 characters")
	}
	hash := sha256.Sum256([]byte(token))
	a.mu.Lock()
	a.setupHash = hash
	a.setupTokenPath = path
	a.setupValid = true
	a.mu.Unlock()
	return nil
}

// HasValidSetupToken checks a token without consuming it.
func (a *AuthManager) HasValidSetupToken(token string) bool {
	if len(token) < 24 || len(token) > 256 {
		return false
	}
	hash := sha256.Sum256([]byte(token))
	a.mu.Lock()
	valid := a.setupValid && subtle.ConstantTimeCompare(a.setupHash[:], hash[:]) == 1
	a.mu.Unlock()
	return valid
}

// VerifyCode consumes one valid code and creates a hashed server-side session.
func (a *AuthManager) VerifyCode(rawNumber, code string, remember bool) (rawToken, csrf string, expires time.Time, err error) {
	number, normalizeErr := cmds.NormalizePhoneNumber(rawNumber, a.defaultCountry)
	if normalizeErr != nil {
		return "", "", time.Time{}, errInvalidAuth
	}
	now := a.now()
	a.mu.Lock()
	challenge := a.codes[number]
	if challenge == nil || now.After(challenge.expiresAt) {
		delete(a.codes, number)
		a.mu.Unlock()
		return "", "", time.Time{}, errInvalidAuth
	}
	actual := hashCode(challenge.salt, code)
	matches := subtle.ConstantTimeCompare(challenge.hash[:], actual[:]) == 1 && validCode(code)
	if !matches {
		challenge.attempts++
		if challenge.attempts >= maxCodeAttempts {
			delete(a.codes, number)
		}
		a.mu.Unlock()
		return "", "", time.Time{}, errInvalidAuth
	}
	delete(a.codes, number)
	a.mu.Unlock()
	ttl := 7 * 24 * time.Hour
	if remember {
		ttl = 30 * 24 * time.Hour
	}
	return a.newSession(remember, false, ttl)
}

// VerifyCodeForIP adds a bounded IP request limit before checking a one-time code.
func (a *AuthManager) VerifyCodeForIP(ip, rawNumber, code string, remember bool) (string, string, time.Time, error) {
	if ip != "" {
		a.mu.Lock()
		allowed, _ := a.allowLocked("verify-ip:"+ip, 30, time.Hour, a.now())
		a.mu.Unlock()
		if !allowed {
			return "", "", time.Time{}, errInvalidAuth
		}
	}
	return a.VerifyCode(rawNumber, code, remember)
}

// RedeemSetupToken grants a short setup session only before the account is linked.
func (a *AuthManager) RedeemSetupToken(token string, linked bool) (rawToken, csrf string, expires time.Time, err error) {
	if linked || len(token) < 24 || len(token) > 256 {
		return "", "", time.Time{}, errInvalidAuth
	}
	actual := sha256.Sum256([]byte(token))
	a.mu.Lock()
	valid := a.setupValid && subtle.ConstantTimeCompare(a.setupHash[:], actual[:]) == 1
	path := a.setupTokenPath
	if valid {
		a.setupValid = false
		for index := range a.setupHash {
			a.setupHash[index] = 0
		}
	}
	a.mu.Unlock()
	if !valid {
		return "", "", time.Time{}, errInvalidAuth
	}
	if path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", "", time.Time{}, fmt.Errorf("consume setup token: %w", err)
		}
	}
	return a.newSession(false, true, 15*time.Minute)
}

// InvalidateSetupToken disables setup redemption and deletes its persisted hash.
func (a *AuthManager) InvalidateSetupToken() {
	a.mu.Lock()
	a.setupValid = false
	for index := range a.setupHash {
		a.setupHash[index] = 0
	}
	a.mu.Unlock()
	if a.setupTokenPath != "" {
		_ = os.Remove(a.setupTokenPath)
	}
}

// Session validates a cookie and refreshes its sliding expiry.
func (a *AuthManager) Session(rawToken string) (SessionView, string, bool, bool) {
	if rawToken == "" || len(rawToken) > 128 {
		return SessionView{}, "", false, false
	}
	hash := sha256.Sum256([]byte(rawToken))
	key := hex.EncodeToString(hash[:])
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	session := a.sessions[key]
	if session == nil || !now.Before(session.expiresAt) {
		delete(a.sessions, key)
		return SessionView{}, "", false, false
	}
	ttl := 7 * 24 * time.Hour
	if session.remember {
		ttl = 30 * 24 * time.Hour
	}
	if session.setup {
		ttl = 15 * time.Minute
	}
	session.expiresAt = now.Add(ttl)
	return SessionView{CreatedAt: session.createdAt, ExpiresAt: session.expiresAt}, session.csrf, true, session.setup
}

// Revoke removes a session associated with a raw cookie token.
func (a *AuthManager) Revoke(rawToken string) {
	hash := sha256.Sum256([]byte(rawToken))
	a.mu.Lock()
	delete(a.sessions, hex.EncodeToString(hash[:]))
	a.mu.Unlock()
}

// RevokeAll invalidates every active session.
func (a *AuthManager) RevokeAll() {
	a.mu.Lock()
	clear(a.sessions)
	a.mu.Unlock()
}

// RevokeOthers removes every session except the caller's current session.
func (a *AuthManager) RevokeOthers(currentToken string) {
	currentHash := sha256.Sum256([]byte(currentToken))
	currentKey := hex.EncodeToString(currentHash[:])
	a.mu.Lock()
	for key := range a.sessions {
		if key != currentKey {
			delete(a.sessions, key)
		}
	}
	a.mu.Unlock()
}

// Sessions returns safe metadata for active sessions.
func (a *AuthManager) Sessions(currentToken string) []SessionView {
	currentHash := sha256.Sum256([]byte(currentToken))
	currentKey := hex.EncodeToString(currentHash[:])
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	sessions := make([]SessionView, 0, len(a.sessions))
	for key, session := range a.sessions {
		if !now.Before(session.expiresAt) {
			delete(a.sessions, key)
			continue
		}
		sessions = append(sessions, SessionView{
			CreatedAt: session.createdAt, ExpiresAt: session.expiresAt, Current: key == currentKey,
		})
	}
	return sessions
}

// PromoteSetupSessions turns setup sessions into normal owner sessions after pairing succeeds.
func (a *AuthManager) PromoteSetupSessions() {
	now := a.now()
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, session := range a.sessions {
		if session.setup {
			session.setup = false
			session.expiresAt = now.Add(7 * 24 * time.Hour)
		}
	}
}

func (a *AuthManager) newSession(remember, setup bool, ttl time.Duration) (string, string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", time.Time{}, fmt.Errorf("generate session token: %w", err)
	}
	csrfBytes := make([]byte, 32)
	if _, err := rand.Read(csrfBytes); err != nil {
		return "", "", time.Time{}, fmt.Errorf("generate CSRF token: %w", err)
	}
	rawToken := base64.RawURLEncoding.EncodeToString(raw)
	csrf := base64.RawURLEncoding.EncodeToString(csrfBytes)
	hash := sha256.Sum256([]byte(rawToken))
	key := hex.EncodeToString(hash[:])
	now := a.now()
	session := &authSession{
		hash: key, csrf: csrf, createdAt: now, expiresAt: now.Add(ttl),
		remember: remember, setup: setup,
	}
	a.mu.Lock()
	a.pruneSessionsLocked(now)
	if len(a.sessions) >= maxSessionEntries {
		oldestKey := ""
		var oldest time.Time
		for sessionKey, item := range a.sessions {
			if oldestKey == "" || item.createdAt.Before(oldest) {
				oldestKey, oldest = sessionKey, item.createdAt
			}
		}
		delete(a.sessions, oldestKey)
	}
	a.sessions[key] = session
	a.mu.Unlock()
	return rawToken, csrf, session.expiresAt, nil
}

func (a *AuthManager) isAuthorized(ctx context.Context, number string) bool {
	if number == "" {
		return false
	}
	ownerNumber := a.ownerNumber
	if a.ownerNumberFunc != nil {
		ownerNumber = a.ownerNumberFunc()
		if normalized, err := cmds.NormalizePhoneNumber(ownerNumber, a.defaultCountry); err == nil {
			ownerNumber = normalized
		}
	}
	if number == ownerNumber {
		return true
	}
	if a.numbers == nil {
		return false
	}
	numbers, err := a.numbers.ListAuthorizedNumbers(ctx, a.accountID)
	if err != nil {
		return false
	}
	for _, authorized := range numbers {
		if subtle.ConstantTimeCompare([]byte(authorized), []byte(number)) == 1 {
			return true
		}
	}
	return false
}

func (a *AuthManager) allowLocked(key string, limit int, period time.Duration, now time.Time) (bool, time.Duration) {
	if len(a.rates) > maxAuthEntries {
		for rateKey, window := range a.rates {
			if len(window.times) == 0 || now.Sub(window.times[len(window.times)-1]) > time.Hour {
				delete(a.rates, rateKey)
			}
		}
		if len(a.rates) > maxAuthEntries {
			return false, period
		}
	}
	window := a.rates[key]
	filtered := window.times[:0]
	for _, timestamp := range window.times {
		if now.Sub(timestamp) < period {
			filtered = append(filtered, timestamp)
		}
	}
	if len(filtered) >= limit {
		window.times = filtered
		a.rates[key] = window
		wait := filtered[0].Add(period).Sub(now)
		if wait < 0 {
			wait = 0
		}
		return false, wait
	}
	window.times = append(filtered, now)
	a.rates[key] = window
	return true, 0
}

func (a *AuthManager) pruneCodesLocked(now time.Time) {
	for number, challenge := range a.codes {
		if now.After(challenge.expiresAt) {
			delete(a.codes, number)
		}
	}
}

func (a *AuthManager) pruneSessionsLocked(now time.Time) {
	for key, session := range a.sessions {
		if now.After(session.expiresAt) {
			delete(a.sessions, key)
		}
	}
}

func generateCode() (string, error) {
	value, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", fmt.Errorf("generate login code: %w", err)
	}
	return fmt.Sprintf("%08d", value.Int64()), nil
}

func hashCode(salt [16]byte, code string) [32]byte {
	hasher := sha256.New()
	_, _ = hasher.Write(salt[:])
	_, _ = hasher.Write([]byte(code))
	var hash [32]byte
	copy(hash[:], hasher.Sum(nil))
	return hash
}

func validCode(code string) bool {
	if len(code) != authCodeLen {
		return false
	}
	for _, digit := range code {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func normalizeAuthNumber(raw, country string) (string, error) {
	return cmds.NormalizePhoneNumber(strings.TrimSpace(raw), country)
}
