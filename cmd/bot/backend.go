// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

type botBackend interface {
	SendText(ctx context.Context, chat types.JID, text string) error
	DownloadToFile(ctx context.Context, message whatsmeow.DownloadableMessage, file whatsmeow.File) error
	OwnJID() types.JID
	AddEventHandler(handler func(any)) uint32
	Connect(ctx context.Context, pairPhone string) error
	Close() error
}
