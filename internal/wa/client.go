// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mdp/qrterminal/v3"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"
)

// Manager owns the WhatsApp client and its persistent device store.
type Manager struct {
	client         *whatsmeow.Client
	container      *sqlstore.Container
	logger         *slog.Logger
	dataDir        string
	pairingMu      sync.Mutex
	pairingEvents  chan PairingEvent
	pairingReady   chan struct{}
	pairingQR      string
	pairingStarted bool
	pairingCancel  context.CancelFunc
	linked         atomic.Bool
}

// New opens the private on-disk device store and constructs a WhatsApp client.
func New(ctx context.Context, dataDir string, debug bool, logger *slog.Logger) (*Manager, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("secure data directory: %w", err)
	}
	dbPath, err := filepath.Abs(filepath.Join(dataDir, "whatsapp.db"))
	if err != nil {
		return nil, fmt.Errorf("resolve WhatsApp database path: %w", err)
	}
	dsnURL := url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode(WAL)")
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "synchronous(NORMAL)")
	query.Add("_pragma", "cache_size(-2000)")
	dsnURL.RawQuery = query.Encode()

	level := "WARN"
	if debug {
		level = "DEBUG"
	}
	container, err := sqlstore.New(ctx, "sqlite", dsnURL.String(), waLog.Stdout("WA", level, false))
	if err != nil {
		return nil, fmt.Errorf("open WhatsApp store: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		_ = container.Close()
		return nil, fmt.Errorf("load WhatsApp device: %w", err)
	}

	manager := &Manager{
		container:     container,
		logger:        logger,
		dataDir:       dataDir,
		pairingEvents: make(chan PairingEvent, 16),
		pairingReady:  make(chan struct{}),
		client:        whatsmeow.NewClient(device, waLog.Stdout("WA", level, false)),
	}
	manager.linked.Store(device.ID != nil)
	manager.client.AddEventHandler(manager.handleEvent)
	return manager, nil
}

// Connect starts the client and waits for QR pairing unless a phone is supplied.
func (m *Manager) Connect(ctx context.Context, pairPhone string) error {
	if m.IsLinked() {
		if err := m.client.Connect(); err != nil {
			return fmt.Errorf("connect WhatsApp client: %w", err)
		}
		return nil
	}

	m.pairingMu.Lock()
	if m.pairingStarted {
		m.pairingMu.Unlock()
		return nil
	}
	qrChannel, err := m.client.GetQRChannel(ctx)
	if err != nil {
		m.pairingMu.Unlock()
		return fmt.Errorf("prepare WhatsApp pairing: %w", err)
	}
	if err := m.client.Connect(); err != nil {
		m.pairingMu.Unlock()
		return fmt.Errorf("connect WhatsApp client: %w", err)
	}
	pairCtx, cancel := context.WithCancel(ctx)
	m.pairingCancel = cancel
	m.pairingStarted = true
	m.pairingMu.Unlock()

	fmt.Fprintln(os.Stdout, "WhatsApp pairing is ready; use the dashboard or scan the QR code below.")
	go m.consumePairing(pairCtx, qrChannel)
	if pairPhone != "" {
		go func() {
			pairCtx, cancel := context.WithTimeout(pairCtx, 30*time.Second)
			defer cancel()
			if _, err := m.PairPhone(pairCtx, pairPhone); err != nil {
				m.emitPairing(PairingEvent{Type: "error", Message: "Phone pairing failed"})
				m.logger.Warn("WhatsApp phone pairing failed")
			}
		}()
	}
	return nil
}

func (m *Manager) consumePairing(ctx context.Context, qrChannel <-chan whatsmeow.QRChannelItem) {
	defer func() {
		if recovered := recover(); recovered != nil {
			m.logger.Error("WhatsApp pairing handler panicked")
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-qrChannel:
			if !ok {
				m.emitPairing(PairingEvent{Type: "error", Message: "Pairing channel closed"})
				return
			}
			switch item.Event {
			case "code":
				m.pairingMu.Lock()
				m.pairingQR = item.Code
				select {
				case <-m.pairingReady:
				default:
					close(m.pairingReady)
				}
				m.pairingMu.Unlock()
				fmt.Fprintln(os.Stdout, "Scan this QR code with WhatsApp:")
				qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
				m.emitPairing(PairingEvent{Type: "qr", Code: item.Code})
			case whatsmeow.QRChannelSuccess.Event:
				m.linked.Store(true)
				m.emitPairing(PairingEvent{Type: "success"})
				return
			case whatsmeow.QRChannelTimeout.Event:
				m.emitPairing(PairingEvent{Type: "timeout"})
				return
			default:
				m.logger.Warn("WhatsApp pairing failed")
				m.emitPairing(PairingEvent{Type: "error", Message: "Pairing failed"})
				return
			}
		}
	}
}

func (m *Manager) emitPairing(event PairingEvent) {
	select {
	case m.pairingEvents <- event:
	default:
		select {
		case <-m.pairingEvents:
		default:
		}
		select {
		case m.pairingEvents <- event:
		default:
		}
	}
}

// StartQR starts nonblocking QR pairing for the web setup wizard.
func (m *Manager) StartQR(ctx context.Context) error {
	if m.IsLinked() {
		return errors.New("WhatsApp account is already linked")
	}
	return m.Connect(ctx, "")
}

// PairingEvents returns the bounded stream of pairing updates.
func (m *Manager) PairingEvents() <-chan PairingEvent {
	return m.pairingEvents
}

