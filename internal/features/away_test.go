// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func TestWithinAwaySchedule(t *testing.T) {
	tests := []struct {
		name     string
		now      time.Time
		schedule string
		timezone string
		want     bool
		wantErr  bool
	}{
		{"disabled schedule", time.Date(2026, 1, 1, 23, 0, 0, 0, time.UTC), "", "UTC", true, false},
		{"inside daytime window", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), "09:00-17:00", "UTC", true, false},
		{"daytime boundary is exclusive", time.Date(2026, 1, 1, 17, 0, 0, 0, time.UTC), "09:00-17:00", "UTC", false, false},
		{"overnight window after midnight", time.Date(2026, 1, 1, 2, 0, 0, 0, time.UTC), "22:00-07:00", "UTC", true, false},
		{"timezone shifts local hour", time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), "13:00-14:00", "Africa/Lagos", true, false},
		{"invalid schedule", time.Now(), "not-a-window", "UTC", false, true},
		{"invalid timezone", time.Now(), "09:00-17:00", "Not/AZone", false, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := WithinAwaySchedule(test.now, test.schedule, test.timezone)
			if (err != nil) != test.wantErr || got != test.want {
				t.Fatalf("WithinAwaySchedule() = %t, %v; want %t, error=%t", got, err, test.want, test.wantErr)
			}
		})
	}
}

func TestAwayHandlerDefaultsScopeCooldownAndGroups(t *testing.T) {
	ctx := context.Background()
	repository := newPrivacyStore(t)
	messenger := &fakePrivacyMessenger{}
	handler, err := NewAwayHandler(ctx, "owner", repository, repository, messenger, quietLogger(), AwayOptions{
		Delay: func() time.Duration { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer handler.Close()

	privateEvent := awayTestEvent(types.NewJID("1234567890", types.DefaultUserServer), false, false)
	handler.HandleEvent(privateEvent)
	time.Sleep(30 * time.Millisecond)
	texts, _ := messenger.snapshot()
	if len(texts) != 0 {
		t.Fatalf("away replies should be off by default: %#v", texts)
	}

	if err := repository.SetSetting(ctx, "owner", "away", "on"); err != nil {
		t.Fatal(err)
	}
	handler.HandleEvent(privateEvent)
	waitPrivacy(t, func() bool {
		texts, _ := messenger.snapshot()
		return len(texts) == 1
	})
	handler.HandleEvent(privateEvent)
	time.Sleep(30 * time.Millisecond)
	texts, _ = messenger.snapshot()
	if len(texts) != 1 {
		t.Fatalf("per-chat cooldown allowed duplicate reply: %#v", texts)
	}

	groupEvent := awayTestEvent(types.NewJID("123-456", types.GroupServer), true, false)
	handler.HandleEvent(groupEvent)
	time.Sleep(30 * time.Millisecond)
	texts, _ = messenger.snapshot()
	if len(texts) != 1 {
		t.Fatalf("group reply sent with group scope disabled: %#v", texts)
	}
	if err := repository.SetSetting(ctx, "owner", "away_groups", "on"); err != nil {
		t.Fatal(err)
	}
	handler.HandleEvent(groupEvent)
	waitPrivacy(t, func() bool {
		texts, _ := messenger.snapshot()
		return len(texts) == 2
	})

	handler.HandleEvent(awayTestEvent(types.NewJID("19999999999", types.DefaultUserServer), false, true))
	handler.HandleEvent(awayTestEvent(types.StatusBroadcastJID, false, false))
	time.Sleep(30 * time.Millisecond)
	texts, _ = messenger.snapshot()
	if len(texts) != 2 {
		t.Fatalf("self or broadcast message triggered away reply: %#v", texts)
	}
}

func TestAwayHandlerCloseCancelsPendingDelay(t *testing.T) {
	repository := newPrivacyStore(t)
	if err := repository.SetSetting(context.Background(), "owner", "away", "on"); err != nil {
		t.Fatal(err)
	}
	messenger := &fakePrivacyMessenger{}
	handler, err := NewAwayHandler(context.Background(), "owner", repository, repository, messenger, quietLogger(), AwayOptions{
		Delay: func() time.Duration { return time.Hour },
	})
	if err != nil {
		t.Fatal(err)
	}
	handler.HandleEvent(awayTestEvent(types.NewJID("1234567890", types.DefaultUserServer), false, false))
	handler.Close()
	texts, _ := messenger.snapshot()
	if len(texts) != 0 {
		t.Fatalf("pending away reply sent after close: %#v", texts)
	}
}

func awayTestEvent(chat types.JID, isGroup, fromMe bool) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat, IsGroup: isGroup, IsFromMe: fromMe},
		},
		Message: &waE2E.Message{Conversation: proto.String("hello")},
	}
}
