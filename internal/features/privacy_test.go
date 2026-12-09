// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestPrivacyHandlerForwardsDeletedMessageAndMedia(t *testing.T) {
	ctx := context.Background()
	repository := newPrivacyStore(t)
	if err := repository.SetSetting(ctx, "owner", "antidelete", "private"); err != nil {
		t.Fatal(err)
	}
	message := cachedPrivacyMessage("target", "secret text")
	message.Kind = "image"
	message.MediaPath = "/managed/media/opaque-id"
	message.MediaMIME = "image/jpeg"
	if _, err := repository.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	messenger := &fakePrivacyMessenger{}
	handler, err := NewPrivacyHandler(ctx, "owner", repository, repository, messenger, quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()

	handler.HandleEvent(revokeEvent("target", false))
	waitPrivacy(t, func() bool {
		texts, media := messenger.snapshot()
		return len(texts) == 1 && len(media) == 1
	})
	texts, media := messenger.snapshot()
	if texts[0] == "" {
		t.Fatalf("delete notification texts = %#v", texts)
	}
	if media[0].MediaPath != message.MediaPath || media[0].Kind != "image" {
		t.Fatalf("forwarded media = %#v", media[0])
	}

	handler.HandleEvent(revokeEvent("target", true))
	time.Sleep(20 * time.Millisecond)
	textsAfterOwnDelete, mediaAfterOwnDelete := messenger.snapshot()
	if len(textsAfterOwnDelete) != 1 || len(mediaAfterOwnDelete) != 1 {
		t.Fatalf("own message revoke was forwarded: texts=%d media=%d", len(textsAfterOwnDelete), len(mediaAfterOwnDelete))
	}
}

func TestPrivacyHandlerComparesEditsAndUpdatesCache(t *testing.T) {
	ctx := context.Background()
	repository := newPrivacyStore(t)
	if err := repository.SetSetting(ctx, "owner", "antiedit", "private"); err != nil {
		t.Fatal(err)
	}
	message := cachedPrivacyMessage("edit-target", "before")
	if _, err := repository.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	messenger := &fakePrivacyMessenger{}
	handler, err := NewPrivacyHandler(ctx, "owner", repository, repository, messenger, quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()

	event := &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: mustPrivacyJID(t, message.ChatJID), Sender: mustPrivacyJID(t, message.SenderJID)},
			ID:            types.MessageID(message.MessageID),
			Edit:          types.EditAttributeMessageEdit,
		},
		Message: &waE2E.Message{Conversation: proto.String("after")},
		IsEdit:  true,
	}
	handler.HandleEvent(event)
	waitPrivacy(t, func() bool {
		texts, _ := messenger.snapshot()
		return len(texts) == 1
	})
	updated, found, err := repository.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !found || updated.Body != "after" {
		t.Fatalf("updated cache row = %#v, found=%t, err=%v", updated, found, err)
	}
	texts, _ := messenger.snapshot()
	if !strings.Contains(texts[0], "Old: before") || !strings.Contains(texts[0], "New: after") {
		t.Fatalf("edit notification = %q", texts[0])
	}
}

func newPrivacyStore(t *testing.T) *sqlite.Store {
	t.Helper()
	repository, err := sqlite.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repository.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := repository.EnsureDefaults(context.Background(), "owner"); err != nil {
		t.Fatal(err)
	}
	return repository
}

func cachedPrivacyMessage(id, body string) store.CachedMessage {
	now := time.Now().Unix()
	chat := types.NewJID("1234567890", types.DefaultUserServer)
	return store.CachedMessage{
		AccountID: "owner",
		ChatJID:   chat.String(),
		MessageID: id,
		SenderJID: chat.String(),
		Timestamp: now,
		Kind:      "text",
		Body:      body,
		ExpiresAt: now + 3600,
	}
}

func revokeEvent(id string, fromMe bool) *events.Message {
	chat := types.NewJID("1234567890", types.DefaultUserServer)
	remote, participant := chat.String(), chat.String()
	return &events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{Chat: chat}},
		Message: &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
			Key:  &waCommon.MessageKey{RemoteJID: &remote, Participant: &participant, ID: &id, FromMe: &fromMe},
			Type: waE2E.ProtocolMessage_REVOKE.Enum(),
		}},
	}
}

func mustPrivacyJID(t *testing.T, value string) types.JID {
	t.Helper()
	jid, err := types.ParseJID(value)
	if err != nil {
		t.Fatal(err)
	}
	return jid
}

func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func waitPrivacy(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("privacy handler condition timed out")
}

type fakePrivacyMessenger struct {
	mu    sync.Mutex
	texts []string
	media []store.CachedMessage
}

func (m *fakePrivacyMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.mu.Lock()
	m.texts = append(m.texts, text)
	m.mu.Unlock()
	return nil
}

func (m *fakePrivacyMessenger) SendCachedMedia(_ context.Context, _ types.JID, message store.CachedMessage) error {
	m.mu.Lock()
	m.media = append(m.media, message)
	m.mu.Unlock()
	return nil
}

func (m *fakePrivacyMessenger) OwnJID() types.JID {
	return types.NewJID("19999999999", types.DefaultUserServer)
}

func (m *fakePrivacyMessenger) snapshot() ([]string, []store.CachedMessage) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.texts...), append([]store.CachedMessage(nil), m.media...)
}

var _ store.MessageStore = (*sqlite.Store)(nil)
