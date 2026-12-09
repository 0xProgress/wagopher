// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"errors"
	"strings"
	"time"
)

var commonTimezones = map[string]string{
	"lagos":       "Africa/Lagos",
	"london":      "Europe/London",
	"new york":    "America/New_York",
	"los angeles": "America/Los_Angeles",
	"tokyo":       "Asia/Tokyo",
	"nairobi":     "Africa/Nairobi",
	"accra":       "Africa/Accra",
	"dubai":       "Asia/Dubai",
	"sydney":      "Australia/Sydney",
}

func init() {
	Register(&Command{
		Name:     "time",
		Category: "Utilities",
		Summary:  "Show the time in a city or timezone",
		Usage:    "/time [city|timezone]",
		Examples: []string{"/time", "/time Lagos", "/time Europe/Paris"},
		Run:      runTime,
	})
}

func runTime(ctx context.Context, commandCtx *Ctx, args []string) error {
	if len(args) > 3 {
		return commandCtx.Reply("Use /time [city or timezone].")
	}
	query := strings.TrimSpace(strings.Join(args, " "))
	defaultTimezone := "UTC"
	if commandCtx.Settings != nil {
		value, ok, err := commandCtx.Settings.GetSetting(ctx, commandCtx.AccountID, "timezone")
		if err != nil {
			return commandCtx.Reply("I couldn't load your timezone setting.")
		}
		if ok && value != "" {
			defaultTimezone = value
		}
	}
	location, err := resolveTimeLocation(query, defaultTimezone)
	if err != nil {
		return commandCtx.Reply("I couldn't find that city or timezone.")
	}
	now := time.Now().In(location)
	return commandCtx.Reply(now.Format("Mon, 02 Jan 2006 15:04 MST"))
}

func resolveTimeLocation(query, defaultTimezone string) (*time.Location, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		query = defaultTimezone
	}
	if timezone, ok := commonTimezones[strings.ToLower(query)]; ok {
		query = timezone
	}
	location, err := time.LoadLocation(query)
	if err != nil {
		return nil, errors.New("unknown timezone")
	}
	return location, nil
}
