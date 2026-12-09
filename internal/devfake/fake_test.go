//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package devfake

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xProgress/wagopher/internal/cache"
	"github.com/0xProgress/wagopher/internal/features"
	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestDevAPIInjectsEventsAndReadsOutbox(t *testing.T) {
	backend := New(nil)
	var received *events.Message
	backend.AddEventHandler(func(event any) {
		received, _ = event.(*events.Message)
	})
	handler := backend.Handler()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/dev/events/text", strings.NewReader(`{"text":"hello"}`)))
	if response.Code != http.StatusConflict {
		t.Fatalf("unlinked injection status = %d, want conflict", response.Code)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/dev/link", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("link status = %d", response.Code)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/dev/events/text", strings.NewReader(`{"text":"/ping","from_me":true}`)))
	if response.Code != http.StatusAccepted {
		t.Fatalf("injection status = %d, body = %s", response.Code, response.Body.String())
	}
	if received == nil || !received.Info.IsFromMe || received.Message.GetConversation() != "/ping" {
		t.Fatalf("unexpected injected message: %#v", received)
	}

	if err := backend.SendText(context.Background(), backend.OwnJID(), "pong"); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/dev/messages", nil))
	var outbox []SentMessage
	if err := json.Unmarshal(response.Body.Bytes(), &outbox); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || len(outbox) != 1 || outbox[0].Text != "pong" {
		t.Fatalf("unexpected fake outbox: %#v", outbox)
	}
}

func TestDevAPIInjectsMediaRevokesAndEdits(t *testing.T) {
	backend := New(nil)
	backend.linked = true
	var received []*events.Message
	backend.AddEventHandler(func(event any) {
		message, _ := event.(*events.Message)
		received = append(received, message)
	})
	handler := backend.Handler()
	chat := "15550000001@s.whatsapp.net"

	for _, injection := range []struct {
		path string
		body string
	}{
		{"/dev/events/media", `{"chat":"` + chat + `","id":"media-1","kind":"image","view_once":true}`},
		{"/dev/events/revoke", `{"chat":"` + chat + `","target_id":"media-1"}`},
		{"/dev/events/edit", `{"chat":"` + chat + `","id":"media-1","text":"edited"}`},
		{"/dev/events/reaction", `{"chat":"` + chat + `","target_id":"media-1","text":"👀","from_me":true}`},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, injection.path, strings.NewReader(injection.body)))
		if response.Code != http.StatusAccepted {
			t.Fatalf("%s returned %d: %s", injection.path, response.Code, response.Body.String())
		}
	}
	if len(received) != 4 || received[0].Message.GetImageMessage() == nil || received[0].Info.ID != "media-1" || !received[0].IsViewOnce {
		t.Fatalf("unexpected media event: %#v", received)
	}
	if received[1].Message.GetProtocolMessage().GetType() != waE2E.ProtocolMessage_REVOKE {
		t.Fatalf("unexpected revoke event: %#v", received[1].Message)
	}
	if received[2].Info.Edit != types.EditAttributeMessageEdit || !received[2].IsEdit {
		t.Fatalf("unexpected edit event: %#v", received[2])
	}
	if received[3].Message.GetReactionMessage().GetText() != "👀" || !received[3].Info.IsFromMe {
		t.Fatalf("unexpected reaction event: %#v", received[3])
	}
}

