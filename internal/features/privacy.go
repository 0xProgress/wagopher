// SPDX-License-Identifier: AGPL-3.0-only

package features

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/0xProgress/wagopher/internal/cache"
	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

const (
	privacyQueueSize = 32
	privacySendLimit = 4096
	privacyTimeout   = 3 * time.Minute
	viewOncePoll     = 100 * time.Millisecond
)

// PrivacyMessenger is the WhatsApp surface required by privacy handlers.
type PrivacyMessenger interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	SendCachedMedia(ctx context.Context, chat types.JID, message store.CachedMessage) error
	OwnJID() types.JID
}

// PrivacyHandler handles cached-message revocations and edits.
type PrivacyHandler struct {
	ctx        context.Context
	cancel     context.CancelFunc
	accountID  string
	settings   store.Store
	repository store.MessageStore
	messenger  PrivacyMessenger
	logger     *slog.Logger
	jobs       chan privacyJob
	worker     sync.WaitGroup
}

type privacyJob struct {
	kind    string
	message store.CachedMessage
	newBody string
	chat    types.JID
}

// NewPrivacyHandler creates a bounded asynchronous handler for delete and edit notifications.
func NewPrivacyHandler(ctx context.Context, accountID string, settings store.Store, repository store.MessageStore, messenger PrivacyMessenger, logger *slog.Logger) (*PrivacyHandler, error) {
	if accountID == "" || settings == nil || repository == nil || messenger == nil {
		return nil, errors.New("privacy handler requires an account, stores, and messenger")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}
	workerCtx, cancel := context.WithCancel(ctx)
	handler := &PrivacyHandler{
		ctx:        workerCtx,
		cancel:     cancel,
		accountID:  accountID,
		settings:   settings,
		repository: repository,
		messenger:  messenger,
		logger:     logger,
		jobs:       make(chan privacyJob, privacyQueueSize),
	}
	handler.worker.Add(1)
	go handler.runWorker()
	return handler, nil
}

// HandleEvent detects revoke/edit events and enqueues eligible owner notifications.
func (h *PrivacyHandler) HandleEvent(event *events.Message) {
	defer func() {
		if recover() != nil {
			h.logger.Error("recovered panic in privacy handler")
		}
	}()
	if event == nil {
		return
	}
	if event.RawMessage != nil {
		event = event.UnwrapRaw()
	}
	if event.Message == nil || event.Info.Chat.IsEmpty() {
		return
	}
	viewOnce := cache.IsViewOnce(event)
	reaction := event.Message.GetReactionMessage()
	protocol := event.Message.GetProtocolMessage()
	if !viewOnce && reaction == nil && protocol == nil && !event.IsEdit && event.Info.Edit != types.EditAttributeMessageEdit {
		return
	}
	settings, err := h.settings.AllSettings(h.ctx, h.accountID)
	if err != nil {
		h.logger.Debug("privacy settings unavailable")
		return
	}
	if viewOnce {
		h.handleViewOnce(event, settings)
		return
	}
	if reaction != nil {
		h.handleReaction(event, reaction, settings)
		return
	}
	if protocol != nil {
		switch protocol.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			h.handleRevoke(event, protocol.GetKey(), settings)
			return
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			h.handleEdit(event, protocol.GetKey().GetID(), protocol.GetEditedMessage(), settings)
			return
		}
	}
	if event.IsEdit || event.Info.Edit == types.EditAttributeMessageEdit {
		h.handleEdit(event, event.Info.ID, event.Message, settings)
	}
}

// Close cancels pending privacy work and waits for the worker to stop.
func (h *PrivacyHandler) Close() {
	h.cancel()
	h.worker.Wait()
}

func (h *PrivacyHandler) handleRevoke(event *events.Message, key *waCommon.MessageKey, settings map[string]string) {
	if key == nil || key.GetID() == "" || key.GetFromMe() ||
		!store.InScope(settings, "antidelete", event.Info.Chat.String(), event.Info.IsGroup) {
		return
	}
	message, found, err := h.repository.GetMessage(h.ctx, h.accountID, event.Info.Chat.String(), key.GetID())
	if err != nil {
		h.logger.Debug("cached delete lookup failed")
		return
	}
	if !found {
		h.logger.Debug("deleted message is not cached")
		return
	}
	select {
	case h.jobs <- privacyJob{kind: "revoke", message: message}:
	default:
		h.logger.Debug("privacy work queue full")
	}
}

