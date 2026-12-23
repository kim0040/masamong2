//go:build windows

package fsutil

import (
	"strings"

	"golang.org/x/sys/windows"
)

// FreeBytes is the space available to this process on the volume holding path.
func FreeBytes(path string) (uint64, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var free, total, all uint64
	if err := windows.GetDiskFreeSpaceEx(p, &free, &total, &all); err != nil {
		return 0, err
	}
	return free, nil
}

// SameDisk reports whether a and b lie on one volume (which may be mounted in a folder); true when that
// cannot be told.
func SameDisk(a, b string) bool {
	x, y := volumeOf(a), volumeOf(b)
	return x == "" || y == "" || strings.EqualFold(x, y)
}

func volumeOf(path string) string {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	if windows.GetVolumePathName(p, &buf[0], uint32(len(buf))) != nil {
		return ""
	}
	return windows.UTF16ToString(buf)
}
