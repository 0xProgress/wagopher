// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"strings"
)

func init() {
	Register(&Command{
		Name: "dl", Category: "Utilities", Summary: "Download public media links",
		Usage: "/dl <url> [audio]", Examples: []string{"/dl https://example.com/video.mp4", "/dl https://example.com/watch audio"},
		Run: runDownload,
	})
}

func runDownload(ctx context.Context, commandCtx *Ctx, args []string) error {
	if commandCtx.Downloads == nil || len(args) < 1 || len(args) > 2 {
		return commandCtx.Reply("Use /dl <public URL> [audio].")
	}
	audio := false
	if len(args) == 2 {
		if !strings.EqualFold(args[1], "audio") {
			return commandCtx.Reply("Use /dl <public URL> [audio].")
		}
		audio = true
	}
	if err := commandCtx.Downloads.Queue(ctx, commandCtx.Chat, args[0], audio); err != nil {
		return commandCtx.Reply("That link is invalid or the download queue is full.")
	}
	return commandCtx.Reply("Download queued.")
}
