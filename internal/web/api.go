// SPDX-License-Identifier: AGPL-3.0-only

package web

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/0xProgress/wagopher/internal/cmds"
	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/tools"
	"rsc.io/qr"
)

const (
	sessionCookieName = "wagopher_session"
	maxAPIRequestBody = 32 << 10
	maxLogEntries     = 200
)

// PairingEvent is one safe, client-facing pairing state update.
type PairingEvent struct {
	Type string `json:"type"`
	Code string `json:"code,omitempty"`
}

// PairingController exposes the small pairing surface used by the setup wizard.
type PairingController interface {
	StartQR(ctx context.Context) error
	PairingEvents() <-chan PairingEvent
	PairPhone(ctx context.Context, number string) (string, error)
}

// LogEntry contains a content-free feature event for the dashboard.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Feature string    `json:"feature"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// LogBuffer stores only a bounded number of content-free feature events.
type LogBuffer struct {
	mu          sync.Mutex
	entries     []LogEntry
	subscribers map[chan LogEntry]struct{}
}

// NewLogBuffer creates an empty bounded event log.
func NewLogBuffer() *LogBuffer {
	return &LogBuffer{subscribers: make(map[chan LogEntry]struct{})}
}

// Append stores a feature event and publishes it to current subscribers.
func (b *LogBuffer) Append(entry LogEntry) {
	if entry.Time.IsZero() {
		entry.Time = time.Now()
	}
	if entry.Feature == "" {
		entry.Feature = "system"
	}
	if entry.Level == "" {
		entry.Level = "info"
	}
	b.mu.Lock()
	b.entries = append(b.entries, entry)
	if len(b.entries) > maxLogEntries {
		b.entries = append([]LogEntry(nil), b.entries[len(b.entries)-maxLogEntries:]...)
	}
	for subscriber := range b.subscribers {
		select {
		case subscriber <- entry:
		default:
			select {
			case <-subscriber:
			default:
			}
			select {
			case subscriber <- entry:
			default:
			}
		}
	}
	b.mu.Unlock()
}

// List returns a copy of recent feature events, newest first.
func (b *LogBuffer) List(feature, level string) []LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]LogEntry, 0, len(b.entries))
	for index := len(b.entries) - 1; index >= 0; index-- {
		entry := b.entries[index]
		if feature != "" && entry.Feature != feature {
			continue
		}
		if level != "" && entry.Level != level {
			continue
		}
		result = append(result, entry)
	}
	return result
}

func (b *LogBuffer) subscribe() (chan LogEntry, func()) {
	channel := make(chan LogEntry, 16)
	b.mu.Lock()
	b.subscribers[channel] = struct{}{}
	b.mu.Unlock()
	return channel, func() {
		b.mu.Lock()
		delete(b.subscribers, channel)
		close(channel)
		b.mu.Unlock()
	}
}

// APIOptions provides application dependencies for the dashboard API.
type APIOptions struct {
	Auth            *AuthManager
	Settings        store.Store
	Numbers         store.AuthorizedNumberStore
	AccountID       string
	OwnerNumber     string
	OwnerNumberFunc func() string
	CountryCode     string
	Registry        *cmds.Registry
	Pairing         PairingController
	Linked          func() bool
	Connected       func() bool
	Status          func() map[string]any
	Chats           func(context.Context, string) ([]map[string]string, error)
	Stats           func(context.Context) map[string]any
	WipeCache       func(context.Context) (int64, error)
	Reconnect       func(context.Context) error
	LogoutAccount   func(context.Context) error
	ResetSetupToken func() error
	Doctor          func(context.Context) string
	Tools           func() map[string]tools.Status
	Version         string
	Logger          *slog.Logger
}

// Server serves authenticated JSON endpoints and the bounded live-event feed.
type Server struct {
	options APIOptions
	logs    *LogBuffer
	mux     *http.ServeMux
}

