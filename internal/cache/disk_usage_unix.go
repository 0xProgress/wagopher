// SPDX-License-Identifier: AGPL-3.0-only
//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package cache

import (
	"errors"
	"math"

	"golang.org/x/sys/unix"
)

func diskUsage(path string) (float64, error) {
	var stats unix.Statfs_t
	if err := unix.Statfs(path, &stats); err != nil {
		return 0, err
	}
	if stats.Blocks == 0 {
		return 0, errors.New("filesystem reports no blocks")
	}
	used := stats.Blocks - stats.Bfree
	return math.Min(1, math.Max(0, float64(used)/float64(stats.Blocks))), nil
}
