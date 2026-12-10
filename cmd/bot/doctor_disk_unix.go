// SPDX-License-Identifier: AGPL-3.0-only
//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func freeDiskBytes(path string) (uint64, error) {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil {
		return 0, fmt.Errorf("inspect filesystem: %w", err)
	}
	return uint64(stats.Bavail) * uint64(stats.Bsize), nil
}
