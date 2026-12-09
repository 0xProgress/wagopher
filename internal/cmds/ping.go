// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import "context"

func init() {
	Register(&Command{
		Name:     "ping",
		Aliases:  []string{},
		Category: "General",
		Summary:  "Check that the bot is responding",
		Usage:    "/ping",
		Examples: []string{"/ping"},
		Run: func(ctx context.Context, commandCtx *Ctx, _ []string) error {
			return commandCtx.Reply("pong")
		},
	})
}
