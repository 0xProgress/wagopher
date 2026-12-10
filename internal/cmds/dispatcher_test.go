// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type fakeMessenger struct {
	sent []string
}

type fakeSettings struct {
	values map[string]string
}

func newFakeSettings() *fakeSettings {
	return &fakeSettings{values: store.DefaultSettings()}
}

func (s *fakeSettings) GetSetting(_ context.Context, _, key string) (string, bool, error) {
	value, ok := s.values[key]
	return value, ok, nil
}

func (s *fakeSettings) SetSetting(_ context.Context, _, key, value string) error {
	if err := store.ValidateSetting(key, value); err != nil {
		return err
	}
	s.values[key] = value
	return nil
}

func (s *fakeSettings) AllSettings(context.Context, string) (map[string]string, error) {
	values := make(map[string]string, len(s.values))
	for key, value := range s.values {
		values[key] = value
	}
	return values, nil
}

func (*fakeSettings) EnsureDefaults(context.Context, string) error { return nil }
func (*fakeSettings) Close() error                                 { return nil }

func (m *fakeMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.sent = append(m.sent, text)
	return nil
}

func (*fakeMessenger) OwnJID() types.JID {
	return types.NewJID("owner", types.DefaultUserServer)
}

func (*fakeMessenger) SetReadReceipts(context.Context, bool) error { return nil }

func TestDispatcherOwnerScopeAndPrefix(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Register(&Command{
		Name:     "echo",
		Category: "General",
		Summary:  "Echo arguments",
		Usage:    "!echo <text>",
		Examples: []string{"!echo hello"},
		Run: func(_ context.Context, commandCtx *Ctx, args []string) error {
			return commandCtx.Reply(strings.Join(args, " "))
		},
	}); err != nil {
		t.Fatal(err)
	}
	messenger := &fakeMessenger{}
	dispatcher := NewDispatcher(registry, messenger, "!", true, nil)

	for _, incoming := range []IncomingMessage{
		{FromMe: false, Text: "!echo ignored"},
		{FromMe: true, Text: "/echo ignored"},
		{FromMe: true, Text: "!unknown ignored"},
	} {
		if err := dispatcher.Dispatch(context.Background(), incoming); err != nil {
			t.Fatal(err)
		}
	}
	if len(messenger.sent) != 0 {
		t.Fatalf("ignored commands sent replies: %#v", messenger.sent)
	}

	if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: "!ECHO hello world"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(messenger.sent, []string{"hello world"}) {
		t.Fatalf("unexpected replies: %#v", messenger.sent)
	}
}

func TestRegistryRejectsDuplicateNames(t *testing.T) {
	registry := NewRegistry()
	command := &Command{
		Name:     "alpha",
		Aliases:  []string{"a"},
		Category: "General",
		Summary:  "Test",
		Usage:    "/alpha",
		Examples: []string{"/alpha"},
		Run:      func(context.Context, *Ctx, []string) error { return nil },
	}
	if err := registry.Register(command); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(&Command{
		Name:     "beta",
		Aliases:  []string{"a"},
		Category: "General",
		Summary:  "Test",
		Usage:    "/beta",
		Examples: []string{"/beta"},
		Run:      func(context.Context, *Ctx, []string) error { return nil },
	}); err == nil {
		t.Fatal("expected alias collision to be rejected")
	}
}

func TestDispatcherRecoversFromCommandPanic(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Register(&Command{
		Name:     "panic",
		Category: "General",
		Summary:  "Test recovery",
		Usage:    "/panic",
		Examples: []string{"/panic"},
		Run: func(context.Context, *Ctx, []string) error {
			panic("private details")
		},
	}); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	dispatcher := NewDispatcher(registry, &fakeMessenger{}, "/", true, logger)
	err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: "/panic"})
	if err == nil || err.Error() != "command failed" {
		t.Fatal("expected panic recovery error")
	}
}

func TestBuiltInHelpAndMenu(t *testing.T) {
	messenger := &fakeMessenger{}
	dispatcher := NewDispatcher(DefaultRegistry(), messenger, "!", true, nil)
	for _, text := range []string{"!ping", "!help ping", "!menu"} {
		if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: text}); err != nil {
			t.Fatal(err)
		}

	}
	if len(messenger.sent) != 3 {
		t.Fatalf("got %d replies, want 3", len(messenger.sent))
	}
	if messenger.sent[0] != "pong" {
		t.Fatalf("ping reply = %q", messenger.sent[0])
	}
	if !strings.Contains(messenger.sent[1], "Usage: !ping") {
		t.Fatalf("help did not use configured prefix: %q", messenger.sent[1])
	}
	if !strings.Contains(messenger.sent[2], "!menu —") {
		t.Fatalf("menu did not use configured prefix: %q", messenger.sent[2])
	}
}

