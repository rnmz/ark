//go:build windows

package diskspace

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// Available returns the number of bytes available to the current user on the
// filesystem containing path.
func Available(path string) (uint64, error) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var freeAvailable, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(pathPtr, &freeAvailable, &total, &totalFree); err != nil {
		return 0, fmt.Errorf("GetDiskFreeSpaceEx %q: %w", path, err)
	}
	return freeAvailable, nil
}
