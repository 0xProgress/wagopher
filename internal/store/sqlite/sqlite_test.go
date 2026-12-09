// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/0xProgress/wagopher/internal/store"
)

func TestSettingsPersistWithDefaultsAndMigrations(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "settings.db")
	settings, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	defaults, err := settings.AllSettings(ctx, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if defaults["antidelete"] != "off" || defaults["cache_media"] != "off" || defaults["owner_only"] != "on" {
		t.Fatalf("unexpected first-run settings: %#v", defaults)
	}
	if err := settings.SetSetting(ctx, "owner", "antidelete", "private"); err != nil {
		t.Fatal(err)
	}
	value, ok, err := settings.GetSetting(ctx, "owner", "antidelete")
	if err != nil || !ok || value != "private" {
		t.Fatalf("GetSetting = %q, %t, %v", value, ok, err)
	}
	var version int
	if err := settings.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != 3 {
		t.Fatalf("schema version = %d, want 3", version)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}

	settings, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.EnsureDefaults(ctx, "owner"); err != nil {
		t.Fatal(err)
	}
	value, ok, err = settings.GetSetting(ctx, "owner", "antidelete")
	if err != nil || !ok || value != "private" {
		t.Fatalf("persisted setting = %q, %t, %v", value, ok, err)
	}
}

func TestMessageCacheStoresExpiresAndClearsMedia(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	message := store.CachedMessage{
		AccountID: "owner",
		ChatJID:   "123@s.whatsapp.net",
		MessageID: "msg-1",
		SenderJID: "123@s.whatsapp.net",
		Timestamp: 100,
		Kind:      "image",
		Body:      "caption",
		MediaPath: "/media/file",
		MediaMIME: "image/jpeg",
		ViewOnce:  true,
		ExpiresAt: 200,
	}
	if _, err := settings.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	got, ok, err := settings.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !ok || got.Body != message.Body || !got.ViewOnce || got.MediaPath != message.MediaPath {
		t.Fatalf("GetMessage = %#v, %t, %v", got, ok, err)
	}
	if err := settings.ClearMediaPath(ctx, message.AccountID, message.ChatJID, message.MessageID); err != nil {
		t.Fatal(err)
	}
	got, ok, err = settings.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !ok || got.MediaPath != "" || got.Body != message.Body {
		t.Fatalf("cleared message = %#v, %t, %v", got, ok, err)
	}
	expired, err := settings.DeleteExpiredMessages(ctx, 200)
	if err != nil || len(expired) != 1 || expired[0].MessageID != message.MessageID {
		t.Fatalf("expired messages = %#v, %v", expired, err)
	}
}

func TestSetSettingRejectsInvalidValue(t *testing.T) {
	settings, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	if err := settings.SetSetting(context.Background(), "owner", "antidelete", "bad"); err == nil {
		t.Fatal("expected invalid scope to be rejected")
	}
	if err := settings.SetSetting(context.Background(), "owner", "not_a_setting", "x"); err == nil {
		t.Fatal("expected unknown setting to be rejected")
	}
}

var _ store.Store = (*Store)(nil)
