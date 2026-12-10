// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package main

import (
	"fmt"
	"syscall"

	"golang.org/x/sys/windows"
)

func freeDiskBytes(path string) (uint64, error) {
	directory, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(directory, &available, &total, &free); err != nil {
		return 0, fmt.Errorf("inspect filesystem: %w", err)
	}
	return available, nil
}
