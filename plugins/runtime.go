package plugins

import (
	"context"
	"sync"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types/events"

	"github.com/0xProgress/wagopher/internal/plugin"
	"github.com/0xProgress/wagopher/internal/store"
)

var (
	runtimeMu    sync.RWMutex
	runtimeStore *store.Store
)

// BindStore connects the SQLite store to plugins so commands and passive hooks
// read and persist the exact same settings, message cache, and credentials as the Web UI.
func BindStore(st *store.Store) {
	runtimeMu.Lock()
	defer runtimeMu.Unlock()
	runtimeStore = st
}

func getStore() *store.Store {
	runtimeMu.RLock()
	defer runtimeMu.RUnlock()
	return runtimeStore
}

// OnEvent routes every raw whatsmeow event to active passive plugins (ghost, status, away,
// antiviewonce, antidelete, antiedit) in addition to the message cache.
func OnEvent(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any) {
	if client == nil || evt == nil {
		return
	}

	handleAutoReadEvent(ctx, accountJID, client, evt)
	handleAutoStatusEvent(ctx, accountJID, client, evt)
	handleAwayEvent(ctx, accountJID, client, evt)
	handleAntiViewOnceEvent(ctx, accountJID, client, evt)
	handleProtectionEvent(ctx, accountJID, client, evt)
}

func isPluginActive(ctx context.Context, accountJID, pluginName string) (bool, plugin.ChatScope, map[string]any) {
	plg, ok := plugin.DefaultRegistry().Get(pluginName)
	if !ok {
		return false, plugin.ChatScope{}, nil
	}
	st := getStore()
	if st == nil {
		return plg.DefaultEnabled(), plg.DefaultScope(), plugin.DefaultMap(plg)
	}
	enabled, scope, cfg, err := st.GetPluginConfig(ctx, accountJID, plg)
	if err != nil {
		return plg.DefaultEnabled(), plg.DefaultScope(), plugin.DefaultMap(plg)
	}
	return enabled, scope, cfg
}

func extractMessageText(msg *events.Message) string {
	if msg == nil || msg.Message == nil {
		return ""
	}
	m := msg.Message
	switch {
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return m.GetImageMessage().GetCaption()
	case m.GetVideoMessage() != nil:
		return m.GetVideoMessage().GetCaption()
	default:
		return ""
	}
}
