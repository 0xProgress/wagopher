//go:build !devfake

// SPDX-License-Identifier: AGPL-3.0-only

package config

import "flag"

func registerDevFakeFlag(*flag.FlagSet, *bool) {}
