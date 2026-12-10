// SPDX-License-Identifier: AGPL-3.0-only

package sqlite

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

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
	if version != 8 {
		t.Fatalf("schema version = %d, want 8", version)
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

func TestAuthorizedNumbersPersistAndDeduplicate(t *testing.T) {
	settings, err := Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	ctx := context.Background()
	if err := settings.AddAuthorizedNumber(ctx, "owner", "2348012345678"); err != nil {
		t.Fatal(err)
	}
	if err := settings.AddAuthorizedNumber(ctx, "owner", "2348012345678"); err != nil {
		t.Fatal(err)
	}
	numbers, err := settings.ListAuthorizedNumbers(ctx, "owner")
	if err != nil || len(numbers) != 1 || numbers[0] != "2348012345678" {
		t.Fatalf("authorized numbers = %#v, %v", numbers, err)
	}
	if err := settings.RemoveAuthorizedNumber(ctx, "owner", "2348012345678"); err != nil {
		t.Fatal(err)
	}
	numbers, err = settings.ListAuthorizedNumbers(ctx, "owner")
	if err != nil || len(numbers) != 0 {
		t.Fatalf("numbers after removal = %#v, %v", numbers, err)
	}
}

func TestRemindersAreClaimedOnceAndPruned(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	dueAt := time.Now().Add(time.Minute)
	if err := settings.CreateReminder(ctx, "owner", "123@s.whatsapp.net", "call home", dueAt); err != nil {
		t.Fatal(err)
	}
	claimed, err := settings.ClaimDueReminders(ctx, "owner", dueAt.Add(time.Minute))
	if err != nil || len(claimed) != 1 || claimed[0].Text != "call home" {
		t.Fatalf("claimed reminders = %#v, %v", claimed, err)
	}
	claimed, err = settings.ClaimDueReminders(ctx, "owner", dueAt.Add(2*time.Minute))
	if err != nil || len(claimed) != 0 {
		t.Fatalf("claimed reminder more than once: %#v, %v", claimed, err)
	}
	if err := settings.CreateReminder(ctx, "owner", "123@s.whatsapp.net", "old reminder", dueAt); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.ClaimDueReminders(ctx, "owner", dueAt.Add(8*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := settings.ClaimDueReminders(ctx, "owner", dueAt.Add(16*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := settings.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM reminders WHERE message = 'call home'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("old sent reminder count = %d, want 0", count)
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

func TestDeleteMessagesReturnsFilesAndRemovesAccountRows(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	message := store.CachedMessage{
		AccountID: "owner", ChatJID: "123@s.whatsapp.net", MessageID: "wipe-me",
		SenderJID: "123@s.whatsapp.net", Timestamp: 100, Kind: "image",
		MediaPath: "/media/private-file", ExpiresAt: 200,
	}
	if _, err := settings.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	deleted, err := settings.DeleteMessages(ctx, "owner")
	if err != nil || len(deleted) != 1 || deleted[0].MediaPath != message.MediaPath {
		t.Fatalf("deleted messages = %#v, %v", deleted, err)
	}
	if _, found, err := settings.GetMessage(ctx, "owner", message.ChatJID, message.MessageID); err != nil || found {
		t.Fatalf("message remained after wipe: found=%t err=%v", found, err)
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

func TestMessageEditHistoryIsBoundedAndDeletedWithMessage(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	now := time.Now().Unix()
	message := store.CachedMessage{
		AccountID: "owner",
		ChatJID:   "123@s.whatsapp.net",
		MessageID: "edit-1",
		SenderJID: "123@s.whatsapp.net",
		Timestamp: now - 1,
		Kind:      "text",
		Body:      "original",
		ExpiresAt: now + 3600,
	}
	if _, err := settings.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	for version := range 12 {
		if err := settings.SaveMessageEdit(ctx, message.AccountID, message.ChatJID, message.MessageID, fmt.Sprintf("edit-%d", version), now+int64(version)); err != nil {
			t.Fatal(err)
		}
	}
	loaded, found, err := settings.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !found || loaded.Body != "edit-11" {
		t.Fatalf("edited message = %#v, found=%t, err=%v", loaded, found, err)
	}
	var versions int
	if err := settings.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, message.AccountID, message.ChatJID, message.MessageID).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 10 {
		t.Fatalf("edit history contains %d versions, want 10", versions)
	}
	if err := settings.DeleteMessage(ctx, message.AccountID, message.ChatJID, message.MessageID); err != nil {
		t.Fatal(err)
	}
	if err := settings.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM message_edits WHERE account_id = ? AND chat_jid = ? AND msg_id = ?`, message.AccountID, message.ChatJID, message.MessageID).Scan(&versions); err != nil {
		t.Fatal(err)
	}
	if versions != 0 {
		t.Fatalf("edit history remains after message delete: %d versions", versions)
	}
}

func TestViewOnceForwardingIsRecordedOnce(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	now := time.Now().Unix()
	message := store.CachedMessage{
		AccountID: "owner",
		ChatJID:   "123@s.whatsapp.net",
		MessageID: "view-once",
		SenderJID: "123@s.whatsapp.net",
		Timestamp: now,
		Kind:      "image",
		ViewOnce:  true,
		ExpiresAt: now + 3600,
	}
	if _, err := settings.SaveMessage(ctx, message); err != nil {
		t.Fatal(err)
	}
	marked, err := settings.MarkViewOnceForwarded(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !marked {
		t.Fatalf("first forwarding mark = %t, %v", marked, err)
	}
	marked, err = settings.MarkViewOnceForwarded(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || marked {
		t.Fatalf("duplicate forwarding mark = %t, %v", marked, err)
	}
	loaded, found, err := settings.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !found || !loaded.Forwarded {
		t.Fatalf("forwarded cache row = %#v, found=%t, err=%v", loaded, found, err)
	}
}

func TestAwayCooldownIsPerChatAndAllowsAfterExpiry(t *testing.T) {
	ctx := context.Background()
	settings, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer settings.Close()
	now := time.Now().Unix()
	allowed, err := settings.CanSendAway(ctx, "owner", "123@s.whatsapp.net", now, 3600)
	if err != nil || !allowed {
		t.Fatalf("initial away reply = %t, %v", allowed, err)
	}
	allowed, err = settings.CanSendAway(ctx, "owner", "123@s.whatsapp.net", now+3599, 3600)
	if err != nil || allowed {
		t.Fatalf("cooldown away reply = %t, %v", allowed, err)
	}
	allowed, err = settings.CanSendAway(ctx, "owner", "456@s.whatsapp.net", now+1, 3600)
	if err != nil || !allowed {
		t.Fatalf("separate chat away reply = %t, %v", allowed, err)
	}
	allowed, err = settings.CanSendAway(ctx, "owner", "123@s.whatsapp.net", now+3600, 3600)
	if err != nil || !allowed {
		t.Fatalf("expired cooldown away reply = %t, %v", allowed, err)
	}
	if _, err := settings.CanSendAway(ctx, "owner", "123@s.whatsapp.net", now, 0); err == nil {
		t.Fatal("expected invalid away cooldown to fail")
	}
}

var _ store.Store = (*Store)(nil)