func TestSendCachedMediaRecordsTypeWithoutLocalPath(t *testing.T) {
	backend := New(nil)
	path := filepath.Join(t.TempDir(), "media")
	if err := os.WriteFile(path, []byte("fake-media"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := backend.SendCachedMedia(context.Background(), backend.OwnJID(), store.CachedMessage{
		MediaPath: path, MediaMIME: "image/jpeg", Kind: "image", Body: "caption",
	}); err != nil {
		t.Fatal(err)
	}
	outbound := backend.outbox[0]
	if outbound.MediaKind != "image" || outbound.MediaMIME != "image/jpeg" || outbound.Text != "caption" {
		t.Fatalf("unexpected fake media outbox: %#v", outbound)
	}
	if strings.Contains(outbound.MediaMIME+outbound.Text, path) {
		t.Fatalf("local media path leaked into outbox: %#v", outbound)
	}
}

func TestDevAPIViewOnceAutoEndToEnd(t *testing.T) {
	ctx := context.Background()
	settings, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"antiviewonce": "private", "antiviewonce_mode": "auto", "cache_media": "viewonce_only",
	} {
		if err := settings.SetSetting(ctx, "owner", key, value); err != nil {
			t.Fatal(err)
		}
	}
	backend := New(nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cacheService, err := cache.NewService(ctx, t.TempDir(), "owner", settings, settings, backend, logger, cache.Options{
		DiskUsage: func(string) (float64, error) { return 0.1, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cacheService.Close()
	privacy, err := features.NewPrivacyHandler(ctx, "owner", settings, settings, backend, logger)
	if err != nil {
		t.Fatal(err)
	}
	defer privacy.Close()
	backend.AddEventHandler(func(event any) {
		if message, ok := event.(*events.Message); ok {
			cacheService.HandleEvent(message)
			privacy.HandleEvent(message)
		}
	})
	handler := backend.Handler()
	serveJSON(t, handler, http.MethodPost, "/dev/link", `{}`)
	serveJSON(t, handler, http.MethodPost, "/dev/events/media", `{"chat":"15550000001@s.whatsapp.net","id":"auto-view-once","kind":"image","view_once":true}`)
	waitFakeOutbox(t, backend, 1)

	outbox := fakeOutbox(backend)
	if len(outbox) != 2 || outbox[0].Text == "" || outbox[1].MediaKind != "image" {
		t.Fatalf("unexpected auto-mode outbox: %#v", outbox)
	}
	if err := settings.SetSetting(ctx, "owner", "antiviewonce_mode", "react"); err != nil {
		t.Fatal(err)
	}
	serveJSON(t, handler, http.MethodPost, "/dev/events/media", `{"chat":"15550000001@s.whatsapp.net","id":"react-view-once","kind":"audio","view_once":true}`)
	serveJSON(t, handler, http.MethodPost, "/dev/events/reaction", `{"chat":"15550000001@s.whatsapp.net","target_id":"react-view-once","text":"👀","from_me":true}`)
	waitFakeOutbox(t, backend, 2)
	serveJSON(t, handler, http.MethodPost, "/dev/events/reaction", `{"chat":"15550000001@s.whatsapp.net","target_id":"react-view-once","text":"👀","from_me":true}`)
	time.Sleep(50 * time.Millisecond)
	outbox = fakeOutbox(backend)
	mediaCount := 0
	for _, message := range outbox {
		if message.MediaKind != "" {
			mediaCount++
		}
	}
	if mediaCount != 2 {
		t.Fatalf("duplicate reaction forwarded view-once media: %#v", outbox)
	}
}

func TestDevAPIRejectsMalformedAndOversizedEvents(t *testing.T) {
	backend := New(nil)
	backend.linked = true
	handler := backend.Handler()
	for _, body := range []string{
		`{"text":"hello","unknown":true}`,
		`{"text":"` + strings.Repeat("x", maxEventBody) + `"}`,
		`{"text":"hello"} {"text":"extra"}`,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/dev/events/text", strings.NewReader(body)))
		if response.Code != http.StatusBadRequest {
			t.Errorf("body length %d returned status %d, want bad request", len(body), response.Code)
		}
	}
}

func serveJSON(t *testing.T, handler http.Handler, method, path, body string) {
	t.Helper()
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
	if response.Code < 200 || response.Code >= 300 {
		t.Fatalf("%s %s returned %d: %s", method, path, response.Code, response.Body.String())
	}
}

func waitFakeOutbox(t *testing.T, backend *Backend, mediaCount int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		count := 0
		for _, message := range fakeOutbox(backend) {
			if message.MediaKind != "" {
				count++
			}
		}
		if count >= mediaCount {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fake media forwarding timed out")
}

func fakeOutbox(backend *Backend) []SentMessage {
	backend.mu.RLock()
	defer backend.mu.RUnlock()
	return append([]SentMessage(nil), backend.outbox...)
}

func TestOutboxIsBounded(t *testing.T) {
	backend := New(nil)
	for range maxOutbox + 1 {
		if err := backend.SendText(context.Background(), backend.OwnJID(), "x"); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(backend.outbox); got != maxOutbox {
		t.Fatalf("outbox length = %d, want %d", got, maxOutbox)
	}
}
