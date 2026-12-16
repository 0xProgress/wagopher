package web

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"

	"github.com/0xProgress/wagopher/internal/bot"
	"github.com/0xProgress/wagopher/internal/plugin"
	"github.com/0xProgress/wagopher/internal/store"
)

//go:embed static/*
var embeddedStatic embed.FS

const (
	sessionCookieName = "wagopher_session"
	maxJSONBodyBytes  = 64 * 1024
)

type BotManager interface {
	StartQRPairing(ctx context.Context) (<-chan bot.QREvent, error)
	PairWithCode(ctx context.Context, phone string) (string, error)
	ListAccounts(ctx context.Context) []bot.AccountInfo
	DisconnectAccount(ctx context.Context, accountJID string) error
	Client(accountJID string) (*whatsmeow.Client, bool)
}

type PluginRegistry interface {
	List() []plugin.Plugin
	Get(name string) (plugin.Plugin, bool)
}

type DataStore interface {
	GetAccount(ctx context.Context, accountJID string) (store.AccountSettings, error)
	SaveAccount(ctx context.Context, cfg store.AccountSettings) error
	GetPluginConfig(ctx context.Context, accountJID string, p plugin.Plugin) (enabled bool, scope plugin.ChatScope, merged map[string]any, err error)
	SavePluginConfig(ctx context.Context, accountJID, pluginName string, enabled bool, scope plugin.ChatScope, values map[string]any) error

	SetAccountPassword(ctx context.Context, phoneDigits, accountJID, plainPassword string) error
	HasAccountPassword(ctx context.Context, phoneDigits string) (bool, error)
	VerifyAccountPassword(ctx context.Context, phoneDigits, plainPassword string) (bool, error)
	CreateLoginCode(ctx context.Context, phoneDigits string, ttl time.Duration) (string, error)
	ConsumeLoginCode(ctx context.Context, phoneDigits, code string) (bool, error)
	CreateWebSession(ctx context.Context, phoneDigits string, ttl time.Duration) (string, time.Time, error)
	CreateWebSessionWithJID(ctx context.Context, phoneDigits, accountJID string, ttl time.Duration) (string, time.Time, error)
	ValidateWebSession(ctx context.Context, token string) (string, bool, error)
	ValidateWebSessionWithJID(ctx context.Context, token string) (phoneDigits, accountJID string, valid bool, err error)
	DeleteWebSession(ctx context.Context, token string) error
}

type rateEntry struct {
	count   int
	resetAt time.Time
}

type fixedLimiter struct {
	mu      sync.Mutex
	entries map[string]rateEntry
	limit   int
	window  time.Duration
}

func newFixedLimiter(limit int, window time.Duration) *fixedLimiter {
	return &fixedLimiter{
		entries: make(map[string]rateEntry),
		limit:   limit,
		window:  window,
	}
}

func (l *fixedLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.entries) > 4096 {
		for k, v := range l.entries {
			if now.After(v.resetAt) {
				delete(l.entries, k)
			}
		}
	}

	e, ok := l.entries[key]
	if !ok || now.After(e.resetAt) {
		l.entries[key] = rateEntry{count: 1, resetAt: now.Add(l.window)}
		return true
	}
	if e.count >= l.limit {
		return false
	}
	e.count++
	l.entries[key] = e
	return true
}

type Server struct {
	store     DataStore
	registry  PluginRegistry
	manager   BotManager
	logger    *slog.Logger
	startedAt time.Time

	loginLimiter  *fixedLimiter
	otpReqLimiter *fixedLimiter
	otpVerLimiter *fixedLimiter
	pairLimiter   *fixedLimiter
}

func NewServer(st DataStore, reg PluginRegistry, mgr BotManager, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		store:         st,
		registry:      reg,
		manager:       mgr,
		logger:        logger,
		startedAt:     time.Now(),
		loginLimiter:  newFixedLimiter(10, time.Minute),
		otpReqLimiter: newFixedLimiter(5, time.Minute),
		otpVerLimiter: newFixedLimiter(10, time.Minute),
		pairLimiter:   newFixedLimiter(6, time.Minute),
	}
}

