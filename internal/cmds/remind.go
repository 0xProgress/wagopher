// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"strings"
	"time"
)

func init() {
	Register(&Command{
		Name: "remind", Category: "Utilities", Summary: "Set a reminder in this chat",
		Usage: "/remind <duration> <message>", Examples: []string{"/remind 30m call mum"},
		Run: runRemind,
	})
}

func runRemind(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) < 2 || commandCtx.Reminders == nil || commandCtx.AccountID == "" {
		return commandCtx.Reply("Use /remind <duration> <message>, for example /remind 30m call mum.")
	}
	duration, err := time.ParseDuration(args[0])
	if err != nil || duration < time.Minute || duration > 30*24*time.Hour {
		return commandCtx.Reply("Choose a reminder time between 1m and 30d.")
	}
	message := strings.TrimSpace(strings.Join(args[1:], " "))
	if message == "" || len([]rune(message)) > 500 {
		return commandCtx.Reply("Reminder text must be between 1 and 500 characters.")
	}
	if err := commandCtx.Reminders.CreateReminder(ctx, commandCtx.AccountID, commandCtx.Chat.String(), message, time.Now().Add(duration)); err != nil {
		return commandCtx.Reply("I couldn't save that reminder. You may have reached the pending reminder limit.")
	}
	return commandCtx.Reply("Reminder set for " + time.Now().Add(duration).Local().Format("Mon 15:04 MST") + ".")
}
