// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"strings"

	"github.com/0xProgress/wagopher/internal/store"
)

func init() {
	Register(&Command{
		Name:     "away",
		Category: "General",
		Summary:  "Configure away replies",
		Usage:    "/away on|off|set <text>|schedule <HH:MM-HH:MM|off>",
		Examples: []string{"/away on", "/away set I'll reply later", "/away schedule 22:00-07:00"},
		Run:      runAway,
	})
}

func runAway(ctx context.Context, commandCtx *Ctx, args []string) error {
	if commandCtx.Settings == nil {
		return commandCtx.Reply("Settings are unavailable right now.")
	}
	if len(args) == 0 {
		value, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, "away")
		if err != nil || !ok {
			return commandCtx.Reply("I couldn't load the away setting.")
		}
		return commandCtx.Reply("Away replies are " + value + ".")
	}
	switch strings.ToLower(args[0]) {
	case "on", "off":
		if len(args) != 1 {
			return commandCtx.Reply("Use /away on or /away off.")
		}
		if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, "away", strings.ToLower(args[0])); err != nil {
			return commandCtx.Reply("I couldn't update away replies.")
		}
		return commandCtx.Reply("Away replies turned " + strings.ToLower(args[0]) + ".")
	case "set":
		if len(args) < 2 {
			return commandCtx.Reply("Use /away set <message>.")
		}
		message := strings.TrimSpace(strings.Join(args[1:], " "))
		if err := store.ValidateSetting("away_text", message); err != nil {
			return commandCtx.Reply("That away message isn't valid.")
		}
		if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, "away_text", message); err != nil {
			return commandCtx.Reply("I couldn't save the away message.")
		}
		return commandCtx.Reply("Away message updated.")
	case "schedule":
		if len(args) != 2 {
			return commandCtx.Reply("Use /away schedule HH:MM-HH:MM, or /away schedule off.")
		}
		schedule := args[1]
		if strings.EqualFold(schedule, "off") {
			schedule = ""
		}
		if err := store.ValidateSetting("away_schedule", schedule); err != nil {
			return commandCtx.Reply("Use a valid HH:MM-HH:MM schedule.")
		}
		if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, "away_schedule", schedule); err != nil {
			return commandCtx.Reply("I couldn't save the away schedule.")
		}
		if schedule == "" {
			return commandCtx.Reply("Away schedule disabled.")
		}
		return commandCtx.Reply("Away schedule updated.")
	default:
		return commandCtx.Reply("Use /away on, /away off, /away set <message>, or /away schedule <window|off>.")
	}
}