func (s *Server) ProvisionInitialPassword(ctx context.Context, accountJID string) error {
	digits := store.DigitsOnly(accountJID)
	if digits == "" {
		return fmt.Errorf("missing digits for account %s", accountJID)
	}
	hasPass, err := s.store.HasAccountPassword(ctx, digits)
	if err != nil {
		return err
	}
	if hasPass {
		return nil
	}

	plainPass, err := generateInitialPassword(14)
	if err != nil {
		return err
	}
	if err := s.store.SetAccountPassword(ctx, digits, accountJID, plainPass); err != nil {
		return err
	}

	client, ok := s.manager.Client(accountJID)
	if !ok || client == nil || !client.IsConnected() {
		return nil
	}

	selfJID := types.NewJID(digits, types.DefaultUserServer)
	if client.Store != nil && client.Store.ID != nil {
		selfJID = client.Store.ID.ToNonAD()
	}
	msgText := fmt.Sprintf(
		"╭─ *Wagopher Console Access* ─╮\n"+
			"│ *Account:* `%s`\n"+
			"│ *Initial Password:* `%s`\n"+
			"╰────────────────────────╯\n"+
			"_Save this password to sign in on the web UI, then update it using your password command when ready._",
		digits, plainPass,
	)
	_, sendErr := client.SendMessage(ctx, selfJID, &waE2E.Message{
		Conversation: new(msgText),
	})
	return sendErr
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	notFoundJSON := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	}
	mux.HandleFunc("POST /api/auth/register", notFoundJSON)
	mux.HandleFunc("POST /api/pair/complete", notFoundJSON)

	mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	mux.HandleFunc("POST /api/auth/request-code", s.handleAuthRequestCode)
	mux.HandleFunc("POST /api/auth/verify-code", s.handleAuthVerifyCode)
	mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	mux.HandleFunc("GET /api/auth/me", s.handleAuthMe)

	mux.HandleFunc("POST /api/pair/code", s.pairGuard(s.handlePairCode))
	mux.HandleFunc("GET /api/pair/qr", s.pairGuard(s.handlePairQR))

	mux.HandleFunc("GET /api/overview", s.requireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/accounts", s.requireAuth(s.handleListAccounts))
	mux.HandleFunc("DELETE /api/accounts/{jid}", s.requireAuth(s.handleDisconnectAccount))
	mux.HandleFunc("GET /api/accounts/{jid}/state", s.requireAuth(s.handleGetAccountState))
	mux.HandleFunc("PUT /api/accounts/{jid}/settings", s.requireAuth(s.handleSaveAccountSettings))
	mux.HandleFunc("PUT /api/accounts/{jid}/plugins/{name}", s.requireAuth(s.handleSavePluginConfig))

	subFS, err := fs.Sub(embeddedStatic, "static")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(subFS))

	pageRoutes := map[string]string{
		"/":               "static/index.html",
		"/index.html":     "static/index.html",
		"/login":          "static/login.html",
		"/login.html":     "static/login.html",
		"/pair":           "static/pair.html",
		"/pair.html":      "static/pair.html",
		"/dashboard":      "static/dashboard.html",
		"/dashboard.html": "static/dashboard.html",
		"/settings":       "static/settings.html",
		"/settings.html":  "static/settings.html",
	}

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if asset, ok := pageRoutes[r.URL.Path]; ok {
			data, readErr := embeddedStatic.ReadFile(asset)
			if readErr != nil {
				http.Error(w, "ui unavailable", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(data)
			return
		}
		fileServer.ServeHTTP(w, r)
	})

	return s.securityHeaders(mux)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' https://fonts.googleapis.com 'unsafe-inline'; font-src 'self' https://fonts.gstatic.com; img-src 'self' data:; connect-src 'self'")
		next.ServeHTTP(w, r)
	})
}

type sessionIdentity struct {
	PhoneDigits string
	AccountJID  string
}

type authSessionKey struct{}

func currentSession(ctx context.Context) sessionIdentity {
	val, _ := ctx.Value(authSessionKey{}).(sessionIdentity)
	return sessionIdentity{
		PhoneDigits: store.DigitsOnly(val.PhoneDigits),
		AccountJID:  strings.TrimSpace(val.AccountJID),
	}
}

