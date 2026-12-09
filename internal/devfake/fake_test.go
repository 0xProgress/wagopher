//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package devfake

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xProgress/wagopher/internal/store"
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
		{"/dev/events/media", `{"chat":"` + chat + `","id":"media-1","kind":"image"}`},
		{"/dev/events/revoke", `{"chat":"` + chat + `","target_id":"media-1"}`},
		{"/dev/events/edit", `{"chat":"` + chat + `","id":"media-1","text":"edited"}`},
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, injection.path, strings.NewReader(injection.body)))
		if response.Code != http.StatusAccepted {
			t.Fatalf("%s returned %d: %s", injection.path, response.Code, response.Body.String())
		}
	}
	if len(received) != 3 || received[0].Message.GetImageMessage() == nil || received[0].Info.ID != "media-1" {
		t.Fatalf("unexpected media event: %#v", received)
	}
	if received[1].Message.GetProtocolMessage().GetType() != waE2E.ProtocolMessage_REVOKE {
		t.Fatalf("unexpected revoke event: %#v", received[1].Message)
	}
	if received[2].Info.Edit != types.EditAttributeMessageEdit || !received[2].IsEdit {
		t.Fatalf("unexpected edit event: %#v", received[2])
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