type requestSession struct {
	token string
	csrf  string
	setup bool
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorEnvelope struct {
	Error apiError `json:"error"`
}

//go:embed ui/index.html ui/app.js ui/style.css ui/vendor/alpine-csp.min.js
var dashboardAssets embed.FS

// NewServer constructs the dashboard API handler.
func NewServer(options APIOptions) (*Server, error) {
	if options.Auth == nil || options.Settings == nil {
		return nil, errors.New("web server requires authentication and settings")
	}
	if options.AccountID == "" {
		options.AccountID = "owner"
	}
	if options.Registry == nil {
		options.Registry = cmds.DefaultRegistry()
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	server := &Server{options: options, logs: NewLogBuffer(), mux: http.NewServeMux()}
	server.routes()
	return server, nil
}

// Handler returns the security-header-wrapped API and embedded UI handler.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		writer.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		writer.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'")
		if !strings.HasPrefix(request.URL.Path, "/api/") && request.Method != http.MethodGet {
			http.NotFound(writer, request)
			return
		}
		if !s.isLinked() && strings.HasPrefix(request.URL.Path, "/api/") {
			switch request.URL.Path {
			case "/api/auth/setup", "/api/auth/session", "/api/pair/qr",
				"/api/pair/qr-image", "/api/pair/stream", "/api/pair/phone", "/api/settings", "/api/logs":
			default:
				http.NotFound(writer, request)
				return
			}
		}
		s.mux.ServeHTTP(writer, request)
	})
}

// Logs exposes the content-free feature-event buffer for internal event publishers.
func (s *Server) Logs() *LogBuffer {
	return s.logs
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/auth/session", s.currentSession)
	s.mux.HandleFunc("POST /api/auth/request-code", s.requestCode)
	s.mux.HandleFunc("POST /api/auth/verify", s.verifyCode)
	s.mux.HandleFunc("POST /api/auth/setup", s.setupAuth)
	s.mux.Handle("POST /api/logout", s.protect(true, http.HandlerFunc(s.logout)))
	s.mux.Handle("GET /api/status", s.protect(false, http.HandlerFunc(s.status)))
	s.mux.Handle("GET /api/events", s.protect(false, http.HandlerFunc(s.events)))
	s.mux.Handle("POST /api/pair/qr", s.protect(true, http.HandlerFunc(s.startQR)))
	s.mux.Handle("POST /api/pair/qr-image", s.protect(true, http.HandlerFunc(s.qrImage)))
	s.mux.Handle("GET /api/pair/stream", s.protect(false, http.HandlerFunc(s.pairStream)))
	s.mux.Handle("POST /api/pair/phone", s.protect(true, http.HandlerFunc(s.pairPhone)))
	s.mux.Handle("GET /api/settings", s.protect(false, http.HandlerFunc(s.getSettings)))
	s.mux.Handle("PUT /api/settings/{key}", s.protect(true, http.HandlerFunc(s.putSetting)))
	s.mux.Handle("GET /api/chats", s.protect(false, http.HandlerFunc(s.chats)))
	s.mux.Handle("GET /api/commands", s.protect(false, http.HandlerFunc(s.commands)))
	s.mux.Handle("GET /api/stats", s.protect(false, http.HandlerFunc(s.stats)))
	s.mux.Handle("POST /api/cache/wipe", s.protect(true, http.HandlerFunc(s.wipeCache)))
	s.mux.Handle("GET /api/logs", s.protect(false, http.HandlerFunc(s.getLogs)))
	s.mux.Handle("GET /api/debug-bundle", s.protect(false, http.HandlerFunc(s.debugBundle)))
	s.mux.Handle("POST /api/account/logout", s.protect(true, http.HandlerFunc(s.logoutAccount)))
	s.mux.Handle("POST /api/account/reconnect", s.protect(true, http.HandlerFunc(s.reconnect)))
	s.mux.Handle("GET /api/auth/numbers", s.protect(false, http.HandlerFunc(s.getNumbers)))
	s.mux.Handle("PUT /api/auth/numbers", s.protect(true, http.HandlerFunc(s.putNumber)))
	s.mux.Handle("GET /api/auth/sessions", s.protect(false, http.HandlerFunc(s.getSessions)))
	s.mux.Handle("DELETE /api/auth/sessions", s.protect(true, http.HandlerFunc(s.deleteSessions)))
	s.mux.HandleFunc("/", s.staticNotFound)
}