// PairPhone requests a short-lived link code after pairing has started.
func (m *Manager) PairPhone(ctx context.Context, phone string) (string, error) {
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-m.pairingReady:
	}
	code, err := m.client.PairPhone(ctx, phone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
	if err != nil {
		return "", fmt.Errorf("request WhatsApp pairing code: %w", err)
	}
	m.emitPairing(PairingEvent{Type: "phone_code", Code: code})
	fmt.Fprintln(os.Stdout, "Enter the WhatsApp link code shown in the dashboard.")
	fmt.Fprintln(os.Stdout, code)
	return code, nil
}

// IsLinked reports whether this client has a paired WhatsApp device.
func (m *Manager) IsLinked() bool {
	return m.linked.Load()
}

// IsConnected reports whether the WhatsApp websocket is currently connected.
func (m *Manager) IsConnected() bool {
	return m.client.IsConnected()
}

// ListChats returns a bounded, name-only list for dashboard scope selection.
func (m *Manager) ListChats(ctx context.Context, query string) ([]map[string]string, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	chats := make([]map[string]string, 0, 100)
	contacts, err := m.client.Store.Contacts.GetAllContacts(ctx)
	if err != nil {
		return nil, fmt.Errorf("load WhatsApp contacts: %w", err)
	}
	for jid, contact := range contacts {
		name := contact.FullName
		if name == "" {
			name = contact.PushName
		}
		if name == "" {
			name = contact.BusinessName
		}
		if name == "" {
			name = jid.User
		}
		if query != "" && !strings.Contains(strings.ToLower(name), query) && !strings.Contains(strings.ToLower(jid.String()), query) {
			continue
		}
		chats = append(chats, map[string]string{"id": jid.String(), "name": name})
	}
	if m.client.IsConnected() {
		groups, groupErr := m.client.GetJoinedGroups(ctx)
		if groupErr == nil {
			for _, group := range groups {
				if query != "" && !strings.Contains(strings.ToLower(group.Name), query) && !strings.Contains(strings.ToLower(group.JID.String()), query) {
					continue
				}
				name := group.Name
				if name == "" {
					name = group.JID.String()
				}
				chats = append(chats, map[string]string{"id": group.JID.String(), "name": name})
			}
		}
	}
	sort.Slice(chats, func(i, j int) bool {
		if chats[i]["name"] == chats[j]["name"] {
			return chats[i]["id"] < chats[j]["id"]
		}
		return chats[i]["name"] < chats[j]["name"]
	})
	if len(chats) > 500 {
		chats = chats[:500]
	}
	return chats, nil
}

// Reconnect opens a new WhatsApp connection for an already-linked device.
func (m *Manager) Reconnect(ctx context.Context) error {
	if !m.IsLinked() {
		return errors.New("WhatsApp account is not linked")
	}
	m.client.Disconnect()
	if err := m.client.Connect(); err != nil {
		return fmt.Errorf("reconnect WhatsApp client: %w", err)
	}
	return nil
}

// Logout unlinks the device and removes its local WhatsApp credentials.
func (m *Manager) Logout(ctx context.Context) error {
	if err := m.client.Logout(ctx); err != nil {
		return fmt.Errorf("unlink WhatsApp account: %w", err)
	}
	m.linked.Store(false)
	return nil
}

// Close disconnects the client and closes its database.
func (m *Manager) Close() error {
	m.pairingMu.Lock()
	if m.pairingCancel != nil {
		m.pairingCancel()
	}
	m.pairingMu.Unlock()
	if m.client != nil {
		m.client.Disconnect()
	}
	if m.container != nil {
		if err := m.container.Close(); err != nil {
			return fmt.Errorf("close WhatsApp store: %w", err)
		}
	}
	return nil
}

// AddEventHandler registers a function for WhatsApp events.
func (m *Manager) AddEventHandler(handler func(any)) uint32 {
	return m.client.AddEventHandler(handler)
}

// SetReadReceipts updates the account-wide WhatsApp read-receipt privacy setting.
func (m *Manager) SetReadReceipts(ctx context.Context, enabled bool) error {
	value := types.PrivacySettingNone
	if enabled {
		value = types.PrivacySettingAll
	}
	if _, err := m.client.SetPrivacySetting(ctx, types.PrivacySettingTypeReadReceipts, value); err != nil {
		return fmt.Errorf("update WhatsApp read-receipt setting: %w", err)
	}
	return nil
}

// MarkStatusRead sends a read receipt for one incoming status update.
func (m *Manager) MarkStatusRead(ctx context.Context, message *events.Message) error {
	if message == nil || message.Info.Chat != types.StatusBroadcastJID || message.Info.IsFromMe || message.Info.ID == "" {
		return errors.New("status message is invalid")
	}
	if err := m.client.MarkRead(ctx, []types.MessageID{message.Info.ID}, message.Info.Timestamp, message.Info.Chat, message.Info.Sender); err != nil {
		return fmt.Errorf("mark status as read: %w", err)
	}
	return nil
}

func (m *Manager) handleEvent(event any) {
	defer func() {
		if recover() != nil {
			m.logger.Error("recovered panic in WhatsApp event handler")
		}
	}()
	switch event.(type) {
	case *events.Connected:
		m.logger.Info("WhatsApp connected")
	case *events.Disconnected:
		m.logger.Info("WhatsApp disconnected")
	case *events.LoggedOut:
		m.logger.Warn("WhatsApp account logged out; pairing is required")
	default:
	}
}