func (h *PrivacyHandler) handleEdit(event *events.Message, messageID string, edited *waE2E.Message, settings map[string]string) {
	if messageID == "" || !store.InScope(settings, "antiedit", event.Info.Chat.String(), event.Info.IsGroup) {
		return
	}
	message, found, err := h.repository.GetMessage(h.ctx, h.accountID, event.Info.Chat.String(), messageID)
	if err != nil {
		h.logger.Debug("cached edit lookup failed")
		return
	}
	if !found {
		h.logger.Debug("edited message is not cached")
		return
	}
	body := truncateUTF8(messageBody(edited), 4096)
	job := privacyJob{kind: "edit", message: message, newBody: body}
	select {
	case h.jobs <- job:
	default:
		h.logger.Debug("privacy work queue full")
	}
}

func (h *PrivacyHandler) handleViewOnce(event *events.Message, settings map[string]string) {
	chatJID := event.Info.Chat.String()
	if !store.InScope(settings, "antiviewonce", chatJID, event.Info.IsGroup) || settings["antiviewonce_mode"] != "auto" {
		return
	}
	if !store.InScope(settings, "cache_media", chatJID, event.Info.IsGroup) {
		h.enqueueViewOnceNotice("viewonce-disabled", event.Info.Chat)
		return
	}
	message, found, err := h.repository.GetMessage(h.ctx, h.accountID, chatJID, string(event.Info.ID))
	if err != nil {
		h.logger.Debug("view-once cache lookup failed")
		return
	}
	if !found || !message.ViewOnce {
		h.logger.Debug("view-once message is not cached")
		return
	}
	if message.Forwarded {
		return
	}
	select {
	case h.jobs <- privacyJob{kind: "viewonce", message: message}:
	default:
		h.logger.Debug("privacy work queue full")
	}
}

func (h *PrivacyHandler) handleReaction(event *events.Message, reaction *waE2E.ReactionMessage, settings map[string]string) {
	if !event.Info.IsFromMe || reaction.GetText() == "" || reaction.GetText() != settings["vo_react_emoji"] {
		return
	}
	chatJID := event.Info.Chat.String()
	if !store.InScope(settings, "antiviewonce", chatJID, event.Info.IsGroup) || settings["antiviewonce_mode"] != "react" {
		return
	}
	if !store.InScope(settings, "cache_media", chatJID, event.Info.IsGroup) {
		h.enqueueViewOnceNotice("viewonce-disabled", event.Info.Chat)
		return
	}
	targetID := reaction.GetKey().GetID()
	if targetID == "" {
		return
	}
	message, found, err := h.repository.GetMessage(h.ctx, h.accountID, chatJID, targetID)
	if err != nil {
		h.logger.Debug("view-once reaction lookup failed")
		return
	}
	if !found || !message.ViewOnce {
		select {
		case h.jobs <- privacyJob{kind: "viewonce-missing", chat: event.Info.Chat}:
		default:
			h.logger.Debug("privacy work queue full")
		}
		return
	}
	if message.Forwarded {
		return
	}
	select {
	case h.jobs <- privacyJob{kind: "viewonce", message: message}:
	default:
		h.logger.Debug("privacy work queue full")
	}
}

func (h *PrivacyHandler) enqueueViewOnceNotice(kind string, chat types.JID) {
	select {
	case h.jobs <- privacyJob{kind: kind, chat: chat}:
	default:
		h.logger.Debug("privacy work queue full")
	}
}

func (h *PrivacyHandler) runWorker() {
	defer h.worker.Done()
	for {
		select {
		case <-h.ctx.Done():
			return
		case job := <-h.jobs:
			h.process(job)
		}
	}
}

func (h *PrivacyHandler) process(job privacyJob) {
	ctx, cancel := context.WithTimeout(h.ctx, privacyTimeout)
	defer cancel()
	owner := h.messenger.OwnJID().ToNonAD()
	if owner.IsEmpty() {
		return
	}
	switch job.kind {
	case "revoke":
		h.forwardDeleted(ctx, owner, job.message)
	case "edit":
		h.notifyEdit(ctx, owner, job.message, job.newBody)
	case "viewonce":
		h.forwardViewOnce(ctx, owner, job.message)
	case "viewonce-missing":
		if err := h.messenger.SendText(ctx, owner, "That view-once message is no longer cached."); err != nil {
			h.logger.Debug("view-once expiry notification failed")
		}
	case "viewonce-disabled":
		if err := h.messenger.SendText(ctx, owner, "View-once media caching is not enabled for that chat."); err != nil {
			h.logger.Debug("view-once settings notification failed")
		}
	}
}

