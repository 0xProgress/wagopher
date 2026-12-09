// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

type fakeMessenger struct {
	sent []string
}

func (m *fakeMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.sent = append(m.sent, text)
	return nil
}

func (*fakeMessenger) OwnJID() types.JID {
	return types.NewJID("owner", types.DefaultUserServer)
}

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
