// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"errors"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type profilePictureMessenger interface {
	SendProfilePicture(ctx context.Context, chat, target types.JID) (bool, error)
}

func init() {
	Register(&Command{
		Name:     "getpp",
		Category: "Utilities",
		Summary:  "Get a contact or chat profile picture",
		Usage:    "/getpp [number]",
		Examples: []string{"/getpp", "/getpp +234 807 123 4567"},
		Run:      runGetPP,
	})
}

func runGetPP(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) > 1 {
		return commandCtx.Reply("Use /getpp [phone number].")
	}
	target := commandCtx.Chat
	if len(args) == 1 {
		number, err := normalizePhoneNumber(args[0], commandCtx.CountryCode)
		if err != nil {
			return commandCtx.Reply("Enter a valid phone number in international format.")
		}
		target = types.NewJID(number, types.DefaultUserServer)
	}
	messenger, ok := commandCtx.Messenger.(profilePictureMessenger)
	if !ok {
		return commandCtx.Reply("Profile-picture lookup is unavailable right now.")
	}
	sendCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	found, err := messenger.SendProfilePicture(sendCtx, commandCtx.Chat, target)
	if err != nil {
		return commandCtx.Reply("I couldn't fetch that profile picture right now.")
	}
	if !found {
		return commandCtx.Reply("Profile picture is private or not set.")
	}
	return nil
}

func normalizePhoneNumber(value, countryCode string) (string, error) {
	if len(value) == 0 || len(value) > 64 {
		return "", errors.New("phone number length is invalid")
	}
	var digits strings.Builder
	digits.Grow(len(value))
	for _, char := range value {
		if char >= '0' && char <= '9' {
			digits.WriteRune(char)
		}
	}
	number := digits.String()
	if strings.HasPrefix(number, "00") {
		number = strings.TrimPrefix(number, "00")
	}
	if strings.HasPrefix(number, "0") {
		countryCode = digitsOnly(countryCode)
		if countryCode == "" || strings.HasPrefix(countryCode, "0") || len(countryCode) > 3 {
			return "", errors.New("default country code is unavailable")
		}
		number = countryCode + strings.TrimPrefix(number, "0")
	}
	if len(number) < 6 || len(number) > 15 || number[0] == '0' {
		return "", errors.New("phone number length is invalid")
	}
	return number, nil
}

// NormalizePhoneNumber uses the utility command's canonical international number parsing.
func NormalizePhoneNumber(value, countryCode string) (string, error) {
	return normalizePhoneNumber(value, countryCode)
}

func digitsOnly(value string) string {
	var digits strings.Builder
	for _, char := range value {
		if char >= '0' && char <= '9' {
			digits.WriteRune(char)
		}
	}
	return digits.String()
}
