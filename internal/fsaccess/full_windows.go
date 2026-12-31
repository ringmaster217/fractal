package fsaccess

import (
	"errors"

	"golang.org/x/sys/windows"
)

// DiskFull reports whether a write failed for lack of space or quota.
func DiskFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) ||
		errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED)
}
