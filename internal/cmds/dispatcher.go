// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// Messenger is the small WhatsApp surface required by chat commands.
type Messenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	OwnJID() types.JID
}

// Ctx provides a command with its reply destination and dependencies.
type Ctx struct {
	Context   context.Context
	Messenger Messenger
	Chat      types.JID
	Prefix    string
	Registry  *Registry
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
}

// Dispatcher parses incoming text and runs registered commands.
type Dispatcher struct {
	registry  *Registry
	messenger Messenger
	prefix    string
	ownerOnly bool
	logger    *slog.Logger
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
func (d *Dispatcher) Dispatch(ctx context.Context, incoming IncomingMessage) error {
	if d.ownerOnly && !incoming.FromMe {
		return nil
	}
	if !strings.HasPrefix(incoming.Text, d.prefix) {
		return nil
	}
	fields := strings.Fields(strings.TrimSpace(strings.TrimPrefix(incoming.Text, d.prefix)))
	if len(fields) == 0 {
		return nil
	}
	command, ok := d.registry.Lookup(fields[0])
	if !ok {
		return nil
	}
	commandCtx := &Ctx{
		Context:   ctx,
		Messenger: d.messenger,
		Chat:      incoming.Chat,
		Prefix:    d.prefix,
		Registry:  d.registry,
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
