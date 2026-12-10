// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"fmt"
	"strings"
)

func init() {
	Register(&Command{
		Name:     "menu",
		Aliases:  []string{},
		Category: "General",
		Summary:  "List available commands",
		Usage:    "/menu",
		Examples: []string{"/menu"},
		Run: func(ctx context.Context, commandCtx *Ctx, _ []string) error {
			return commandCtx.Reply(formatMenu(commandCtx.Registry, commandCtx.Prefix))
		},
	})
}

func formatMenu(registry *Registry, prefix string) string {
	var menu strings.Builder
	lastCategory := ""
	for _, command := range registry.List() {
		if command.Category != lastCategory {
			if menu.Len() > 0 {
				menu.WriteByte('\n')
			}
			fmt.Fprintf(&menu, "%s\n", command.Category)
			lastCategory = command.Category
		}
		fmt.Fprintf(&menu, "%s%s — %s\n", prefix, command.Name, command.Summary)
	}
	return strings.TrimSpace(menu.String())
}