func (h *PrivacyHandler) forwardDeleted(ctx context.Context, owner types.JID, message store.CachedMessage) {
	sentAt := time.Unix(message.Timestamp, 0).UTC().Format("2006-01-02 15:04 UTC")
	header := fmt.Sprintf("🗑️ Deleted message\nFrom: %s\nChat: %s\nSent: %s",
		message.SenderJID, message.ChatJID, sentAt)
	if err := h.messenger.SendText(ctx, owner, header); err != nil {
		h.logger.Debug("delete notification send failed")
		return
	}
	if message.MediaPath != "" {
		if err := h.messenger.SendCachedMedia(ctx, owner, message); err != nil {
			h.logger.Debug("deleted media forwarding failed")
			if message.Body == "" {
				return
			}
		} else {
			return
		}
	}
	body := message.Body
	if body == "" {
		body = "[no text content]"
	}
	if err := h.messenger.SendText(ctx, owner, truncateUTF8(body, privacySendLimit)); err != nil {
		h.logger.Debug("deleted message content send failed")
	}
}

func (h *PrivacyHandler) notifyEdit(ctx context.Context, owner types.JID, old store.CachedMessage, newBody string) {
	if err := h.repository.SaveMessageEdit(ctx, old.AccountID, old.ChatJID, old.MessageID, newBody, time.Now().Unix()); err != nil {
		h.logger.Debug("message edit history update failed")
		return
	}
	oldBody := old.Body
	if oldBody == "" {
		oldBody = "[no text content]"
	}
	if newBody == "" {
		newBody = "[no text content]"
	}
	text := "✏️ Edited message\nOld: " + truncateUTF8(oldBody, 1800) + "\nNew: " + truncateUTF8(newBody, 1800)
	if len(text) > privacySendLimit {
		text = truncateUTF8(text, privacySendLimit)
	}
	if err := h.messenger.SendText(ctx, owner, text); err != nil {
		h.logger.Debug("edit notification send failed")
	}
}

func (h *PrivacyHandler) forwardViewOnce(ctx context.Context, owner types.JID, message store.CachedMessage) {
	ticker := time.NewTicker(viewOncePoll)
	defer ticker.Stop()
	for {
		current, found, err := h.repository.GetMessage(ctx, message.AccountID, message.ChatJID, message.MessageID)
		if err != nil {
			h.logger.Debug("view-once media lookup failed")
			return
		}
		if !found || !current.ViewOnce {
			h.notifyViewOnceUnavailable(ctx, owner)
			return
		}
		if current.Forwarded {
			return
		}
		if current.MediaPath != "" {
			message = current
			break
		}
		select {
		case <-ctx.Done():
			h.notifyViewOnceUnavailable(ctx, owner)
			return
		case <-ticker.C:
		}
	}
	sentAt := time.Unix(message.Timestamp, 0).UTC().Format("2006-01-02 15:04 UTC")
	header := fmt.Sprintf("👁️ View-once message\nFrom: %s\nChat: %s\nSent: %s",
		message.SenderJID, message.ChatJID, sentAt)
	if err := h.messenger.SendText(ctx, owner, header); err != nil {
		h.logger.Debug("view-once notification send failed")
		return
	}
	if err := h.messenger.SendCachedMedia(ctx, owner, message); err != nil {
		h.logger.Debug("view-once media forwarding failed")
		return
	}
	marked, err := h.repository.MarkViewOnceForwarded(ctx, message.AccountID, message.ChatJID, message.MessageID)
	if err != nil || !marked {
		h.logger.Debug("view-once forwarding state update failed")
	}
}

func (h *PrivacyHandler) notifyViewOnceUnavailable(ctx context.Context, owner types.JID) {
	if err := h.messenger.SendText(ctx, owner, "That view-once media could not be retrieved from the cache."); err != nil {
		h.logger.Debug("view-once cache miss notification failed")
	}
}

func messageBody(message *waE2E.Message) string {
	if message == nil {
		return ""
	}
	switch {
	case message.GetConversation() != "":
		return message.GetConversation()
	case message.GetExtendedTextMessage() != nil:
		return message.GetExtendedTextMessage().GetText()
	case message.GetImageMessage() != nil:
		return message.GetImageMessage().GetCaption()
	case message.GetVideoMessage() != nil:
		return message.GetVideoMessage().GetCaption()
	case message.GetDocumentMessage() != nil:
		return message.GetDocumentMessage().GetCaption()
	default:
		return ""
	}
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	end := 0
	for end < len(value) {
		_, size := utf8.DecodeRuneInString(value[end:])
		if end+size > maxBytes {
			break
		}
		end += size
	}
	return strings.TrimSpace(value[:end])
}
