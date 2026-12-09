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
	"os"
	"strings"
	"sync"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/wa"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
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
	To        string `json:"to"`
	Text      string `json:"text"`
	MediaKind string `json:"media_kind,omitempty"`
	MediaMIME string `json:"media_mime,omitempty"`
}

type injectTextRequest struct {
	Chat   string `json:"chat"`
	Sender string `json:"sender"`
	ID     string `json:"id"`
	Text   string `json:"text"`
	FromMe bool   `json:"from_me"`
}

type injectRevokeRequest struct {
	Chat         string `json:"chat"`
	Sender       string `json:"sender"`
	TargetID     string `json:"target_id"`
	TargetFromMe bool   `json:"target_from_me"`
}

type injectEditRequest struct {
	Chat   string `json:"chat"`
	Sender string `json:"sender"`
	ID     string `json:"id"`
	Text   string `json:"text"`
}

type injectMediaRequest struct {
	Chat     string `json:"chat"`
	Sender   string `json:"sender"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	ViewOnce bool   `json:"view_once"`
}

type injectReactionRequest struct {
	Chat     string `json:"chat"`
	Sender   string `json:"sender"`
	TargetID string `json:"target_id"`
	Text     string `json:"text"`
	FromMe   bool   `json:"from_me"`
}

// Backend simulates pairing, message delivery, and event injection for development.
type Backend struct {
	mu            sync.RWMutex
	handler       func(any)
	outbox        []SentMessage
	linked        bool
	server        *http.Server
	listener      net.Listener
	logger        *slog.Logger
	nextID        uint64
	pairingEvents chan wa.PairingEvent
}

// New creates an unlinked fake WhatsApp account.
func New(logger *slog.Logger) *Backend {
	if logger == nil {
		logger = slog.Default()
	}
	return &Backend{logger: logger, pairingEvents: make(chan wa.PairingEvent, 16)}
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
		b.emitPairing(wa.PairingEvent{Type: "phone_code", Code: "DEVFAKE"})
	} else {
		fmt.Println("Development QR: DEVFAKE-QR")
		b.emitPairing(wa.PairingEvent{Type: "qr", Code: "DEVFAKE-QR"})
	}
	fmt.Println("Devfake API listening on http://127.0.0.1:8081")
	return nil
}

// IsLinked reports whether the fake account has been linked through its local test API.
func (b *Backend) IsLinked() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.linked
}

// IsConnected reports the simulated connection state.
func (b *Backend) IsConnected() bool {
	return b.IsLinked()
}

// StartQR sends a fake pairing QR event for dashboard testing.
func (b *Backend) StartQR(context.Context) error {
	if b.IsLinked() {
		return errors.New("fake account is already linked")
	}
	b.emitPairing(wa.PairingEvent{Type: "qr", Code: "DEVFAKE-QR"})
	return nil
}

// PairingEvents returns the bounded fake pairing event stream.
func (b *Backend) PairingEvents() <-chan wa.PairingEvent {
	return b.pairingEvents
}

// PairPhone returns the fixed phone-pairing code used in development.
func (b *Backend) PairPhone(context.Context, string) (string, error) {
	if b.IsLinked() {
		return "", errors.New("fake account is already linked")
	}
	b.emitPairing(wa.PairingEvent{Type: "phone_code", Code: "DEVFAKE"})
	return "DEVFAKE", nil
}

// Reconnect is an immediate success for the in-process fake account.
func (b *Backend) Reconnect(context.Context) error {
	if !b.IsLinked() {
		return errors.New("fake account is not linked")
	}
	return nil
}

// Logout clears the fake account's linked state.
func (b *Backend) Logout(context.Context) error {
	b.mu.Lock()
	b.linked = false
	b.mu.Unlock()
	return nil
}

func (b *Backend) emitPairing(event wa.PairingEvent) {
	select {
	case b.pairingEvents <- event:
	default:
		select {
		case <-b.pairingEvents:
		default:
		}
		select {
		case b.pairingEvents <- event:
		default:
		}
	}
}

// Handler returns the development-only event and outbox API.
func (b *Backend) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /dev/status", b.status)
	mux.HandleFunc("POST /dev/link", b.link)
	mux.HandleFunc("POST /dev/events/text", b.injectText)
	mux.HandleFunc("POST /dev/events/media", b.injectMedia)
	mux.HandleFunc("POST /dev/events/revoke", b.injectRevoke)
	mux.HandleFunc("POST /dev/events/edit", b.injectEdit)
	mux.HandleFunc("POST /dev/events/reaction", b.injectReaction)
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

// SendCachedMedia records a fake forwarded-media message without exposing its local path.
func (b *Backend) SendCachedMedia(ctx context.Context, chat types.JID, message store.CachedMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if chat.IsEmpty() || message.MediaPath == "" {
		return errors.New("invalid fake media message")
	}
	if _, err := os.Stat(message.MediaPath); err != nil {
		return fmt.Errorf("fake media is unavailable: %w", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.outbox = append(b.outbox, SentMessage{To: chat.String(), Text: message.Body, MediaKind: message.Kind, MediaMIME: message.MediaMIME})
	if len(b.outbox) > maxOutbox {
		copy(b.outbox, b.outbox[len(b.outbox)-maxOutbox:])
		b.outbox = b.outbox[:maxOutbox]
	}
	return nil
}

// SendStickerFile records a generated sticker in the fake outbox.
func (b *Backend) SendStickerFile(ctx context.Context, chat types.JID, path string, _ bool) error {
	return b.recordFile(ctx, chat, path, "sticker", "image/webp")
}

// SendImageFile records a generated image in the fake outbox.
func (b *Backend) SendImageFile(ctx context.Context, chat types.JID, path string) error {
	return b.recordFile(ctx, chat, path, "image", "image/png")
}

// SendMediaFile records a bounded media send in the fake outbox.
func (b *Backend) SendMediaFile(ctx context.Context, chat types.JID, path, mimetype, _ string) error {
	if !strings.HasPrefix(mimetype, "image/") && !strings.HasPrefix(mimetype, "video/") &&
		!strings.HasPrefix(mimetype, "audio/") {
		return errors.New("invalid fake media type")
	}
	kind := strings.SplitN(mimetype, "/", 2)[0]
	return b.recordFile(ctx, chat, path, kind, mimetype)
}

// SetReadReceipts is a no-op in the fake transport.
func (b *Backend) SetReadReceipts(ctx context.Context, _ bool) error {
	return ctx.Err()
}

// MarkStatusRead is a no-op in the fake transport.
func (b *Backend) MarkStatusRead(ctx context.Context, _ *events.Message) error {
	return ctx.Err()
}

func (b *Backend) recordFile(ctx context.Context, chat types.JID, path, kind, mime string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 5<<20 {
		return errors.New("invalid fake media file")
	}
	if chat.IsEmpty() {
		return errors.New("invalid fake media destination")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.outbox = append(b.outbox, SentMessage{To: chat.String(), MediaKind: kind, MediaMIME: mime})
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

// ListChats exposes only the simulated self-chat in development mode.
func (b *Backend) ListChats(_ context.Context, query string) ([]map[string]string, error) {
	const chatName = "Development self-chat"
	if query != "" && !strings.Contains(strings.ToLower(chatName), strings.ToLower(query)) &&
		!strings.Contains(strings.ToLower(b.OwnJID().String()), strings.ToLower(query)) {
		return []map[string]string{}, nil
	}
	return []map[string]string{{"id": b.OwnJID().String(), "name": chatName}}, nil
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
	b.emitPairing(wa.PairingEvent{Type: "success"})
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
		}, ID: types.MessageID(request.ID)},
		Message: &waE2E.Message{Conversation: proto.String(request.Text)},
	}
	if message.Info.ID == "" {
		message.Info.ID = b.newMessageID()
	}
	b.injectEvent(w, message)
}

func (b *Backend) injectRevoke(w http.ResponseWriter, r *http.Request) {
	var request injectRevokeRequest
	if err := decodeRequest(w, r, &request); err != nil || request.TargetID == "" || len(request.TargetID) > 256 {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	chat, sender, ok := b.parseSource(w, request.Chat, request.Sender, false)
	if !ok {
		return
	}
	remoteJID, senderJID := chat.String(), sender.String()
	fromMe := request.TargetFromMe
	message := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == "g.us"},
			ID:            b.newMessageID(),
		},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Key: &waCommon.MessageKey{
				RemoteJID: &remoteJID, Participant: &senderJID,
				ID: &request.TargetID, FromMe: &fromMe,
			},
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		}},
	}
	b.injectEvent(w, message)
}

func (b *Backend) injectEdit(w http.ResponseWriter, r *http.Request) {
	var request injectEditRequest
	if err := decodeRequest(w, r, &request); err != nil || request.ID == "" || request.Text == "" || len(request.Text) > 4096 {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	chat, sender, ok := b.parseSource(w, request.Chat, request.Sender, false)
	if !ok {
		return
	}
	message := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == "g.us"},
			ID:            types.MessageID(request.ID),
			Edit:          types.EditAttributeMessageEdit,
		},
		Message: &waE2E.Message{Conversation: proto.String(request.Text)},
		IsEdit:  true,
	}
	b.injectEvent(w, message)
}

func (b *Backend) injectMedia(w http.ResponseWriter, r *http.Request) {
	var request injectMediaRequest
	if err := decodeRequest(w, r, &request); err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	chat, sender, ok := b.parseSource(w, request.Chat, request.Sender, false)
	if !ok {
		return
	}
	var message *waE2E.Message
	switch request.Kind {
	case "image":
		message = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			Mimetype: proto.String("image/jpeg"), FileLength: proto.Uint64(12),
		}}
	case "video":
		message = &waE2E.Message{VideoMessage: &waE2E.VideoMessage{
			Mimetype: proto.String("video/mp4"), FileLength: proto.Uint64(12),
		}}
	case "audio":
		message = &waE2E.Message{AudioMessage: &waE2E.AudioMessage{
			Mimetype: proto.String("audio/ogg"), FileLength: proto.Uint64(12), PTT: proto.Bool(true),
		}}
	case "sticker":
		message = &waE2E.Message{StickerMessage: &waE2E.StickerMessage{
			Mimetype: proto.String("image/webp"), FileLength: proto.Uint64(12),
		}}
	default:
		http.Error(w, "invalid media kind", http.StatusBadRequest)
		return
	}
	id := types.MessageID(request.ID)
	if id == "" {
		id = b.newMessageID()
	}
	b.injectEvent(w, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: sender, IsGroup: chat.Server == "g.us"},
			ID:            id,
		},
		Message:    message,
		IsViewOnce: request.ViewOnce,
	})
}

func (b *Backend) injectReaction(w http.ResponseWriter, r *http.Request) {
	var request injectReactionRequest
	if err := decodeRequest(w, r, &request); err != nil || request.TargetID == "" || len(request.TargetID) > 256 || len(request.Text) > 32 {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	chat, sender, ok := b.parseSource(w, request.Chat, request.Sender, request.FromMe)
	if !ok {
		return
	}
	targetID := request.TargetID
	b.injectEvent(w, &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{
				Chat: chat, Sender: sender, IsGroup: chat.Server == "g.us", IsFromMe: request.FromMe,
			},
			ID: b.newMessageID(),
		},
		Message: &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
			Key: &waCommon.MessageKey{ID: &targetID}, Text: proto.String(request.Text),
		}},
	})
}

func (b *Backend) parseSource(w http.ResponseWriter, chatValue, senderValue string, fromMe bool) (types.JID, types.JID, bool) {
	if !b.isLinked(w) {
		return types.JID{}, types.JID{}, false
	}
	if chatValue == "" {
		chatValue = "15550000001@s.whatsapp.net"
	}
	chat, err := types.ParseJID(chatValue)
	if err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return types.JID{}, types.JID{}, false
	}
	if senderValue == "" {
		senderValue = "15550000001@s.whatsapp.net"
		if fromMe {
			senderValue = b.OwnJID().String()
		}
	}
	sender, err := types.ParseJID(senderValue)
	if err != nil {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return types.JID{}, types.JID{}, false
	}
	return chat, sender, true
}

func (b *Backend) isLinked(w http.ResponseWriter) bool {
	b.mu.RLock()
	linked := b.linked
	b.mu.RUnlock()
	if !linked {
		http.Error(w, "account is not linked", http.StatusConflict)
		return false
	}
	return true
}

func (b *Backend) injectEvent(w http.ResponseWriter, message *events.Message) {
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

func (b *Backend) newMessageID() types.MessageID {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	return types.MessageID(fmt.Sprintf("dev-%d", b.nextID))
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