func (s *Server) protect(csrfRequired bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		cookie, err := request.Cookie(sessionCookieName)
		if err != nil {
			writeAPIError(writer, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
			return
		}
		session, csrf, valid, setup := s.options.Auth.Session(cookie.Value)
		_ = session
		if !valid {
			writeAPIError(writer, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
			return
		}
		linked := s.isLinked()
		if setup && linked {
			s.options.Auth.PromoteSetupSessions()
			s.options.Auth.InvalidateSetupToken()
			setup = false
		}
		if !linked && !setup {
			writeAPIError(writer, http.StatusUnauthorized, "setup_required", "Complete setup from the console link.")
			return
		}
		if setup && !setupPathAllowed(request.URL.Path) {
			writeAPIError(writer, http.StatusForbidden, "setup_only", "Only setup actions are available before linking WhatsApp.")
			return
		}
		if csrfRequired && (len(csrf) != len(request.Header.Get("X-CSRF-Token")) ||
			subtle.ConstantTimeCompare([]byte(csrf), []byte(request.Header.Get("X-CSRF-Token"))) != 1) {
			writeAPIError(writer, http.StatusForbidden, "csrf_failed", "Refresh your session and try again.")
			return
		}
		ctx := context.WithValue(request.Context(), sessionContextKey{}, requestSession{
			token: cookie.Value, csrf: csrf, setup: setup,
		})
		next.ServeHTTP(writer, request.WithContext(ctx))
	})
}

type sessionContextKey struct{}

func setupPathAllowed(path string) bool {
	switch path {
	case "/api/status", "/api/pair/qr", "/api/pair/qr-image", "/api/pair/stream", "/api/pair/phone", "/api/settings", "/api/commands", "/api/logout":
		return true
	default:
		return strings.HasPrefix(path, "/api/settings/")
	}
}

func (s *Server) requestCode(writer http.ResponseWriter, request *http.Request) {
	var body struct {
		Number string `json:"number"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	ip, _, _ := net.SplitHostPort(request.RemoteAddr)
	ctx, cancel := context.WithTimeout(request.Context(), 12*time.Second)
	defer cancel()
	retryAfter, err := s.options.Auth.RequestCode(ctx, ip, body.Number)
	if err != nil {
		s.options.Logger.Warn("dashboard login code could not be sent")
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"message":             "If this number is authorised, a code has been sent to its WhatsApp.",
		"retry_after_seconds": int64(retryAfter.Round(time.Second).Seconds()),
	})
}

func (s *Server) currentSession(writer http.ResponseWriter, request *http.Request) {
	cookie, err := request.Cookie(sessionCookieName)
	if err != nil {
		writeAPIError(writer, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	}
	session, csrf, valid, setup := s.options.Auth.Session(cookie.Value)
	if !valid {
		writeAPIError(writer, http.StatusUnauthorized, "unauthorized", "Sign in to continue.")
		return
	}
	if setup && s.isLinked() {
		s.options.Auth.PromoteSetupSessions()
		s.options.Auth.InvalidateSetupToken()
		setup = false
	}
	writeJSON(writer, http.StatusOK, map[string]any{"csrf_token": csrf, "setup": setup, "expires_at": session.ExpiresAt})
}

func (s *Server) verifyCode(writer http.ResponseWriter, request *http.Request) {
	var body struct {
		Number   string `json:"number"`
		Code     string `json:"code"`
		Remember bool   `json:"remember"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	ip, _, _ := net.SplitHostPort(request.RemoteAddr)
	rawToken, csrf, expires, err := s.options.Auth.VerifyCodeForIP(ip, body.Number, body.Code, body.Remember)
	if err != nil {
		writeAPIError(writer, http.StatusUnauthorized, "invalid_code", "That code is invalid or expired.")
		return
	}
	s.setSessionCookie(writer, request, rawToken, expires)
	writeJSON(writer, http.StatusOK, map[string]string{"csrf_token": csrf})
}

func (s *Server) setupAuth(writer http.ResponseWriter, request *http.Request) {
	if s.isLinked() {
		writeAPIError(writer, http.StatusConflict, "already_linked", "Use WhatsApp login for this account.")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	rawToken, csrf, expires, err := s.options.Auth.RedeemSetupToken(body.Token, false)
	if err != nil {
		writeAPIError(writer, http.StatusUnauthorized, "invalid_setup_token", "Open the setup link printed in the bot console.")
		return
	}
	s.setSessionCookie(writer, request, rawToken, expires)
	writeJSON(writer, http.StatusOK, map[string]string{"csrf_token": csrf})
}

func (s *Server) logout(writer http.ResponseWriter, request *http.Request) {
	session := request.Context().Value(sessionContextKey{}).(requestSession)
	s.options.Auth.Revoke(session.token)
	s.clearSessionCookie(writer, request)
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) status(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, s.statusView())
}

func (s *Server) statusView() map[string]any {
	connected := s.isLinked()
	if s.options.Connected != nil {
		connected = s.options.Connected()
	}
	result := map[string]any{
		"connected": connected, "linked": s.isLinked(), "account": maskNumber(s.ownerNumber()),
		"version": s.options.Version, "uptime_seconds": int64(time.Since(processStartedAt).Seconds()),
		"default_country_code": s.options.CountryCode,
	}
	if s.options.Tools != nil {
		result["tools"] = s.options.Tools()
	}
	if s.options.Status != nil {
		for key, value := range s.options.Status() {
			result[key] = value
		}
	}
	return result
}

var processStartedAt = time.Now()

func (s *Server) events(writer http.ResponseWriter, request *http.Request) {
	streamEvents(writer, request, s.logs, s.statusView)
}

func (s *Server) startQR(writer http.ResponseWriter, request *http.Request) {
	if s.options.Pairing == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "pairing_unavailable", "Pairing is unavailable right now.")
		return
	}
	if err := s.options.Pairing.StartQR(request.Context()); err != nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "pairing_failed", "Could not start WhatsApp pairing.")
		return
	}
	writeJSON(writer, http.StatusAccepted, map[string]bool{"started": true})
}

