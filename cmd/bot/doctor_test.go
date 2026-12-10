// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xProgress/wagopher/internal/config"
)

func TestDoctorReportChecksDataAndDatabase(t *testing.T) {
	cfg := config.Defaults()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.Host = "127.0.0.1"
	cfg.Port = 0

	report, err := doctorReport(context.Background(), cfg, "test")
	if err != nil {
		t.Fatalf("doctor report returned an error: %v\n%s", err, report)
	}
	for _, expected := range []string{
		"wagopher doctor (test,",
		"OK   data directory",
		"OK   data directory writable",
		"OK   SQLite database",
		"OK   dashboard port",
		"free disk",
	} {
		if !strings.Contains(report, expected) {
			t.Errorf("doctor report missing %q:\n%s", expected, report)
		}
	}
}
