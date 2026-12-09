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
	client    *whatsmeow.Client
	container *sqlstore.Container
	logger    *slog.Logger
	dataDir   string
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
		container: container,
		logger:    logger,
		dataDir:   dataDir,
		client:    whatsmeow.NewClient(device, waLog.Stdout("WA", level, false)),
	}
	manager.client.AddEventHandler(manager.handleEvent)
	return manager, nil
}

// Connect starts the client and waits for QR pairing unless a phone is supplied.
func (m *Manager) Connect(ctx context.Context, pairPhone string) error {
	if m.client.Store.ID != nil {
		if err := m.client.Connect(); err != nil {
			return fmt.Errorf("connect WhatsApp client: %w", err)
		}
		return nil
	}

	qrChannel, err := m.client.GetQRChannel(ctx)
	if err != nil {
		return fmt.Errorf("prepare WhatsApp pairing: %w", err)
	}
	if err := m.client.Connect(); err != nil {
		return fmt.Errorf("connect WhatsApp client: %w", err)
	}

	if pairPhone != "" {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-qrChannel:
			if !ok {
				return errors.New("WhatsApp pairing channel closed")
			}
			if item.Event != "code" {
				if item.Error != nil {
					return fmt.Errorf("prepare phone pairing: %w", item.Error)
				}
				return fmt.Errorf("prepare phone pairing: unexpected event %q", item.Event)
			}
		}
		pairCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		code, err := m.client.PairPhone(pairCtx, pairPhone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
		if err != nil {
			return fmt.Errorf("request WhatsApp pairing code: %w", err)
		}
		fmt.Fprintln(os.Stdout, "Enter this code in WhatsApp to link wagopher:")
		fmt.Fprintln(os.Stdout, code)
		return nil
	}

	fmt.Fprintln(os.Stdout, "Scan this QR code with WhatsApp:")
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-qrChannel:
			if !ok {
				return errors.New("WhatsApp pairing channel closed")
			}
			switch item.Event {
			case "code":
				qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
			case whatsmeow.QRChannelSuccess.Event:
				return nil
			case whatsmeow.QRChannelTimeout.Event:
				return errors.New("WhatsApp pairing timed out")
			default:
				if item.Error != nil {
					return fmt.Errorf("WhatsApp pairing failed: %w", item.Error)
				}
				return fmt.Errorf("WhatsApp pairing failed with event %q", item.Event)
			}
		}
	}
}

// Close disconnects the client and closes its database.
func (m *Manager) Close() error {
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
