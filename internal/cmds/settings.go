// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/0xProgress/wagopher/internal/store"
)

func init() {
	Register(&Command{
		Name:     "settings",
		Aliases:  []string{},
		Category: "General",
		Summary:  "View or change bot settings",
		Usage:    "/settings [key] [value]",
		Examples: []string{"/settings", "/settings antidelete private"},
		Run:      runSettings,
	})
}

func runSettings(ctx context.Context, commandCtx *Ctx, args []string) error {
	if commandCtx.Settings == nil {
		return commandCtx.Reply("Settings are unavailable right now.")
	}
	if len(args) == 1 {
		value, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, args[0])
		if err != nil || !ok {
			return commandCtx.Reply("I couldn't find that setting.")
		}
		return commandCtx.Reply(fmt.Sprintf("%s: %s", args[0], value))
	}
	if len(args) > 1 {
		key := args[0]
		value := strings.Join(args[1:], " ")
		if err := store.ValidateSetting(key, value); err != nil {
			return commandCtx.Reply("Invalid setting: " + err.Error())
		}
		if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, key, value); err != nil {
			return commandCtx.Reply("I couldn't save that setting right now.")
		}
		response := "Updated " + key + "."
		if key == "cache_media" && value != "off" {
			retention, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, "cache_ttl_h")
			if err != nil || !ok {
				retention = "48"
			}
			response += fmt.Sprintf(" Media is retained for %s hours, up to 500 MB.", retention)
		}
		return commandCtx.Reply(response)
	}

	settings, err := commandCtx.Settings.AllSettings(ctx, commandCtx.AccountID)
	if err != nil {
		return commandCtx.Reply("I couldn't load settings right now.")
	}
	keys := make([]string, 0, len(settings))
	for key := range settings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var response strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&response, "%s: %s\n", key, settings[key])
	}
	return commandCtx.Reply(strings.TrimSpace(response.String()))
}
