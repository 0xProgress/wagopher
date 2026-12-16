package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/0xProgress/wagopher/internal/plugin"
	wagopherStore "github.com/0xProgress/wagopher/internal/store"
)

const (
	defaultCommandTimeout = 150 * time.Second
	staleMessageMaxAge    = 2 * time.Minute
	perSenderRateLimit    = 8
	perSenderRateWindow   = time.Minute
	maxConcurrentCmds     = 16
)

// AccountInfo summarizes a linked WhatsApp account for the Web UI or commands.
type AccountInfo struct {
	AccountJID string `json:"account_jid"`
	BotName    string `json:"bot_name"`
	Prefix     string `json:"prefix"`
	Connected  bool   `json:"connected"`
}

// QREvent is streamed during QR pairing.
type QREvent struct {
	Event      string `json:"event"` // "code", "success", "timeout", "error"
	Code       string `json:"code,omitempty"`
	AccountJID string `json:"account_jid,omitempty"`
	Error      string `json:"error,omitempty"`
}

// Registry provides lookup for registered command plugins.
type Registry interface {
	Get(name string) (plugin.Plugin, bool)
	List() []plugin.Plugin
}

// Store defines the persistence operations needed by the bot manager.
type Store interface {
	Container() *sqlstore.Container
	EnsureAccount(ctx context.Context, accountJID string) (wagopherStore.AccountSettings, error)
	GetAccount(ctx context.Context, accountJID string) (wagopherStore.AccountSettings, error)
	GetPluginConfig(ctx context.Context, accountJID string, p plugin.Plugin) (enabled bool, scope plugin.ChatScope, merged map[string]any, err error)
}

// EventHook lets features subscribe to WhatsApp events per account.
type EventHook func(ctx context.Context, accountJID string, client *whatsmeow.Client, evt any)

type senderWindow struct {
	count   int
	resetAt time.Time
}

type Manager struct {
	store    Store
	registry Registry
	logger   *slog.Logger
	waLogger waLog.Logger

	seenMu   sync.Mutex
	seenMsgs map[string]time.Time

	mu      sync.RWMutex
	clients map[string]*whatsmeow.Client

	hookMu sync.RWMutex
	hooks  []EventHook

	onPairedMu sync.RWMutex
	onPaired   func(ctx context.Context, accountJID string, client *whatsmeow.Client)

	offlineSyncMu sync.RWMutex
	offlineSynced map[string]bool

	rateMu      sync.Mutex
	senderRates map[string]senderWindow

	cmdSem  chan struct{}
	wg      sync.WaitGroup
	baseCtx context.Context
}

func (m *Manager) markMessageSeen(accountJID, msgID string, now time.Time) bool {
	if strings.TrimSpace(msgID) == "" {
		return true
	}
	key := accountJID + "|" + msgID

	m.seenMu.Lock()
	defer m.seenMu.Unlock()

	if len(m.seenMsgs) > 8192 {
		for k, exp := range m.seenMsgs {
			if now.After(exp) {
				delete(m.seenMsgs, k)
			}
		}
	}

	if exp, ok := m.seenMsgs[key]; ok && now.Before(exp) {
		return false
	}
	m.seenMsgs[key] = now.Add(5 * time.Minute)
	return true
}

func NewManager(ctx context.Context, st Store, reg Registry, logger *slog.Logger) (*Manager, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}

	if store.DeviceProps == nil {
		store.DeviceProps = &waCompanionReg.DeviceProps{}
	}
	store.DeviceProps.Os = new("macOS")
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_SAFARI.Enum()

	return &Manager{
		store:         st,
		registry:      reg,
		logger:        logger,
		waLogger:      waLog.Noop,
		seenMsgs:      make(map[string]time.Time),
		clients:       make(map[string]*whatsmeow.Client),
		offlineSynced: make(map[string]bool),
		senderRates:   make(map[string]senderWindow),
		cmdSem:        make(chan struct{}, maxConcurrentCmds),
		baseCtx:       ctx,
	}, nil
}

func (m *Manager) goTracked(fn func()) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		fn()
	}()
}

func (m *Manager) SetOnPaired(fn func(ctx context.Context, accountJID string, client *whatsmeow.Client)) {
	m.onPairedMu.Lock()
	defer m.onPairedMu.Unlock()
	m.onPaired = fn
}

