//go:build !windows

package fsaccess

import (
	"errors"
	"syscall"
)

// DiskFull reports whether a write failed for lack of space or quota.
func DiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