func TestDispatcherDisablesCommandWhenRequiredToolIsMissing(t *testing.T) {
	registry := NewRegistry()
	if err := registry.Register(&Command{
		Name: "convert", Category: "Utilities", Summary: "Convert media",
		Usage: "/convert", Examples: []string{"/convert"}, Requires: []string{"ffmpeg"},
		Run: func(context.Context, *Ctx, []string) error { return nil },
	}); err != nil {
		t.Fatal(err)
	}
	messenger := &fakeMessenger{}
	dispatcher := NewDispatcher(registry, messenger, "/", true, nil)
	dispatcher.SetAvailableTools(map[string]bool{"ffmpeg": false})
	if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: "/convert"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(messenger.sent, []string{"ffmpeg is unavailable; install it in ./bin or on PATH."}) {
		t.Fatalf("missing-tool response = %#v", messenger.sent)
	}
}

func TestSettingsCommandUsesSharedStore(t *testing.T) {
	messenger := &fakeMessenger{}
	settings := newFakeSettings()
	dispatcher := NewDispatcher(DefaultRegistry(), messenger, "/", true, nil)
	dispatcher.SetSettingsStore(settings, "owner")
	for _, text := range []string{
		"/settings antidelete private",
		"/settings cache_media all",
		"/settings antidelete",
		"/settings prefix !",
		"!ping",
	} {
		if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if settings.values["antidelete"] != "private" {
		t.Fatalf("antidelete setting = %q", settings.values["antidelete"])
	}
	if !strings.Contains(messenger.sent[1], "48 hours") || messenger.sent[2] != "antidelete: private" || messenger.sent[4] != "pong" {
		t.Fatalf("unexpected settings replies: %#v", messenger.sent)
	}
}

func TestAwayCommandPersistsSettings(t *testing.T) {
	messenger := &fakeMessenger{}
	settings := newFakeSettings()
	dispatcher := NewDispatcher(DefaultRegistry(), messenger, "/", true, nil)
	dispatcher.SetSettingsStore(settings, "owner")
	for _, text := range []string{
		"/away on",
		"/away set I'll get back to you",
		"/away schedule 22:00-07:00",
		"/away schedule off",
		"/away off",
	} {
		if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if settings.values["away"] != "off" ||
		settings.values["away_text"] != "I'll get back to you" ||
		settings.values["away_schedule"] != "" {
		t.Fatalf("unexpected away settings: %#v", settings.values)
	}
	if len(messenger.sent) != 5 || messenger.sent[0] != "Away replies turned on." || messenger.sent[3] != "Away schedule disabled." {
		t.Fatalf("unexpected away command replies: %#v", messenger.sent)
	}
}

func TestMediaCommandsQueueTheIncomingEvent(t *testing.T) {
	messenger := &fakeMessenger{}
	dispatcher := NewDispatcher(DefaultRegistry(), messenger, "/", true, nil)
	queue := &fakeMediaQueue{}
	dispatcher.SetMediaQueue(queue)
	event := &events.Message{}
	for _, command := range []string{"/sticker", "/toimg"} {
		if err := dispatcher.Dispatch(context.Background(), IncomingMessage{FromMe: true, Text: command, Event: event}); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(queue.operations, []string{"sticker", "toimg"}) ||
		len(queue.events) != 2 || queue.events[0] != event || queue.events[1] != event {
		t.Fatalf("queued media operations = %#v", queue.operations)
	}
	if !reflect.DeepEqual(messenger.sent, []string{"Sticker conversion queued.", "Image conversion queued."}) {
		t.Fatalf("media command replies = %#v", messenger.sent)
	}
}

type fakeMediaQueue struct {
	operations []string
	events     []*events.Message
}

func (q *fakeMediaQueue) QueueSticker(_ context.Context, _ types.JID, event *events.Message) error {
	q.operations = append(q.operations, "sticker")
	q.events = append(q.events, event)
	return nil
}

func (q *fakeMediaQueue) QueueToImage(_ context.Context, _ types.JID, event *events.Message) error {
	q.operations = append(q.operations, "toimg")
	q.events = append(q.events, event)
	return nil
}

func (q *fakeMediaQueue) QueueSaveStatus(_ context.Context, event *events.Message, _ types.JID) error {
	q.operations = append(q.operations, "save")
	q.events = append(q.events, event)
	return nil
}