func (s *Server) qrImage(writer http.ResponseWriter, request *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	if len(body.Code) == 0 || len(body.Code) > 4096 {
		writeAPIError(writer, http.StatusBadRequest, "invalid_qr", "Pairing QR code is invalid.")
		return
	}
	encoded, err := qr.Encode(body.Code, qr.M)
	if err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_qr", "Pairing QR code is invalid.")
		return
	}
	writer.Header().Set("Content-Type", "image/png")
	writer.Header().Set("Cache-Control", "no-store")
	_, _ = writer.Write(encoded.PNG())
}

func (s *Server) pairStream(writer http.ResponseWriter, request *http.Request) {
	if s.options.Pairing == nil || s.options.Pairing.PairingEvents() == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "pairing_unavailable", "Pairing is unavailable right now.")
		return
	}
	streamPairing(writer, request, s.options.Pairing.PairingEvents(), s.options.Auth)
}

func (s *Server) pairPhone(writer http.ResponseWriter, request *http.Request) {
	if s.options.Pairing == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "pairing_unavailable", "Pairing is unavailable right now.")
		return
	}
	var body struct {
		Number string `json:"number"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	number, err := normalizeAuthNumber(body.Number, s.options.CountryCode)
	if err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_number", "Enter a valid phone number.")
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 30*time.Second)
	defer cancel()
	code, err := s.options.Pairing.PairPhone(ctx, number)
	if err != nil {
		writeAPIError(writer, http.StatusBadRequest, "pairing_failed", "Could not create a WhatsApp pairing code.")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]string{"code": code})
}

func (s *Server) getSettings(writer http.ResponseWriter, request *http.Request) {
	settings, err := s.options.Settings.AllSettings(request.Context(), s.options.AccountID)
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "store_error", "Could not load settings.")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"values": settings,
		"metadata": map[string]any{
			"scopes":      []string{"off", "all", "private", "groups", "chats"},
			"defaults":    store.DefaultSettings(),
			"modes":       map[string][]string{"antiviewonce_mode": {"react", "auto"}, "cache_media": {"off", "viewonce_only", "private", "groups", "all"}},
			"cache_ttl_h": map[string]any{"min": 24, "max": 168},
			"cost_hints": map[string]string{
				"cache_media": "Media is stored privately on this device until its retention period expires.",
				"antidelete":  "Messages are forwarded to your self-chat when a cached copy exists.",
			},
		},
	})
}

func (s *Server) putSetting(writer http.ResponseWriter, request *http.Request) {
	key := request.PathValue("key")
	var body struct {
		Value string `json:"value"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	if err := s.options.Settings.SetSetting(request.Context(), s.options.AccountID, key, body.Value); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_value", "That setting value is not valid.")
		return
	}
	feature := "settings"
	if strings.Contains(key, "antidelete") || strings.Contains(key, "antiedit") ||
		strings.Contains(key, "antiviewonce") || strings.Contains(key, "cache_media") ||
		key == "away" || key == "away_groups" {
		feature = "privacy"
	}
	s.logs.Append(LogEntry{Feature: feature, Level: "info", Message: "Updated setting " + key})
	writeJSON(writer, http.StatusOK, map[string]string{"key": key, "value": body.Value})
}

