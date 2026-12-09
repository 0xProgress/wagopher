// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestResolveTimeLocation(t *testing.T) {
	tests := []struct {
		name        string
		query       string
		defaultZone string
		want        string
		wantErr     bool
	}{
		{"city alias", "Lagos", "UTC", "Africa/Lagos", false},
		{"IANA zone", "Europe/Paris", "UTC", "Europe/Paris", false},
		{"default zone", "", "Asia/Tokyo", "Asia/Tokyo", false},
		{"unknown zone", "Moon Base", "UTC", "", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			location, err := resolveTimeLocation(test.query, test.defaultZone)
			if (err != nil) != test.wantErr {
				t.Fatalf("resolveTimeLocation() error = %v; wantErr %t", err, test.wantErr)
			}
			if err == nil && location.String() != test.want {
				t.Fatalf("location = %q, want %q", location, test.want)
			}
		})
	}
}

func TestQRCommandSendsPNGAndRejectsEmptyText(t *testing.T) {
	messenger := &fakeImageMessenger{}
	commandCtx := &Ctx{Context: context.Background(), Messenger: messenger, Chat: types.NewJID("123", types.DefaultUserServer)}
	if err := runQR(context.Background(), commandCtx, []string{"https://example.com"}); err != nil {
		t.Fatal(err)
	}
	if len(messenger.images) != 1 || messenger.mimeTypes[0] != "image/png" || !strings.HasPrefix(string(messenger.images[0]), "\x89PNG\r\n\x1a\n") {
		t.Fatalf("QR image not sent as PNG: count=%d mime=%#v", len(messenger.images), messenger.mimeTypes)
	}
	if err := runQR(context.Background(), commandCtx, nil); err != nil {
		t.Fatal(err)
	}
	if len(messenger.sent) != 1 || len(messenger.images) != 1 {
		t.Fatalf("empty QR input unexpectedly sent an image: text=%#v images=%d", messenger.sent, len(messenger.images))
	}
}

func TestCurrencyServiceCachesRatesAndRejectsInvalidInput(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests++
		if request.URL.Query().Get("from") != "USD" {
			t.Errorf("currency base = %q, want USD", request.URL.Query().Get("from"))
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(writer, `{"base":"USD","date":"2026-01-01","rates":{"NGN":1500}}`)
	}))
	defer server.Close()

	service := newCurrencyService(server.Client(), server.URL)
	for range 2 {
		converted, err := service.convert(context.Background(), 100, "USD", "NGN")
		if err != nil || converted != 150000 {
			t.Fatalf("converted amount = %f, %v; want 150000", converted, err)
		}
	}
	if requests != 1 {
		t.Fatalf("rate endpoint called %d times, want one cached request", requests)
	}
	if _, err := service.convert(context.Background(), 1, "USD", "INVALID"); err == nil {
		t.Fatal("expected invalid currency code to fail")
	}
	if _, err := service.convert(context.Background(), -1, "USD", "NGN"); err == nil {
		t.Fatal("expected negative amount to fail")
	}
}

type fakeImageMessenger struct {
	sent      []string
	images    [][]byte
	mimeTypes []string
}

func (m *fakeImageMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.sent = append(m.sent, text)
	return nil
}

func (*fakeImageMessenger) OwnJID() types.JID {
	return types.NewJID("19999999999", types.DefaultUserServer)
}

func (m *fakeImageMessenger) SendImage(_ context.Context, _ types.JID, data []byte, mimetype, _ string) error {
	m.images = append(m.images, append([]byte(nil), data...))
	m.mimeTypes = append(m.mimeTypes, mimetype)
	return nil
}
