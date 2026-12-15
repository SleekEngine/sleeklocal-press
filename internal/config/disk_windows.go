//go:build windows

package config

import (
	"fmt"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// DiskFreeBytes returns available bytes for the current user on the volume containing path.
func DiskFreeBytes(path string) (uint64, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var freeBytesAvailable, totalBytes, totalFreeBytes uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeBytesAvailable, &totalBytes, &totalFreeBytes); err != nil {
		return 0, err
	}
	return freeBytesAvailable, nil
}

// WarnIfOnCDrive returns a human-readable warning if home sits on C: while another drive has more free space.
func WarnIfOnCDrive(home string) string {
	vol := strings.ToUpper(filepath.VolumeName(home))
	if vol != "C:" {
		return ""
	}
	cFree, err := DiskFreeBytes(`C:\`)
	if err != nil {
		return ""
	}
	bestDrive := ""
	bestFree := cFree
	for ch := 'D'; ch <= 'Z'; ch++ {
		root := fmt.Sprintf("%c:\\", ch)
		rootPtr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			continue
		}
		if windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED {
			continue
		}
		free, err := DiskFreeBytes(root)
		if err == nil && free > bestFree {
			bestFree = free
			bestDrive = fmt.Sprintf("%c:", ch)
		}
	}
	if bestDrive != "" {
		return fmt.Sprintf("SLPRESS_HOME is on C: (%.2f GB free), while %s has %.2f GB free. Consider `slpress init --home %s\\SleekLocal-Press-Data` to keep C: clean.",
			float64(cFree)/(1024*1024*1024), bestDrive, float64(bestFree)/(1024*1024*1024), bestDrive)
	}
	return ""
}