func (s *Server) ownsAccount(ctx context.Context, accountJID string) bool {
	sess := currentSession(ctx)
	targetDigits := store.DigitsOnly(accountJID)
	if targetDigits == "" {
		return false
	}
	if sess.AccountJID != "" {
		return store.DigitsOnly(sess.AccountJID) == targetDigits
	}
	return sess.PhoneDigits != "" && sess.PhoneDigits == targetDigits
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || strings.TrimSpace(cookie.Value) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
			return
		}

		phoneDigits, acctJID, valid, err := s.store.ValidateWebSessionWithJID(r.Context(), cookie.Value)
		if err != nil || !valid {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired session"})
			return
		}

		ctx := context.WithValue(r.Context(), authSessionKey{}, sessionIdentity{
			PhoneDigits: phoneDigits,
			AccountJID:  acctJID,
		})
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) pairGuard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if !s.pairLimiter.allow("pair:"+ip, time.Now()) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many pairing requests"})
			return
		}
		if len(s.manager.ListAccounts(r.Context())) > 0 {
			s.requireAuth(next)(w, r)
			return
		}
		next(w, r)
	}
}

func clientIP(r *http.Request) string {
	if host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr)); err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func rIsTLS(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	return false
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		MaxAge:   int(time.Until(expiresAt).Seconds()),
		HttpOnly: true,
		Secure:   rIsTLS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   rIsTLS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) findLinkedAccountForPhone(ctx context.Context, phone string) (bot.AccountInfo, bool) {
	digits := store.DigitsOnly(phone)
	if digits == "" {
		return bot.AccountInfo{}, false
	}
	for _, acc := range s.manager.ListAccounts(ctx) {
		if store.DigitsOnly(acc.AccountJID) == digits {
			return acc, true
		}
	}
	return bot.AccountInfo{}, false
}

func generateInitialPassword(length int) (string, error) {
	const charset = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789@#%*"
	if length < 8 {
		length = 12
	}
	var b strings.Builder
	b.Grow(length)
	maxIdx := big.NewInt(int64(len(charset)))
	for i := 0; i < length; i++ {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		b.WriteByte(charset[n.Int64()])
	}
	return b.String(), nil
}

func decodeJSONLimited(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid or oversized json"})
		return false
	}
	return true
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	phoneDigits, acctJID, valid, err := s.store.ValidateWebSessionWithJID(r.Context(), cookie.Value)
	if err != nil || !valid {
		writeJSON(w, http.StatusOK, map[string]any{"authenticated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"phone":         phoneDigits,
		"account_jid":   acctJID,
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	ip := clientIP(r)
	var req struct {
		Phone    string `json:"phone"`
		Password string `json:"password"`
	}
	if !decodeJSONLimited(w, r, &req) {
		return
	}

	digits := store.DigitsOnly(req.Phone)
	if !s.loginLimiter.allow("login:ip:"+ip, now) || (digits != "" && !s.loginLimiter.allow("login:phone:"+digits, now)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many login attempts"})
		return
	}

	if digits == "" || req.Password == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid phone number or password"})
		return
	}

	acc, linked := s.findLinkedAccountForPhone(r.Context(), digits)
	if !linked {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid phone number or password"})
		return
	}

	hasPass, err := s.store.HasAccountPassword(r.Context(), digits)
	if err != nil || !hasPass {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "password not set; use a WhatsApp login code or password command"})
		return
	}

	ok, verifyErr := s.store.VerifyAccountPassword(r.Context(), digits, req.Password)
	if verifyErr != nil || !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid phone number or password"})
		return
	}

	token, exp, err := s.store.CreateWebSessionWithJID(r.Context(), digits, acc.AccountJID, 24*time.Hour)
	if err != nil {
		s.logger.Error("create login session failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		return
	}

	s.setSessionCookie(w, r, token, exp)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"redirect":      "/dashboard",
	})
}