func (m *Manager) notifyPairedAfterConnect(accountJID string, client *whatsmeow.Client) {
	m.onPairedMu.RLock()
	fn := m.onPaired
	m.onPairedMu.RUnlock()
	if fn == nil || client == nil || !client.IsConnected() {
		return
	}
	m.goTracked(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		fn(ctx, accountJID, client)
	})
}

func (m *Manager) IsOfflineSynced(accountJID string) bool {
	m.offlineSyncMu.RLock()
	defer m.offlineSyncMu.RUnlock()
	return m.offlineSynced[accountJID]
}

func (m *Manager) setOfflineSynced(accountJID string, synced bool) {
	m.offlineSyncMu.Lock()
	defer m.offlineSyncMu.Unlock()
	m.offlineSynced[accountJID] = synced
}

func (m *Manager) allowSender(accountJID, senderKey string, now time.Time) bool {
	key := accountJID + "|" + senderKey
	m.rateMu.Lock()
	defer m.rateMu.Unlock()

	if len(m.senderRates) > 8192 {
		for k, v := range m.senderRates {
			if now.After(v.resetAt) {
				delete(m.senderRates, k)
			}
		}
	}

	w, ok := m.senderRates[key]
	if !ok || now.After(w.resetAt) {
		m.senderRates[key] = senderWindow{count: 1, resetAt: now.Add(perSenderRateWindow)}
		return true
	}
	if w.count >= perSenderRateLimit {
		return false
	}
	w.count++
	m.senderRates[key] = w
	return true
}

func (m *Manager) Subscribe(hook EventHook) {
	if hook == nil {
		return
	}
	m.hookMu.Lock()
	defer m.hookMu.Unlock()
	m.hooks = append(m.hooks, hook)
}

func (m *Manager) Start(ctx context.Context) error {
	devices, err := m.store.Container().GetAllDevices(ctx)
	if err != nil {
		return fmt.Errorf("get stored devices: %w", err)
	}

	connectedCount := 0
	for _, dev := range devices {
		if dev.ID == nil {
			continue
		}
		if err := m.attachAndConnect(dev); err != nil {
			m.logger.Error("failed to connect stored device", "jid", dev.ID.String(), "err", err)
			continue
		}
		connectedCount++
	}

	m.logger.Info("bot manager started", "active_sessions", connectedCount)
	return nil
}

func (m *Manager) Stop(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	m.mu.Lock()
	clients := make([]*whatsmeow.Client, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.clients = make(map[string]*whatsmeow.Client)
	m.mu.Unlock()

	for _, c := range clients {
		if c != nil {
			c.Disconnect()
		}
	}

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		m.logger.Warn("bot manager stop timed out waiting for tasks", "err", ctx.Err())
		return ctx.Err()
	}
}

func (m *Manager) PairWithCode(ctx context.Context, phone string) (string, error) {
	cleanPhone := wagopherStore.DigitsOnly(phone)
	if cleanPhone == "" {
		return "", errors.New("invalid phone number")
	}

	dev := m.store.Container().NewDevice()
	client := whatsmeow.NewClient(dev, m.waLogger)

	qrChan, err := client.GetQRChannel(m.baseCtx)
	if err != nil {
		return "", fmt.Errorf("init pairing channel: %w", err)
	}

	if err := client.Connect(); err != nil {
		return "", fmt.Errorf("connect for pairing: %w", err)
	}

	select {
	case <-ctx.Done():
		client.Disconnect()
		return "", ctx.Err()
	case <-m.baseCtx.Done():
		client.Disconnect()
		return "", m.baseCtx.Err()
	case evt, ok := <-qrChan:
		if !ok || evt.Event != "code" {
			client.Disconnect()
			return "", fmt.Errorf("unexpected pairing state: %s", evt.Event)
		}
	}

	code, err := client.PairPhone(ctx, cleanPhone, true, whatsmeow.PairClientSafari, "Safari (macOS)")
	if err != nil {
		client.Disconnect()
		return "", fmt.Errorf("request pair code: %w", err)
	}

	m.goTracked(func() {
		m.awaitPairingCompletion(client, qrChan)
	})

	return code, nil
}

