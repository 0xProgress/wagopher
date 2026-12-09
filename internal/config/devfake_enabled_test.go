//go:build devfake

// SPDX-License-Identifier: AGPL-3.0-only

package config

import "testing"

func TestDevFakeFlagIsAvailableWithBuildTag(t *testing.T) {
	cfg, err := Load([]string{"--dev-fake"})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DevFake {
		t.Fatal("expected --dev-fake to enable fake mode")
	}
}