func (s *Server) handleAuthRequestCode(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	ip := clientIP(r)
	var req struct {
		Phone string `json:"phone"`
	}
	if !decodeJSONLimited(w, r, &req) {
		return
	}

	digits := store.DigitsOnly(req.Phone)
	if !s.otpReqLimiter.allow("otpreq:ip:"+ip, now) || (digits != "" && !s.otpReqLimiter.allow("otpreq:phone:"+digits, now)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many code requests"})
		return
	}

	genericOK := func() {
		writeJSON(w, http.StatusOK, map[string]any{
			"sent":    true,
			"message": "If the account is linked and online, a login code has been sent to WhatsApp.",
		})
	}

	if digits == "" {
		genericOK()
		return
	}

	acc, linked := s.findLinkedAccountForPhone(r.Context(), digits)
	if !linked {
		genericOK()
		return
	}

	client, ok := s.manager.Client(acc.AccountJID)
	if !ok || client == nil || !client.IsConnected() {
		genericOK()
		return
	}

	code, err := s.store.CreateLoginCode(r.Context(), digits, 5*time.Minute)
	if err != nil {
		s.logger.Error("create login code failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate login code"})
		return
	}

	targetJID, parseErr := types.ParseJID(acc.AccountJID)
	if parseErr != nil || targetJID.IsEmpty() {
		targetJID = types.NewJID(digits, types.DefaultUserServer)
	} else {
		targetJID = targetJID.ToNonAD()
	}

	msgText := fmt.Sprintf("*Wagopher Login Code*\n> Your verification code is: `%s`\n_Expires in 5 minutes._", code)
	if _, sendErr := client.SendMessage(r.Context(), targetJID, &waE2E.Message{
		Conversation: new(msgText),
	}); sendErr != nil {
		s.logger.Warn("failed to send WhatsApp login code", "jid", targetJID.String(), "err", sendErr)
	}

	genericOK()
}

func (s *Server) handleAuthVerifyCode(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	ip := clientIP(r)
	var req struct {
		Phone string `json:"phone"`
		Code  string `json:"code"`
	}
	if !decodeJSONLimited(w, r, &req) {
		return
	}

	digits := store.DigitsOnly(req.Phone)
	if !s.otpVerLimiter.allow("otpver:ip:"+ip, now) || (digits != "" && !s.otpVerLimiter.allow("otpver:phone:"+digits, now)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many verification attempts"})
		return
	}

	if digits == "" || strings.TrimSpace(req.Code) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired code"})
		return
	}

	acc, linked := s.findLinkedAccountForPhone(r.Context(), digits)
	if !linked {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired code"})
		return
	}

	ok, err := s.store.ConsumeLoginCode(r.Context(), digits, req.Code)
	if err != nil {
		s.logger.Error("consume login code failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to verify code"})
		return
	}
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired code"})
		return
	}

	token, exp, err := s.store.CreateWebSessionWithJID(r.Context(), digits, acc.AccountJID, 24*time.Hour)
	if err != nil {
		s.logger.Error("create otp session failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create session"})
		return
	}

	s.setSessionCookie(w, r, token, exp)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"redirect":      "/dashboard",
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		_ = s.store.DeleteWebSession(r.Context(), cookie.Value)
	}
	s.clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	allAccounts := s.manager.ListAccounts(r.Context())
	owned := make([]bot.AccountInfo, 0, len(allAccounts))
	for _, acc := range allAccounts {
		if s.ownsAccount(r.Context(), acc.AccountJID) {
			owned = append(owned, acc)
		}
	}
	pluginsList := s.registry.List()

	writeJSON(w, http.StatusOK, map[string]any{
		"uptime_seconds":  int64(time.Since(s.startedAt).Seconds()),
		"started_at":      s.startedAt.UTC().Format(time.RFC3339),
		"commands_loaded": len(pluginsList),
		"accounts_count":  len(owned),
		"accounts":        owned,
	})
}

func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	allAccounts := s.manager.ListAccounts(r.Context())
	owned := make([]bot.AccountInfo, 0, len(allAccounts))
	for _, acc := range allAccounts {
		if s.ownsAccount(r.Context(), acc.AccountJID) {
			owned = append(owned, acc)
		}
	}
	writeJSON(w, http.StatusOK, owned)
}

