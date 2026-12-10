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
			return commandCtx.Reply(formatMenu(commandCtx.Registry, commandCtx.Prefix, commandCtx.AvailableTools))
		},
	})
}

func formatMenu(registry *Registry, prefix string, availability ...map[string]bool) string {
	var menu strings.Builder
	lastCategory := ""
	var available map[string]bool
	if len(availability) > 0 {
		available = availability[0]
	}
	for _, command := range registry.List() {
		if command.Category != lastCategory {
			if menu.Len() > 0 {
				menu.WriteByte('\n')
			}
			fmt.Fprintf(&menu, "%s\n", command.Category)
			lastCategory = command.Category
		}
		fmt.Fprintf(&menu, "%s%s — %s", prefix, command.Name, command.Summary)
		for _, requirement := range command.Requires {
			if available != nil && !available[requirement] {
				fmt.Fprintf(&menu, " (unavailable: %s)", requirement)
				break
			}
		}
		menu.WriteByte('\n')
	}
	return strings.TrimSpace(menu.String())
}
