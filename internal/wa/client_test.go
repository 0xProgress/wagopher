// SPDX-License-Identifier: AGPL-3.0-only

package wa

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/0xProgress/wagopher/internal/store/sqlite"
)

func TestNewCreatesPrivateStore(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	manager, err := New(context.Background(), dataDir, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	settings, err := sqlite.Open(context.Background(), filepath.Join(dataDir, "whatsapp.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.EnsureDefaults(context.Background(), "owner"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Close(); err != nil {
		t.Fatal(err)
	}
	if err := manager.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("data directory permissions = %o, want 700", info.Mode().Perm())
	}
}
