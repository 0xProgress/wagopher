// SPDX-License-Identifier: AGPL-3.0-only

package store

import "testing"

func TestDefaultSettingsOffExceptOwnerOnly(t *testing.T) {
	settings := DefaultSettings()
	for _, key := range []string{"antidelete", "antiedit", "antiviewonce", "cache_media", "away"} {
		if settings[key] != "off" {
			t.Errorf("%s default = %q, want off", key, settings[key])
		}
	}
	if settings["owner_only"] != "on" {
		t.Fatalf("owner_only default = %q, want on", settings["owner_only"])
	}
}

func TestValidateSetting(t *testing.T) {
	tests := []struct {
		key   string
		value string
		valid bool
	}{
		{"antidelete", "private", true},
		{"antidelete", "everyone", false},
		{"antiviewonce_mode", "auto", true},
		{"antiviewonce_mode", "all", false},
		{"cache_media", "viewonce_only", true},
		{"cache_media", "chats", true},
		{"cache_media", "anything", false},
		{"cache_ttl_h", "24", true},
		{"cache_ttl_h", "23", false},
		{"away_cooldown_h", "168", true},
		{"away_cooldown_h", "0", false},
		{"away_schedule", "22:00-07:00", true},
		{"away_schedule", "25:00-07:00", false},
		{"timezone", "Africa/Lagos", true},
		{"timezone", "Not/AZone", false},
		{"prefix", "", false},
		{"owner_only", "off", true},
		{"unknown", "value", false},
	}
	for _, test := range tests {
		t.Run(test.key+"="+test.value, func(t *testing.T) {
			err := ValidateSetting(test.key, test.value)
			if (err == nil) != test.valid {
				t.Fatalf("ValidateSetting(%q, %q) error = %v, valid = %t", test.key, test.value, err, test.valid)
			}
		})
	}
}

func TestInScope(t *testing.T) {
	tests := []struct {
		name    string
		scope   string
		chats   string
		chat    string
		isGroup bool
		want    bool
	}{
		{"off", "off", "", "a@s.whatsapp.net", false, false},
		{"all private", "all", "", "a@s.whatsapp.net", false, true},
		{"all group", "all", "", "g@g.us", true, true},
		{"private accepts private", "private", "", "a@s.whatsapp.net", false, true},
		{"private rejects group", "private", "", "g@g.us", true, false},
		{"groups accepts group", "groups", "", "g@g.us", true, true},
		{"chats matches", "chats", "a@s.whatsapp.net,g@g.us", "g@g.us", true, true},
		{"chats rejects other", "chats", "a@s.whatsapp.net", "g@g.us", true, false},
		{"view once media", "viewonce_only", "", "a@s.whatsapp.net", false, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			settings := map[string]string{
				"antidelete":        test.scope,
				"antidelete_chats":  test.chats,
				"cache_media":       test.scope,
				"cache_media_chats": test.chats,
			}
			feature := "antidelete"
			if test.scope == "viewonce_only" {
				feature = "cache_media"
			}
			if got := InScope(settings, feature, test.chat, test.isGroup); got != test.want {
				t.Fatalf("InScope(%q, %q, %t) = %t, want %t", feature, test.chat, test.isGroup, got, test.want)
			}
		})
	}
}

func TestAwayScope(t *testing.T) {
	tests := []struct {
		name     string
		settings map[string]string
		isGroup  bool
		want     bool
	}{
		{"disabled", map[string]string{"away": "off"}, false, false},
		{"private", map[string]string{"away": "on"}, false, true},
		{"groups disabled", map[string]string{"away": "on", "away_groups": "off"}, true, false},
		{"groups enabled", map[string]string{"away": "on", "away_groups": "on"}, true, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := InScope(test.settings, "away", "chat", test.isGroup); got != test.want {
				t.Fatalf("InScope(away) = %t, want %t", got, test.want)
			}
		})
	}
}