func (s *Server) chats(writer http.ResponseWriter, request *http.Request) {
	if s.options.Chats == nil {
		writeJSON(writer, http.StatusOK, map[string]any{"chats": []map[string]string{}})
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 5*time.Second)
	defer cancel()
	chats, err := s.options.Chats(ctx, request.URL.Query().Get("q"))
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "chats_unavailable", "Could not load chats.")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"chats": chats})
}

func (s *Server) commands(writer http.ResponseWriter, _ *http.Request) {
	result := map[string]any{"commands": s.options.Registry.List()}
	if s.options.Tools != nil {
		result["tools"] = s.options.Tools()
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) stats(writer http.ResponseWriter, request *http.Request) {
	var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	result := map[string]any{
		"heap_bytes": memory.HeapAlloc, "system_bytes": memory.Sys,
		"goroutines": runtime.NumGoroutine(),
	}
	if s.options.Stats != nil {
		for key, value := range s.options.Stats(request.Context()) {
			result[key] = value
		}
	}
	writeJSON(writer, http.StatusOK, result)
}

func (s *Server) wipeCache(writer http.ResponseWriter, request *http.Request) {
	if s.options.WipeCache == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "cache_unavailable", "Cache management is unavailable.")
		return
	}
	freed, err := s.options.WipeCache(request.Context())
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "cache_error", "Could not wipe cached media.")
		return
	}
	s.logs.Append(LogEntry{Feature: "cache", Level: "info", Message: "Cached messages and media cleared"})
	writeJSON(writer, http.StatusOK, map[string]int64{"bytes_freed": freed})
}

func (s *Server) getLogs(writer http.ResponseWriter, request *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]any{"logs": s.logs.List(
		request.URL.Query().Get("feature"), request.URL.Query().Get("level"),
	)})
}

func (s *Server) debugBundle(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
	writer.Header().Set("Content-Disposition", `attachment; filename="wagopher-debug.txt"`)
	_, _ = fmt.Fprintf(writer, "wagopher %s\n", s.options.Version)
	if s.options.Doctor != nil {
		_, _ = io.WriteString(writer, s.options.Doctor(request.Context()))
	}
	_, _ = io.WriteString(writer, "\nRecent feature events:\n")
	for _, entry := range s.logs.List("", "") {
		_, _ = fmt.Fprintf(writer, "%s [%s] %s: %s\n", entry.Time.Format(time.RFC3339), entry.Level, entry.Feature, entry.Message)
	}
}

func (s *Server) logoutAccount(writer http.ResponseWriter, request *http.Request) {
	if s.options.LogoutAccount == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "account_action_unavailable", "Account actions are unavailable.")
		return
	}
	if err := s.options.LogoutAccount(request.Context()); err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "account_action_failed", "Could not log out WhatsApp.")
		return
	}
	s.options.Auth.RevokeAll()
	s.clearSessionCookie(writer, request)
	if s.options.ResetSetupToken != nil {
		if err := s.options.ResetSetupToken(); err != nil {
			writeAPIError(writer, http.StatusInternalServerError, "setup_token_failed", "WhatsApp was unlinked; create a setup token from the console.")
			return
		}
	}
	s.logs.Append(LogEntry{Feature: "account", Level: "info", Message: "WhatsApp account unlinked"})
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) reconnect(writer http.ResponseWriter, request *http.Request) {
	if s.options.Reconnect == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "account_action_unavailable", "Reconnect is unavailable.")
		return
	}
	if err := s.options.Reconnect(request.Context()); err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "account_action_failed", "Could not reconnect WhatsApp.")
		return
	}
	s.logs.Append(LogEntry{Feature: "account", Level: "info", Message: "WhatsApp reconnect requested"})
	writeJSON(writer, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *Server) getNumbers(writer http.ResponseWriter, request *http.Request) {
	numbers := []string{}
	if s.options.Numbers != nil {
		var err error
		numbers, err = s.options.Numbers.ListAuthorizedNumbers(request.Context(), s.options.AccountID)
		if err != nil {
			writeAPIError(writer, http.StatusInternalServerError, "store_error", "Could not load authorised numbers.")
			return
		}
	}
	writeJSON(writer, http.StatusOK, map[string]any{"owner": maskNumber(s.ownerNumber()), "numbers": numbers})
}