func (m *Manager) StartQRPairing(ctx context.Context) (<-chan QREvent, error) {
	dev := m.store.Container().NewDevice()
	client := whatsmeow.NewClient(dev, m.waLogger)

	qrChan, err := client.GetQRChannel(ctx)
	if err != nil {
		return nil, fmt.Errorf("get qr channel: %w", err)
	}

	if err := client.Connect(); err != nil {
		return nil, fmt.Errorf("connect for qr: %w", err)
	}

	out := make(chan QREvent, 4)
	m.goTracked(func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				client.Disconnect()
				return
			case <-m.baseCtx.Done():
				client.Disconnect()
				return
			case evt, ok := <-qrChan:
				if !ok {
					client.Disconnect()
					return
				}
				switch evt.Event {
				case "code":
					select {
					case out <- QREvent{Event: "code", Code: evt.Code}:
					case <-ctx.Done():
						client.Disconnect()
						return
					case <-m.baseCtx.Done():
						client.Disconnect()
						return
					}
				case "success":
					jid := m.registerClient(client)
					if jid == "" {
						client.Disconnect()
						select {
						case out <- QREvent{Event: "error", Error: "missing paired account JID"}:
						case <-ctx.Done():
						case <-m.baseCtx.Done():
						}
						return
					}
					if client.IsConnected() {
						m.notifyPairedAfterConnect(jid, client)
					}
					select {
					case out <- QREvent{Event: "success", AccountJID: jid}:
					case <-ctx.Done():
					case <-m.baseCtx.Done():
					}
					return
				default:
					client.Disconnect()
					select {
					case out <- QREvent{Event: evt.Event, Error: evt.Event}:
					case <-ctx.Done():
					case <-m.baseCtx.Done():
					}
					return
				}
			}
		}
	})

	return out, nil
}

func (m *Manager) ListAccounts(ctx context.Context) []AccountInfo {
	m.mu.RLock()
	snapshot := make(map[string]*whatsmeow.Client, len(m.clients))
	maps.Copy(snapshot, m.clients)
	m.mu.RUnlock()

	list := make([]AccountInfo, 0, len(snapshot))
	for jid, c := range snapshot {
		settings, err := m.store.GetAccount(ctx, jid)
		if err != nil {
			settings = wagopherStore.AccountSettings{AccountJID: jid, BotName: "Wagopher", Prefix: "!"}
		}
		list = append(list, AccountInfo{
			AccountJID: jid,
			BotName:    settings.BotName,
			Prefix:     settings.Prefix,
			Connected:  c.IsConnected(),
		})
	}
	return list
}

func (m *Manager) DisconnectAccount(ctx context.Context, accountJID string) error {
	m.mu.Lock()
	client, ok := m.clients[accountJID]
	if ok {
		delete(m.clients, accountJID)
	}
	m.mu.Unlock()
	m.setOfflineSynced(accountJID, false)

	if !ok {
		return fmt.Errorf("account %s not active", accountJID)
	}

	_ = client.Logout(ctx)
	client.Disconnect()
	return nil
}

func (m *Manager) awaitPairingCompletion(client *whatsmeow.Client, qrChan <-chan whatsmeow.QRChannelItem) {
	for {
		select {
		case <-m.baseCtx.Done():
			client.Disconnect()
			return
		case evt, ok := <-qrChan:
			if !ok {
				client.Disconnect()
				return
			}
			if evt.Event == "success" {
				jid := m.registerClient(client)
				if jid == "" {
					client.Disconnect()
					m.logger.Warn("paired account missing JID")
					return
				}
				if client.IsConnected() {
					m.notifyPairedAfterConnect(jid, client)
				}
				m.logger.Info("paired new account via code", "account_jid", jid)
				return
			}
			if evt.Event == "timeout" || evt.Event == "err-client-outdated" || evt.Event == "err-scanned-without-multidevice" {
				client.Disconnect()
				m.logger.Warn("pairing failed or timed out", "event", evt.Event)
				return
			}
		}
	}
}

func (m *Manager) attachAndConnect(dev *store.Device) error {
	client := whatsmeow.NewClient(dev, m.waLogger)
	if jid := m.registerClient(client); jid == "" {
		return errors.New("device missing JID")
	}
	return client.Connect()
}

