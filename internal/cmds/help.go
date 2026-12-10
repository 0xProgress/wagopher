// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"fmt"
	"strings"
)

func init() {
	Register(&Command{
		Name:     "help",
		Aliases:  []string{},
		Category: "General",
		Summary:  "Show command usage",
		Usage:    "/help <command>",
		Examples: []string{"/help ping"},
		Run: func(ctx context.Context, commandCtx *Ctx, args []string) error {
			if len(args) == 0 {
				return commandCtx.Reply(fmt.Sprintf("Usage: %shelp <command>", commandCtx.Prefix))
			}
			command, ok := commandCtx.Registry.Lookup(args[0])
			if !ok {
				return commandCtx.Reply("I couldn't find that command.")
			}
			var help strings.Builder
			fmt.Fprintf(&help, "%s — %s\nUsage: %s", command.Name, command.Summary, strings.Replace(command.Usage, "/", commandCtx.Prefix, 1))
			if len(command.Aliases) > 0 {
				fmt.Fprintf(&help, "\nAliases: %s", strings.Join(command.Aliases, ", "))
			}
			for _, example := range command.Examples {
				fmt.Fprintf(&help, "\nExample: %s", strings.Replace(example, "/", commandCtx.Prefix, 1))
			}
			return commandCtx.Reply(help.String())
		},
	})
}
