// SPDX-License-Identifier: AGPL-3.0-only

package store

import "strings"

func inScope(settings map[string]string, feature, chatJID string, isGroup bool) bool {
	if feature == "away" {
		return settings["away"] == "on" && (!isGroup || settings["away_groups"] == "on")
	}
	scope := settings[feature]
	switch scope {
	case "all":
		return true
	case "private":
		return !isGroup
	case "groups":
		return isGroup
	case "chats":
		for _, chat := range strings.FieldsFunc(settings[feature+"_chats"], func(r rune) bool {
			return r == ',' || r == '\n'
		}) {
			if strings.TrimSpace(chat) == chatJID {
				return true
			}
		}
	}
	if feature == "cache_media" && scope == "viewonce_only" {
		return true
	}
	return false
}

// InScope applies the shared chat-scope rules for a feature.
func InScope(settings map[string]string, feature, chatJID string, isGroup bool) bool {
	return inScope(settings, feature, chatJID, isGroup)
}
