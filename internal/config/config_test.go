// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != "./data" || cfg.Host != "127.0.0.1" || cfg.Port != 8080 || cfg.LogLevel != "warn" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("host: 0.0.0.0\nport: 8000\ndebug: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAGOPHER_PORT", "8100")
	t.Setenv("WAGOPHER_DEBUG", "true")
	t.Setenv("LOG_LEVEL", "debug")

	cfg, err := Load([]string{"--config", path, "--port", "8200", "--debug=false"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 8200 || cfg.Debug || cfg.LogLevel != "debug" {
		t.Fatalf("CLI values must override environment and YAML: %+v", cfg)
	}
}

func TestLoadRejectsUnknownYAMLField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("unknown_option: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{"--config", path}); err == nil {
		t.Fatal("expected unknown YAML key to be rejected")
	}
}

func TestLoadRejectsInvalidPort(t *testing.T) {
	if _, err := Load([]string{"--port", "70000"}); err == nil {
		t.Fatal("expected invalid port to be rejected")
	}
}

func TestLoadRejectsInvalidEnvironment(t *testing.T) {
	t.Setenv("WAGOPHER_DEBUG", "perhaps")
	if _, err := Load(nil); err == nil {
		t.Fatal("expected invalid debug environment value to be rejected")
	}
}
