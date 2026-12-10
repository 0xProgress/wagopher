// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"reflect"
	"testing"

	"github.com/0xProgress/wagopher/internal/cmds"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

type routerMessenger struct {
	sent []string
}

func (m *routerMessenger) SendText(_ context.Context, _ types.JID, text string) error {
	m.sent = append(m.sent, text)
	return nil
}

func (*routerMessenger) OwnJID() types.JID {
	return types.NewJID("owner", types.DefaultUserServer)
}

func TestRouterRunsCacheBeforePrivacyAndCommands(t *testing.T) {
	order := make([]string, 0, 3)
	messenger := &routerMessenger{}
	dispatcher := cmds.NewDispatcher(nil, messenger, "/", true, nil)
	router := NewRouter(context.Background(), dispatcher, nil)
	router.SetCacheHandler(func(*events.Message) {
		order = append(order, "cache")
	})
	router.AddPrivacyHandler(func(*events.Message) {
		order = append(order, "privacy")
	})
	router.AddPrivacyHandler(func(*events.Message) {
		order = append(order, "commands")
	})

	router.Handle(&events.Message{
		Info: types.MessageInfo{MessageSource: types.MessageSource{
			Chat:     types.NewJID("owner", types.DefaultUserServer),
			IsFromMe: true,
		}},
		Message: &waE2E.Message{Conversation: proto.String("/ping")},
	})

	if !reflect.DeepEqual(order, []string{"cache", "privacy", "commands"}) {
		t.Fatalf("handler order = %#v", order)
	}
	if !reflect.DeepEqual(messenger.sent, []string{"pong"}) {
		t.Fatalf("bot replies = %#v", messenger.sent)
	}
}

func TestRouterSilentlyIgnoresUnknownEvent(t *testing.T) {
	router := NewRouter(context.Background(), nil, nil)
	router.Handle(struct{}{})
}