func (m *Manager) registerClient(client *whatsmeow.Client) string {
	if client == nil || client.Store == nil || client.Store.ID == nil || client.Store.ID.IsEmpty() {
		return ""
	}

	accountJID := client.Store.ID.ToNonAD().String()
	m.setOfflineSynced(accountJID, false)

	if _, err := m.store.EnsureAccount(m.baseCtx, accountJID); err != nil {
		m.logger.Error("failed to ensure account settings", "account_jid", accountJID, "err", err)
	}

	client.AddEventHandler(func(evt any) {
		m.handleEvent(accountJID, client, evt)
	})

	m.mu.Lock()
	old, exists := m.clients[accountJID]
	if exists && old == client {
		m.mu.Unlock()
		return accountJID
	}
	m.clients[accountJID] = client
	m.mu.Unlock()

	if exists && old != nil {
		old.Disconnect()
	}

	return accountJID
}

func isStaleMessage(msg *events.Message, now time.Time) bool {
	if msg == nil {
		return true
	}
	if !msg.Info.Timestamp.IsZero() && now.Sub(msg.Info.Timestamp) > staleMessageMaxAge {
		return true
	}
	return false
}

func (m *Manager) handleEvent(accountJID string, client *whatsmeow.Client, evt any) {
	if _, isLoggedOut := evt.(*events.LoggedOut); isLoggedOut {
		m.mu.Lock()
		delete(m.clients, accountJID)
		m.mu.Unlock()
		m.setOfflineSynced(accountJID, false)
		return
	}

	if msg, ok := evt.(*events.Message); ok {
		now := time.Now()
		if msg.Message == nil || isStaleMessage(msg, now) {
			return
		}
		if !m.markMessageSeen(accountJID, msg.Info.ID, now) {
			return
		}
		m.notifyHooks(accountJID, client, evt)
		m.dispatchMessageCommand(accountJID, client, msg)
		return
	}

	if _, isOfflineSynced := evt.(*events.OfflineSyncCompleted); isOfflineSynced {
		m.setOfflineSynced(accountJID, true)
		m.notifyHooks(accountJID, client, evt)
		return
	}

	if _, isConnected := evt.(*events.Connected); isConnected {
		m.notifyPairedAfterConnect(accountJID, client)
		m.notifyHooks(accountJID, client, evt)
		m.goTracked(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := client.FetchAppState(ctx, appstate.WAPatchRegularHigh, false, false); err != nil {
				m.logger.Warn("initial appstate sync failed", "account_jid", accountJID, "err", err)
			}
		})
		return
	}

	m.notifyHooks(accountJID, client, evt)
}

func (m *Manager) notifyHooks(accountJID string, client *whatsmeow.Client, evt any) {
	m.hookMu.RLock()
	hooks := append([]EventHook(nil), m.hooks...)
	m.hookMu.RUnlock()

	for _, hook := range hooks {
		h := hook
		m.goTracked(func() {
			h(m.baseCtx, accountJID, client, evt)
		})
	}
}

