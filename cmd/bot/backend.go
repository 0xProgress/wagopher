// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"

	"github.com/0xProgress/wagopher/internal/store"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

type botBackend interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	SendStickerFile(ctx context.Context, chat types.JID, path string, animated bool) error
	SendImageFile(ctx context.Context, chat types.JID, path string) error
	SendMediaFile(ctx context.Context, chat types.JID, path, mimetype, filename string) error
	SetReadReceipts(ctx context.Context, enabled bool) error
	MarkStatusRead(ctx context.Context, message *events.Message) error
	SendCachedMedia(ctx context.Context, chat types.JID, message store.CachedMessage) error
	DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error
	OwnJID() types.JID
	AddEventHandler(handler func(any)) uint32
	Connect(ctx context.Context, pairPhone string) error
	Close() error
}
