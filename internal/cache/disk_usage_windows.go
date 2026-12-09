// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package cache

import (
	"errors"
	"math"
	"syscall"

	"golang.org/x/sys/windows"
)

func diskUsage(path string) (float64, error) {
	directory, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free, total, available uint64
	if err := windows.GetDiskFreeSpaceEx(directory, &available, &total, &free); err != nil {
		return 0, err
	}
	if total == 0 {
		return 0, errors.New("filesystem reports no capacity")
	}
	return math.Min(1, math.Max(0, float64(total-free)/float64(total))), nil
}