func (s *Server) handlePairCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone string `json:"phone"`
	}
	if !decodeJSONLimited(w, r, &req) || strings.TrimSpace(req.Phone) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "phone number is required"})
		return
	}

	code, err := s.manager.PairWithCode(r.Context(), req.Phone)
	if err != nil {
		s.logger.Warn("pair with code failed", "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to request pairing code"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"code": code})
}

func (s *Server) handlePairQR(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	ch, err := s.manager.StartQRPairing(r.Context())
	if err != nil {
		s.logger.Warn("start qr pairing failed", "err", err)
		http.Error(w, "failed to start qr pairing", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	for evt := range ch {
		payload, _ := json.Marshal(evt)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
		flusher.Flush()
	}
}

func (s *Server) handleDisconnectAccount(w http.ResponseWriter, r *http.Request) {
	jid := r.PathValue("jid")
	if !s.ownsAccount(r.Context(), jid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "account does not belong to current session"})
		return
	}
	if err := s.manager.DisconnectAccount(r.Context(), jid); err != nil {
		s.logger.Warn("disconnect account failed", "jid", jid, "err", err)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed to disconnect account"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected"})
}

func (s *Server) handleGetAccountState(w http.ResponseWriter, r *http.Request) {
	jid := r.PathValue("jid")
	if !s.ownsAccount(r.Context(), jid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "account does not belong to current session"})
		return
	}
	acct, err := s.store.GetAccount(r.Context(), jid)
	if err != nil {
		s.logger.Error("get account failed", "jid", jid, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load account state"})
		return
	}

	type pluginState struct {
		Name           string                `json:"name"`
		Description    string                `json:"description"`
		Category       string                `json:"category"`
		Usage          string                `json:"usage"`
		DefaultEnabled bool                  `json:"default_enabled"`
		Enabled        bool                  `json:"enabled"`
		Scope          plugin.ChatScope      `json:"scope"`
		Schema         []plugin.SettingField `json:"schema"`
		Values         map[string]any        `json:"values"`
	}

	allPlugins := s.registry.List()
	items := make([]pluginState, 0, len(allPlugins))
	for _, p := range allPlugins {
		enabled, scope, merged, cfgErr := s.store.GetPluginConfig(r.Context(), jid, p)
		if cfgErr != nil {
			s.logger.Error("get plugin config failed", "jid", jid, "plugin", p.Name(), "err", cfgErr)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load plugin configuration"})
			return
		}
		items = append(items, pluginState{
			Name:           p.Name(),
			Description:    p.Description(),
			Category:       p.Category(),
			Usage:          p.Usage(),
			DefaultEnabled: p.DefaultEnabled(),
			Enabled:        enabled,
			Scope:          scope,
			Schema:         p.Schema(),
			Values:         merged,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"account": acct,
		"plugins": items,
	})
}

func (s *Server) handleSaveAccountSettings(w http.ResponseWriter, r *http.Request) {
	jid := r.PathValue("jid")
	if !s.ownsAccount(r.Context(), jid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "account does not belong to current session"})
		return
	}
	var cfg store.AccountSettings
	if !decodeJSONLimited(w, r, &cfg) {
		return
	}
	cfg.AccountJID = jid

	if err := s.store.SaveAccount(r.Context(), cfg); err != nil {
		s.logger.Error("save account settings failed", "jid", jid, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save account settings"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func (s *Server) handleSavePluginConfig(w http.ResponseWriter, r *http.Request) {
	jid := r.PathValue("jid")
	if !s.ownsAccount(r.Context(), jid) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "account does not belong to current session"})
		return
	}
	name := r.PathValue("name")

	var req struct {
		Enabled bool             `json:"enabled"`
		Scope   plugin.ChatScope `json:"scope"`
		Values  map[string]any   `json:"values"`
	}
	if !decodeJSONLimited(w, r, &req) {
		return
	}

	if err := s.store.SavePluginConfig(r.Context(), jid, name, req.Enabled, req.Scope, req.Values); err != nil {
		s.logger.Error("save plugin config failed", "jid", jid, "plugin", name, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save plugin configuration"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
