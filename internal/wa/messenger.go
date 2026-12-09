// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"fmt"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// SendText sends a plain-text message to one WhatsApp chat.
func (m *Manager) SendText(ctx context.Context, chat types.JID, text string) error {
	message := &waE2E.Message{Conversation: proto.String(text)}
	if _, err := m.client.SendMessage(ctx, chat, message); err != nil {
		return fmt.Errorf("send WhatsApp text: %w", err)
	}
	return nil
}

// DownloadToFile streams WhatsApp media into a caller-provided file.
func (m *Manager) DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error {
	if err := m.client.DownloadToFile(ctx, message, file); err != nil {
		return fmt.Errorf("download WhatsApp media: %w", err)
	}
	return nil
}

// OwnJID returns the linked account's JID, or the zero JID before pairing.
func (m *Manager) OwnJID() types.JID {
	if m.client.Store.ID == nil {
		return types.JID{}
	}
	return *m.client.Store.ID
}
