// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"log/slog"

	"github.com/0xProgress/wagopher/internal/cmds"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// MessageHandler processes one incoming WhatsApp message.
type MessageHandler func(*events.Message)

// Router sends messages to the cache, privacy handlers, and command dispatcher.
type Router struct {
	ctx             context.Context
	cacheHandler    MessageHandler
	privacyHandlers []MessageHandler
	awayHandler     MessageHandler
	dispatcher      *cmds.Dispatcher
	logger          *slog.Logger
}

// NewRouter creates an event router with an application context.
func NewRouter(ctx context.Context, dispatcher *cmds.Dispatcher, logger *slog.Logger) *Router {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Router{ctx: ctx, dispatcher: dispatcher, logger: logger}
}

// SetCacheHandler installs the first message-processing stage.
func (r *Router) SetCacheHandler(handler MessageHandler) {
	r.cacheHandler = handler
}

// AddPrivacyHandler appends a privacy stage after caching.
func (r *Router) AddPrivacyHandler(handler MessageHandler) {
	if handler != nil {
		r.privacyHandlers = append(r.privacyHandlers, handler)
	}
}

// SetAwayHandler installs the asynchronous away-reply stage after privacy handlers.
func (r *Router) SetAwayHandler(handler MessageHandler) {
	r.awayHandler = handler
}

// Handle routes known WhatsApp event types and silently ignores the rest.
func (r *Router) Handle(event any) {
	defer func() {
		if recover() != nil {
			r.logger.Error("recovered panic in WhatsApp event router")
		}
	}()
	switch message := event.(type) {
	case *events.Message:
		r.handleMessage(message)
	default:
	}
}

func (r *Router) handleMessage(message *events.Message) {
	if message == nil {
		return
	}
	if r.cacheHandler != nil {
		r.runMessageHandler(r.cacheHandler, message)
	}
	for _, handler := range r.privacyHandlers {
		r.runMessageHandler(handler, message)
	}
	if r.awayHandler != nil {
		r.runMessageHandler(r.awayHandler, message)
	}
	if r.dispatcher != nil && !message.IsEdit && message.Info.Edit != types.EditAttributeMessageEdit {
		if err := r.dispatcher.Dispatch(r.ctx, cmds.IncomingMessage{
			FromMe: message.Info.IsFromMe,
			Chat:   message.Info.Chat,
			Text:   messageText(message.Message),
			Event:  message,
		}); err != nil {
			r.logger.Warn("command execution failed")
		}
	}
}

func (r *Router) runMessageHandler(handler MessageHandler, message *events.Message) {
	defer func() {
		if recover() != nil {
			r.logger.Error("recovered panic in message handler")
		}
	}()
	handler(message)
}

func messageText(message *waE2E.Message) string {
	if message == nil {
		return ""
	}
	if text := message.GetConversation(); text != "" {
		return text
	}
	return message.GetExtendedTextMessage().GetText()
}
