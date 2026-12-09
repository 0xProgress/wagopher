//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package devfake

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
