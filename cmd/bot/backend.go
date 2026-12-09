// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"

	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/wa"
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
	ListChats(ctx context.Context, query string) ([]map[string]string, error)
	AddEventHandler(handler func(any)) uint32
	Connect(ctx context.Context, pairPhone string) error
	IsLinked() bool
	IsConnected() bool
	StartQR(ctx context.Context) error
	PairingEvents() <-chan wa.PairingEvent
	PairPhone(ctx context.Context, number string) (string, error)
	Reconnect(ctx context.Context) error
	Logout(ctx context.Context) error
	Close() error
}