func (s *Server) putNumber(writer http.ResponseWriter, request *http.Request) {
	if s.options.Numbers == nil {
		writeAPIError(writer, http.StatusServiceUnavailable, "numbers_unavailable", "Number management is unavailable.")
		return
	}
	var body struct {
		Number string `json:"number"`
		Action string `json:"action"`
	}
	if !decodeBody(writer, request, &body) {
		return
	}
	number, err := normalizeAuthNumber(body.Number, s.options.CountryCode)
	if err != nil || number == s.ownerNumber() {
		writeAPIError(writer, http.StatusBadRequest, "invalid_number", "That number cannot be added or removed.")
		return
	}
	switch body.Action {
	case "add":
		err = s.options.Numbers.AddAuthorizedNumber(request.Context(), s.options.AccountID, number)
	case "remove":
		err = s.options.Numbers.RemoveAuthorizedNumber(request.Context(), s.options.AccountID, number)
	default:
		writeAPIError(writer, http.StatusBadRequest, "invalid_action", "Choose add or remove.")
		return
	}
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "store_error", "Could not update authorised numbers.")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) getSessions(writer http.ResponseWriter, request *http.Request) {
	session := request.Context().Value(sessionContextKey{}).(requestSession)
	writeJSON(writer, http.StatusOK, map[string]any{"sessions": sortedSessionTimes(s.options.Auth.Sessions(session.token))})
}

func (s *Server) deleteSessions(writer http.ResponseWriter, request *http.Request) {
	session := request.Context().Value(sessionContextKey{}).(requestSession)
	s.options.Auth.RevokeOthers(session.token)
	writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) staticNotFound(writer http.ResponseWriter, request *http.Request) {
	if strings.HasPrefix(request.URL.Path, "/api/") {
		http.NotFound(writer, request)
		return
	}
	if !s.isLinked() && request.URL.Path == "/setup" {
		cookie, cookieErr := request.Cookie(sessionCookieName)
		_, _, validSession, setupSession := "", "", false, false
		if cookieErr == nil {
			_, _, validSession, setupSession = s.options.Auth.Session(cookie.Value)
		}
		if !s.options.Auth.HasValidSetupToken(request.URL.Query().Get("token")) && !(validSession && setupSession) {
			http.NotFound(writer, request)
			return
		}
	}
	if !s.isLinked() && (request.URL.Path == "/" || request.URL.Path == "/login") {
		http.NotFound(writer, request)
		return
	}
	var asset string
	contentType := "text/html; charset=utf-8"
	switch request.URL.Path {
	case "/", "/setup", "/login":
		asset = "ui/index.html"
	case "/app.js":
		asset, contentType = "ui/app.js", "text/javascript; charset=utf-8"
	case "/style.css":
		asset, contentType = "ui/style.css", "text/css; charset=utf-8"
	case "/vendor/alpine-csp.min.js":
		asset, contentType = "ui/vendor/alpine-csp.min.js", "text/javascript; charset=utf-8"
	default:
		http.NotFound(writer, request)
		return
	}
	data, err := dashboardAssets.ReadFile(asset)
	if err != nil {
		http.NotFound(writer, request)
		return
	}
	writer.Header().Set("Content-Type", contentType)
	if asset == "ui/index.html" {
		writer.Header().Set("Cache-Control", "no-cache")
	} else {
		writer.Header().Set("Cache-Control", "public, max-age=3600")
	}
	_, _ = writer.Write(data)
}

func (s *Server) isLinked() bool {
	if s.options.Linked != nil {
		return s.options.Linked()
	}
	return s.ownerNumber() != ""
}