func (m *Manager) dispatchMessageCommand(accountJID string, client *whatsmeow.Client, msg *events.Message) {
	text := extractText(msg)
	if text == "" {
		return
	}

	settings, err := m.store.GetAccount(m.baseCtx, accountJID)
	if err != nil {
		m.logger.Error("load account settings failed", "account_jid", accountJID, "err", err)
		return
	}

	senderNonAD := msg.Info.Sender.ToNonAD().String()
	altNonAD := msg.Info.SenderAlt.ToNonAD().String()
	if !m.allowSender(accountJID, senderNonAD, time.Now()) {
		return
	}

	if settings.OwnerOnly && !isAccountOwner(m.baseCtx, client, msg, settings.SudoJIDs) {
		return
	}

	if settings.Prefix == "" || !strings.HasPrefix(text, settings.Prefix) {
		return
	}

	raw := strings.TrimSpace(strings.TrimPrefix(text, settings.Prefix))
	if raw == "" {
		return
	}

	fields := strings.Fields(raw)
	cmdName := strings.ToLower(fields[0])
	args := fields[1:]

	plg, found := m.registry.Get(cmdName)
	if !found {
		return
	}

	enabled, scope, mergedSettings, err := m.store.GetPluginConfig(m.baseCtx, accountJID, plg)
	if err != nil {
		m.logger.Error("load plugin config failed", "account_jid", accountJID, "plugin", plg.Name(), "err", err)
		return
	}
	if !enabled {
		return
	}

	chatJID := msg.Info.Chat.ToNonAD().String()
	isGroup := msg.Info.IsGroup
	if !plugin.AllowsChat(scope, plugin.ModeCommand, chatJID, senderNonAD, isGroup) &&
		(altNonAD == "" || !plugin.AllowsChat(scope, plugin.ModeCommand, chatJID, altNonAD, isGroup)) {
		return
	}

	m.logger.Info("command invoked",
		"account_jid", accountJID,
		"chat", chatJID,
		"sender", senderNonAD,
		"command", plg.Name(),
		"args_count", len(args),
	)

	acctSnapshot := plugin.AccountSettings{
		AccountJID: settings.AccountJID,
		BotName:    settings.BotName,
		Prefix:     settings.Prefix,
		OwnerOnly:  settings.OwnerOnly,
	}

	select {
	case m.cmdSem <- struct{}{}:
	case <-m.baseCtx.Done():
		return
	default:
		m.logger.Warn("dropping command due to concurrency cap", "account_jid", accountJID, "plugin", plg.Name())
		return
	}

	if settings.ReactOnCmd {
		m.reactToCommand(client, msg, "⏳")
	}

	m.goTracked(func() {
		defer func() { <-m.cmdSem }()

		callCtx, cancel := context.WithTimeout(m.baseCtx, defaultCommandTimeout)
		defer cancel()

		cmdCtx := &plugin.CommandContext{
			Ctx:        callCtx,
			AccountJID: accountJID,
			Client:     client,
			Event:      msg,
			Args:       args,
			Mode:       plugin.ModeCommand,
			Account:    acctSnapshot,
			Settings:   mergedSettings,
		}

		execErr := plg.Execute(cmdCtx)
		if execErr != nil {
			m.logger.Error("plugin execution failed", "account_jid", accountJID, "plugin", plg.Name(), "err", execErr)
		}

		if settings.ReactOnCmd {
			if execErr != nil {
				m.reactToCommand(client, msg, "❌")
			} else {
				m.reactToCommand(client, msg, "✅")
			}
		}
	})
}

func (m *Manager) reactToCommand(client *whatsmeow.Client, msg *events.Message, emoji string) {
	if client == nil || msg == nil || !client.IsConnected() {
		return
	}

	chatJID := msg.Info.Chat
	senderJID := msg.Info.Sender
	msgID := msg.Info.ID

	m.goTracked(func() {
		reactCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, err := client.SendMessage(reactCtx, chatJID, client.BuildReaction(chatJID, senderJID, msgID, emoji))
		if err != nil {
			m.logger.Debug("failed to send command reaction", "chat", chatJID.String(), "msg_id", msgID, "emoji", emoji, "err", err)
		}
	})
}

func isAccountOwner(ctx context.Context, client *whatsmeow.Client, msg *events.Message, sudoJIDs []string) bool {
	if msg.Info.IsFromMe {
		return true
	}

	senderSet := plugin.ResolveIdentitySet(ctx, client, msg.Info.Sender.ToNonAD().String(), msg.Info.SenderAlt.ToNonAD().String())

	if client.Store != nil {
		if client.Store.ID != nil && !client.Store.ID.IsEmpty() {
			if plugin.MatchesAnyIdentity(senderSet, client.Store.ID.ToNonAD().String()) {
				return true
			}
		}
		if !client.Store.LID.IsEmpty() {
			if plugin.MatchesAnyIdentity(senderSet, client.Store.LID.ToNonAD().String()) {
				return true
			}
		}
	}

	for _, sudo := range sudoJIDs {
		trimmed := strings.TrimSpace(sudo)
		if trimmed == "" {
			continue
		}
		sudoSet := plugin.ResolveIdentitySet(ctx, client, trimmed, "")
		for id := range sudoSet {
			if plugin.MatchesAnyIdentity(senderSet, id) {
				return true
			}
		}
	}

	return false
}

func extractText(msg *events.Message) string {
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

func (m *Manager) Client(accountJID string) (*whatsmeow.Client, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.clients[accountJID]
	return c, ok
}
