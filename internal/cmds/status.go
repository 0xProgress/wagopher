// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"time"
)

func init() {
	Register(&Command{
		Name: "status", Category: "Privacy", Summary: "Toggle automatic viewing of WhatsApp statuses",
		Usage: "/status on|off", Examples: []string{"/status on", "/status off"},
		Run: runStatus,
	})
	Register(&Command{
		Name: "ghost", Category: "Privacy", Summary: "Toggle read receipts for your account",
		Usage: "/ghost on|off", Examples: []string{"/ghost on", "/ghost off"},
		Run: runGhost,
	})
}

func runStatus(ctx context.Context, commandCtx *Ctx, args []string) error {
	if commandCtx.Settings == nil || commandCtx.AccountID == "" {
		return commandCtx.Reply("Status settings are unavailable right now.")
	}
	if len(args) == 0 {
		value, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, "status_auto_view")
		if err != nil {
			return commandCtx.Reply("I couldn't load the status setting.")
		}
		if !ok {
			value = "off"
		}
		return commandCtx.Reply("Automatic status viewing is " + value + ". Use /status on or /status off.")
	}
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return commandCtx.Reply("Use /status on or /status off.")
	}
	if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, "status_auto_view", args[0]); err != nil {
		return commandCtx.Reply("I couldn't update the status setting.")
	}
	if args[0] == "on" {
		return commandCtx.Reply("Automatic status viewing is on.")
	}
	return commandCtx.Reply("Automatic status viewing is off.")
}

type readReceiptController interface {
	SetReadReceipts(ctx context.Context, enabled bool) error
}

func runGhost(ctx context.Context, commandCtx *Ctx, args []string) error {
	if commandCtx.Settings == nil || commandCtx.AccountID == "" {
		return commandCtx.Reply("Read-receipt settings are unavailable right now.")
	}
	if len(args) == 0 {
		value, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, "ghost")
		if err != nil {
			return commandCtx.Reply("I couldn't load the read-receipt setting.")
		}
		if !ok {
			value = "off"
		}
		return commandCtx.Reply("Ghost mode is " + value + ". Use /ghost on or /ghost off.")
	}
	if len(args) != 1 || (args[0] != "on" && args[0] != "off") {
		return commandCtx.Reply("Use /ghost on or /ghost off.")
	}
	messenger, ok := commandCtx.Messenger.(readReceiptController)
	if !ok {
		return commandCtx.Reply("Read-receipt controls are unavailable right now.")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := messenger.SetReadReceipts(sendCtx, args[0] == "off"); err != nil {
		return commandCtx.Reply("I couldn't update WhatsApp's read-receipt setting.")
	}
	if err := commandCtx.Settings.SetSetting(ctx, commandCtx.AccountID, "ghost", args[0]); err != nil {
		return commandCtx.Reply("WhatsApp's read-receipt setting changed, but I couldn't save the dashboard setting.")
	}
	if args[0] == "on" {
		return commandCtx.Reply("Ghost mode is on; read receipts are disabled for the account.")
	}
	return commandCtx.Reply("Ghost mode is off; read receipts are enabled for the account.")
}
