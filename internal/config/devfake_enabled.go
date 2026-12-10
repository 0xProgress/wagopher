//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package config

import "flag"

func registerDevFakeFlag(flags *flag.FlagSet, target *bool) {
	flags.BoolVar(target, "dev-fake", false, "run with the development WhatsApp simulator")
}
