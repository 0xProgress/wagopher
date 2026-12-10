// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
)

func init() {
	Register(&Command{
		Name:     "sticker",
		Category: "Utilities",
		Summary:  "Convert a replied image or short video to a sticker",
		Usage:    "/sticker (reply to an image or video)",
		Examples: []string{"/sticker"},
		Requires: []string{"ffmpeg"},
		Run:      runSticker,
	})
}

func runSticker(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) != 0 {
		return commandCtx.Reply("Reply to an image or short video with /sticker.")
	}
	if commandCtx.MediaQueue == nil {
		return commandCtx.Reply("Sticker conversion is unavailable right now.")
	}
	if err := commandCtx.MediaQueue.QueueSticker(ctx, commandCtx.Chat, commandCtx.Event); err != nil {
		return commandCtx.Reply("Reply to a supported image or video, or try again when the media queue is free.")
	}
	return commandCtx.Reply("Sticker conversion queued.")
}

func init() {
	Register(&Command{
		Name:     "toimg",
		Category: "Utilities",
		Summary:  "Convert a replied sticker to an image",
		Usage:    "/toimg (reply to a sticker)",
		Examples: []string{"/toimg"},
		Requires: []string{"ffmpeg"},
		Run:      runToImage,
	})
}

func runToImage(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) != 0 {
		return commandCtx.Reply("Reply to a sticker with /toimg.")
	}
	if commandCtx.MediaQueue == nil {
		return commandCtx.Reply("Sticker conversion is unavailable right now.")
	}
	if err := commandCtx.MediaQueue.QueueToImage(ctx, commandCtx.Chat, commandCtx.Event); err != nil {
		return commandCtx.Reply("Reply to a supported sticker, or try again when the media queue is free.")
	}
	return commandCtx.Reply("Image conversion queued.")
}

func init() {
	Register(&Command{
		Name:     "save",
		Category: "Utilities",
		Summary:  "Save a replied status to your self-chat",
		Usage:    "/save (reply to a status)",
		Examples: []string{"/save"},
		Run:      runSaveStatus,
	})
}

func runSaveStatus(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) != 0 {
		return commandCtx.Reply("Reply to a status with /save.")
	}
	if commandCtx.MediaQueue == nil || commandCtx.Event == nil {
		return commandCtx.Reply("Status saving is unavailable right now.")
	}
	if err := commandCtx.MediaQueue.QueueSaveStatus(ctx, commandCtx.Event, commandCtx.Messenger.OwnJID()); err != nil {
		return commandCtx.Reply("Reply to a supported status, or try again when the media queue is free.")
	}
	return commandCtx.Reply("Status save queued.")
}
