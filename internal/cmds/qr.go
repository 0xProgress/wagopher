// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
	"rsc.io/qr"
)

type imageMessenger interface {
	SendImage(ctx context.Context, chat types.JID, data []byte, mimetype, caption string) error
}

func init() {
	Register(&Command{
		Name:     "qr",
		Category: "Utilities",
		Summary:  "Create a QR code from text",
		Usage:    "/qr <text>",
		Examples: []string{"/qr https://example.com"},
		Run:      runQR,
	})
}

func runQR(ctx context.Context, commandCtx *Ctx, args []string) error {
	text := strings.TrimSpace(strings.Join(args, " "))
	if text == "" || len(text) > 2048 {
		return commandCtx.Reply("Use /qr <text> with up to 2048 characters.")
	}
	messenger, ok := commandCtx.Messenger.(imageMessenger)
	if !ok {
		return commandCtx.Reply("Image sending is unavailable right now.")
	}
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return commandCtx.Reply("I couldn't create a QR code from that text.")
	}
	image := code.PNG()
	if len(image) == 0 || len(image) > 2<<20 {
		return commandCtx.Reply("That QR code is too large to send.")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := messenger.SendImage(sendCtx, commandCtx.Chat, image, "image/png", ""); err != nil {
		return commandCtx.Reply("I couldn't send the QR code.")
	}
	return nil
}