func (s *Server) ownerNumber() string {
	if s.options.OwnerNumberFunc != nil {
		return s.options.OwnerNumberFunc()
	}
	return s.options.OwnerNumber
}

func (s *Server) setSessionCookie(writer http.ResponseWriter, request *http.Request, token string, expires time.Time) {
	maxAge := int(time.Until(expires).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	writer.Header().Add("Set-Cookie", (&http.Cookie{
		Name: sessionCookieName, Value: token, Path: "/", HttpOnly: true,
		Secure:   request.TLS != nil || request.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteStrictMode, Expires: expires, MaxAge: maxAge,
	}).String())
}

func (s *Server) clearSessionCookie(writer http.ResponseWriter, request *http.Request) {
	http.SetCookie(writer, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", HttpOnly: true,
		Secure:   request.TLS != nil || request.Header.Get("X-Forwarded-Proto") == "https",
		SameSite: http.SameSiteStrictMode, MaxAge: -1,
	})
}

func streamEvents(writer http.ResponseWriter, request *http.Request, logs *LogBuffer, status func() map[string]any) {
	stream, ok := beginSSE(writer)
	if !ok {
		writeAPIError(writer, http.StatusInternalServerError, "stream_unavailable", "Live updates are unavailable.")
		return
	}
	events, unsubscribe := logs.subscribe()
	defer unsubscribe()
	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-request.Context().Done():
			return
		case entry := <-events:
			if !stream.event("feature", entry) {
				return
			}
		case <-heartbeat.C:
			if !stream.event("status", status()) || !stream.comment("keep-alive") {
				return
			}
		}
	}
}

func streamPairing(writer http.ResponseWriter, request *http.Request, events <-chan PairingEvent, auth *AuthManager) {
	stream, ok := beginSSE(writer)
	if !ok {
		writeAPIError(writer, http.StatusInternalServerError, "stream_unavailable", "Pairing updates are unavailable.")
		return
	}
	for {
		select {
		case <-request.Context().Done():
			return
		case event, open := <-events:
			if !open {
				return
			}
			if event.Type == "success" {
				auth.InvalidateSetupToken()
				auth.PromoteSetupSessions()
			}
			if !stream.event(event.Type, event) {
				return
			}
		}
	}
}

type sseWriter struct {
	writer  http.ResponseWriter
	flusher http.Flusher
}

func beginSSE(writer http.ResponseWriter) (*sseWriter, bool) {
	flusher, ok := writer.(http.Flusher)
	if !ok {
		return nil, false
	}
	writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-cache, no-transform")
	writer.Header().Set("Connection", "keep-alive")
	flusher.Flush()
	return &sseWriter{writer: writer, flusher: flusher}, true
}

func (s *sseWriter) event(name string, data any) bool {
	encoded, err := json.Marshal(data)
	if err != nil {
		return false
	}
	if _, err := fmt.Fprintf(s.writer, "event: %s\ndata: %s\n\n", name, encoded); err != nil {
		return false
	}
	s.flusher.Flush()
	return true
}

func (s *sseWriter) comment(text string) bool {
	if _, err := fmt.Fprintf(s.writer, ": %s\n\n", text); err != nil {
		return false
	}
	s.flusher.Flush()
	return true
}

func decodeBody(writer http.ResponseWriter, request *http.Request, target any) bool {
	request.Body = http.MaxBytesReader(writer, request.Body, maxAPIRequestBody)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_request", "Request body is invalid.")
		return false
	}
	var extra any
	if !errors.Is(decoder.Decode(&extra), io.EOF) {
		writeAPIError(writer, http.StatusBadRequest, "invalid_request", "Request body must contain one JSON value.")
		return false
	}
	return true
}

func writeAPIError(writer http.ResponseWriter, status int, code, message string) {
	writeJSON(writer, status, errorEnvelope{Error: apiError{Code: code, Message: message}})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

func maskNumber(number string) string {
	if len(number) < 5 {
		return ""
	}
	return strings.Repeat("•", len(number)-4) + number[len(number)-4:]
}

func sortedSessionTimes(sessions []SessionView) []SessionView {
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CreatedAt.After(sessions[j].CreatedAt) })
	return sessions
}
