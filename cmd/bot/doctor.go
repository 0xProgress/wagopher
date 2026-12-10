// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/0xProgress/wagopher/internal/config"
	"github.com/0xProgress/wagopher/internal/store/sqlite"
	"github.com/0xProgress/wagopher/internal/tools"
)

func runDoctor(cfg config.Config, buildVersion string) error {
	report, err := doctorReport(context.Background(), cfg, buildVersion)
	fmt.Print(report)
	return err
}

func doctorReport(ctx context.Context, cfg config.Config, buildVersion string) (string, error) {
	var report strings.Builder
	failures := 0
	check := func(name string, err error) {
		if err != nil {
			fmt.Fprintf(&report, "FAIL %-24s %v\n", name, err)
			failures++
			return
		}
		fmt.Fprintf(&report, "OK   %s\n", name)
	}

	fmt.Fprintf(&report, "wagopher doctor (%s, %s/%s)\n", buildVersion, runtime.GOOS, runtime.GOARCH)
	dataDirErr := os.MkdirAll(cfg.DataDir, 0o700)
	check("data directory", dataDirErr)
	if dataDirErr == nil {
		file, createErr := os.CreateTemp(cfg.DataDir, ".doctor-write-*")
		if createErr == nil {
			name := file.Name()
			if closeErr := file.Close(); closeErr != nil {
				createErr = closeErr
			}
			if removeErr := os.Remove(name); createErr == nil {
				createErr = removeErr
			}
		}
		check("data directory writable", createErr)
		if free, freeErr := freeDiskBytes(cfg.DataDir); freeErr != nil {
			fmt.Fprintf(&report, "WARN free disk                unavailable: %v\n", freeErr)
		} else {
			fmt.Fprintf(&report, "OK   free disk                %s\n", humanBytes(free))
		}
	}

	database, dbErr := sqlite.Open(ctx, filepath.Join(cfg.DataDir, "whatsapp.db"))
	if dbErr == nil {
		dbErr = database.Close()
	}
	check("SQLite database", dbErr)

	listener, portErr := net.Listen("tcp", net.JoinHostPort(cfg.Host, fmt.Sprint(cfg.Port)))
	if portErr == nil {
		portErr = listener.Close()
	}
	check("dashboard port", portErr)

	statuses := tools.DetectAll(ctx)
	for _, name := range []string{"ffmpeg", "yt-dlp"} {
		status := statuses[name]
		if status.Available {
			fmt.Fprintf(&report, "OK   %-24s %s (%s)\n", name, status.Version, status.Path)
		} else {
			fmt.Fprintf(&report, "WARN %-24s optional; %s\n", name, status.Reason)
		}
	}
	if failures > 0 {
		return report.String(), errors.New("one or more required doctor checks failed")
	}
	return report.String(), nil
}

func humanBytes(value uint64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	div, exp := uint64(unit), 0
	for n := value / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(value)/float64(div), "KMGTPE"[exp])
}
