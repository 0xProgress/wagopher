// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Messenger is the small WhatsApp surface required by chat commands.
type Messenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	OwnJID() types.JID
}

// DownloadQueue queues validated requests for the bounded downloader worker.
type DownloadQueue interface {
	Queue(ctx context.Context, chat types.JID, rawURL string, audio bool) error
}

// Ctx provides a command with its reply destination and dependencies.
type Ctx struct {
	Context        context.Context
	Messenger      Messenger
	Chat           types.JID
	Prefix         string
	Registry       *Registry
	Settings       store.Store
	AccountID      string
	CountryCode    string
	Event          *events.Message
	MediaQueue     MediaQueue
	Reminders      store.ReminderStore
	Downloads      DownloadQueue
	AvailableTools map[string]bool
}

// Reply sends a short text response to the command's current chat.
func (c *Ctx) Reply(text string) error {
	if c.Messenger == nil {
		return errors.New("messenger is unavailable")
	}
	return c.Messenger.SendText(c.Context, c.Chat, text)
}

// IncomingMessage contains the text and source properties used by dispatch.
type IncomingMessage struct {
	FromMe bool
	Chat   types.JID
	Text   string
	Event  *events.Message
}

// MediaQueue accepts bounded image-conversion jobs without doing heavy work in handlers.
type MediaQueue interface {
	QueueSticker(ctx context.Context, chat types.JID, event *events.Message) error
	QueueToImage(ctx context.Context, chat types.JID, event *events.Message) error
	QueueSaveStatus(ctx context.Context, event *events.Message, owner types.JID) error
}

// Dispatcher parses incoming text and runs registered commands.
type Dispatcher struct {
	registry       *Registry
	messenger      Messenger
	prefix         string
	ownerOnly      bool
	logger         *slog.Logger
	settings       store.Store
	accountID      string
	countryCode    string
	mediaQueue     MediaQueue
	reminders      store.ReminderStore
	downloads      DownloadQueue
	availableTools map[string]bool
}

// NewDispatcher constructs a dispatcher with the supplied command policy.
func NewDispatcher(registry *Registry, messenger Messenger, prefix string, ownerOnly bool, logger *slog.Logger) *Dispatcher {
	if registry == nil {
		registry = DefaultRegistry()
	}
	if prefix == "" {
		prefix = "/"
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{
		registry:  registry,
		messenger: messenger,
		prefix:    prefix,
		ownerOnly: ownerOnly,
		logger:    logger,
	}
}

// Dispatch executes a recognized command from an eligible message.
// SetSettingsStore configures shared persistence for settings commands.
func (d *Dispatcher) SetSettingsStore(settings store.Store, accountID string) {
	d.settings = settings
	d.accountID = accountID
}

// SetDefaultCountryCode configures national-number normalization for utility commands.
func (d *Dispatcher) SetDefaultCountryCode(countryCode string) {
	d.countryCode = countryCode
}

// SetMediaQueue configures the asynchronous media conversion worker.
func (d *Dispatcher) SetMediaQueue(queue MediaQueue) {
	d.mediaQueue = queue
}

// SetReminderStore configures persisted reminder creation.
func (d *Dispatcher) SetReminderStore(reminders store.ReminderStore) {
	d.reminders = reminders
}

// SetDownloadQueue configures the bounded universal downloader.
func (d *Dispatcher) SetDownloadQueue(queue DownloadQueue) {
	d.downloads = queue
}

// SetAvailableTools updates the detected optional-tool states used by command dispatch.
func (d *Dispatcher) SetAvailableTools(available map[string]bool) {
	d.availableTools = make(map[string]bool, len(available))
	for name, found := range available {
		d.availableTools[name] = found
	}
}

func (d *Dispatcher) Dispatch(ctx context.Context, incoming IncomingMessage) error {
	if d.ownerOnly && !incoming.FromMe {
		return nil
	}
	prefix := d.prefix
	if d.settings != nil {
		value, ok, err := d.settings.GetSetting(ctx, d.accountID, "prefix")
		if err != nil {
			return err
		}
		if ok {
			prefix = value
		}
	}
	if !strings.HasPrefix(incoming.Text, prefix) {
		return nil
	}
	fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(incoming.Text, prefix)))
	if len(fields) == 0 {
		return nil
	}
	command, ok := d.registry.Lookup(fields[0])
	if !ok {
		return nil
	}
	for _, requirement := range command.Requires {
		if d.availableTools != nil && !d.availableTools[requirement] {
			return d.messenger.SendText(ctx, incoming.Chat, requirement+" is unavailable; install it in ./bin or on PATH.")
		}
	}
	commandCtx := &Ctx{
		Context:        ctx,
		Messenger:      d.messenger,
		Chat:           incoming.Chat,
		Prefix:         prefix,
		Registry:       d.registry,
		Settings:       d.settings,
		AccountID:      d.accountID,
		CountryCode:    d.countryCode,
		Event:          incoming.Event,
		MediaQueue:     d.mediaQueue,
		Reminders:      d.reminders,
		Downloads:      d.downloads,
		AvailableTools: d.availableTools,
	}
	args := fields[1:]
	if err := runCommand(ctx, command, commandCtx, args, d.logger); err != nil {
		d.logger.Warn("command failed", "command", command.Name)
		return err
	}
	return nil
}

func runCommand(ctx context.Context, command *Command, commandCtx *Ctx, args []string, logger *slog.Logger) (err error) {
	defer func() {
		if recover() != nil {
			logger.Error("recovered panic in command", "command", command.Name)
			err = errors.New("command failed")
		}
	}()
	return command.Run(ctx, commandCtx, args)
}
