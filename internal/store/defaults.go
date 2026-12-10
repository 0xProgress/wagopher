// SPDX-License-Identifier: AGPL-3.0-only

package store

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/types"
)

var defaultSettings = map[string]string{
	"prefix":             "/",
	"antidelete":         "off",
	"antiedit":           "off",
	"antiviewonce":       "off",
	"antiviewonce_mode":  "react",
	"cache_media":        "off",
	"cache_ttl_h":        "48",
	"antidelete_chats":   "",
	"antiedit_chats":     "",
	"antiviewonce_chats": "",
	"cache_media_chats":  "",
	"vo_react_emoji":     "👀",
	"away":               "off",
	"away_text":          "I'm away right now…",
	"away_cooldown_h":    "6",
	"away_schedule":      "",
	"away_groups":        "off",
	"timezone":           "Africa/Lagos",
	"owner_only":         "on",
	"status_auto_view":   "off",
	"ghost":              "off",
}

// DefaultSettings returns a copy of the documented fresh-install values.
func DefaultSettings() map[string]string {
	settings := make(map[string]string, len(defaultSettings))
	for key, value := range defaultSettings {
		settings[key] = value
	}
	return settings
}

// IsKnownSetting reports whether key is a supported setting.
func IsKnownSetting(key string) bool {
	_, ok := defaultSettings[key]
	return ok
}

// ValidateSetting checks a setting value before it is persisted.
func ValidateSetting(key, value string) error {
	if len(value) > 65536 {
		return errors.New("setting value is too long")
	}
	switch key {
	case "prefix":
		if value == "" || len([]rune(value)) > 8 || strings.ContainsAny(value, " \t\r\n") {
			return errors.New("prefix must contain between 1 and 8 characters")
		}
	case "antidelete", "antiedit", "antiviewonce":
		if !isOneOf(value, "off", "all", "private", "groups", "chats") {
			return errors.New("scope must be off, all, private, groups, or chats")
		}
	case "antiviewonce_mode":
		if !isOneOf(value, "react", "auto") {
			return errors.New("mode must be react or auto")
		}
	case "cache_media":
		if !isOneOf(value, "off", "viewonce_only", "private", "groups", "all", "chats") {
			return errors.New("cache_media must be off, viewonce_only, private, groups, all, or chats")
		}
	case "away", "away_groups", "owner_only", "status_auto_view", "ghost":
		if value != "on" && value != "off" {
			return errors.New("value must be on or off")
		}
	case "away_cooldown_h":
		hours, err := strconv.Atoi(value)
		if err != nil || hours < 1 || hours > 168 {
			return errors.New("away cooldown must be between 1 and 168 hours")
		}
	case "cache_ttl_h":
		hours, err := strconv.Atoi(value)
		if err != nil || hours < 24 || hours > 168 {
			return errors.New("cache retention must be between 24 and 168 hours")
		}
	case "away_schedule":
		if value != "" && !validSchedule(value) {
			return errors.New("schedule must use HH:MM-HH:MM")
		}
	case "timezone":
		if _, err := time.LoadLocation(value); err != nil {
			return errors.New("timezone must be a valid IANA timezone")
		}
	case "away_text":
		if len([]rune(value)) == 0 || len([]rune(value)) > 1000 {
			return errors.New("away message must contain between 1 and 1000 characters")
		}
	case "vo_react_emoji":
		if value == "" || len([]rune(value)) > 16 {
			return errors.New("reaction emoji must contain between 1 and 16 characters")
		}
	case "antidelete_chats", "antiedit_chats", "antiviewonce_chats", "cache_media_chats":
		if !validChatList(value) {
			return errors.New("chat list contains too many entries or an invalid entry")
		}
	default:
		return fmt.Errorf("unknown setting %q", key)
	}
	return nil
}

func isOneOf(value string, choices ...string) bool {
	for _, choice := range choices {
		if value == choice {
			return true
		}
	}
	return false
}

func validSchedule(value string) bool {
	parts := strings.Split(value, "-")
	if len(parts) != 2 {
		return false
	}
	for _, part := range parts {
		if _, err := time.Parse("15:04", part); err != nil {
			return false
		}
	}
	return true
}

func validChatList(value string) bool {
	entries := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' })
	if len(entries) > 1000 {
		return false
	}
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" || strings.ContainsAny(entry, "\r\t") {
			return false
		}
		if _, err := types.ParseJID(entry); err != nil {
			return false
		}
	}
	return true
}
