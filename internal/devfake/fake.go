//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package devfake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

const (
	listenAddress = "127.0.0.1:8081"
	maxOutbox     = 500
	maxEventBody  = 16 << 10
)

// SentMessage is a text message recorded by the fake transport.
type SentMessage struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

type injectTextRequest struct {
	Chat   string `json:"chat"`
	Sender string `json:"sender"`
	Text   string `json:"text"`
	FromMe bool   `json:"from_me"`
}

// Backend simulates pairing, message delivery, and event injection for development.
type Backend struct {
	mu       sync.RWMutex
	handler  func(any)
	outbox   []SentMessage
	linked   bool
	server   *http.Server
	listener net.Listener
	logger   *slog.Logger
}

// New creates an unlinked fake WhatsApp account.
func New(logger *slog.Logger) *Backend {
	if logger == nil {
		logger = slog.Default()
	}
	return &Backend{logger: logger}
}

// AddEventHandler registers the application event router.
func (b *Backend) AddEventHandler(handler func(any)) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handler = handler
	return 1
}

// Connect starts the loopback-only fake API and prints simulated pairing details.
func (b *Backend) Connect(_ context.Context, pairPhone string) error {
	listener, err := net.Listen("tcp", listenAddress)
	if err != nil {
		return fmt.Errorf("start devfake API: %w", err)
	}
	b.mu.Lock()
	b.listener = listener
	b.server = &http.Server{
		Handler:           b.Handler(),
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	server := b.server
	b.mu.Unlock()
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			b.logger.Warn("devfake API stopped")
		}
	}()
	if pairPhone != "" {
		fmt.Println("Development pairing code: DEVFAKE")
	} else {
		fmt.Println("Development QR: DEVFAKE-QR")
	}
	fmt.Println("Devfake API listening on http://127.0.0.1:8081")
	return nil
}

// Handler returns the development-only event and outbox API.
func (b *Backend) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dev/status", b.status)
	mux.HandleFunc("POST /dev/link", b.link)
	mux.HandleFunc("POST /dev/events/text", b.injectText)
	mux.HandleFunc("GET /dev/messages", b.messages)
	return mux
}

// SendText records a fake outbound text message in a bounded outbox.
func (b *Backend) SendText(ctx context.Context, chat types.JID, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if chat.IsEmpty() || len(text) > 4096 {
		return errors.New("invalid fake message")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.outbox = append(b.outbox, SentMessage{To: chat.String(), Text: text})
	if len(b.outbox) > maxOutbox {
		copy(b.outbox, b.outbox[len(b.outbox)-maxOutbox:])
		b.outbox = b.outbox[:maxOutbox]
	}
	return nil
}

// DownloadToFile writes a small deterministic attachment for injected media.
func (b *Backend) DownloadToFile(ctx context.Context, _ whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := io.WriteString(file, "devfake-media"); err != nil {
		return fmt.Errorf("write fake media: %w", err)
	}
	return nil
}

// OwnJID returns the stable simulated account JID.
func (b *Backend) OwnJID() types.JID {
	return types.NewJID("10000000000", types.DefaultUserServer)
}

// Close gracefully shuts down the fake API server.
func (b *Backend) Close() error {
	b.mu.Lock()
	server := b.server
	b.mu.Unlock()
	if server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return fmt.Errorf("stop devfake API: %w", err)
	}
	return nil
}

func (b *Backend) status(w http.ResponseWriter, _ *http.Request) {
	b.mu.RLock()
	linked := b.linked
	b.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"linked":       linked,
		"pairing_qr":   "DEVFAKE-QR",
		"pairing_code": "DEVFAKE",
		"owner_jid":    b.OwnJID().String(),
	})
}

func (b *Backend) link(w http.ResponseWriter, _ *http.Request) {
	b.mu.Lock()
	b.linked = true
	b.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"linked": true})
}

func (b *Backend) injectText(w http.ResponseWriter, r *http.Request) {
	var request injectTextRequest
	if err := decodeRequest(w, r, &request); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	if request.Text == "" || len(request.Text) > 4096 {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	b.mu.RLock()
	linked := b.linked
	b.mu.RUnlock()
	if !linked {
		http.Error(w, "account is not linked", http.StatusConflict)
		return
	}
	chatValue := request.Chat
	if chatValue == "" {
		chatValue = "15550000001@s.whatsapp.net"
	}
	chat, err := types.ParseJID(chatValue)
	if err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	sender := request.Sender
	if sender == "" {
		sender = "15550000001@s.whatsapp.net"
		if request.FromMe {
			sender = b.OwnJID().String()
		}
	}
	senderJID, err := types.ParseJID(sender)
	if err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	message := &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{
			Chat:     chat,
			Sender:   senderJID,
			IsFromMe: request.FromMe,
			IsGroup:  chat.Server == "g.us",
		}},
		Message: &waE2E.Message{Conversation: proto.String(request.Text)},
	}
	b.mu.RLock()
	handler := b.handler
	b.mu.RUnlock()
	if handler == nil {
		http.Error(w, "backend not ready", http.StatusServiceUnavailable)
		return
	}
	handler(message)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "injected"})
}

func (b *Backend) messages(w http.ResponseWriter, _ *http.Request) {
	b.mu.RLock()
	outbox := append([]SentMessage(nil), b.outbox...)
	b.mu.RUnlock()
	writeJSON(w, http.StatusOK, outbox)
}

func decodeRequest(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxEventBody)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}
