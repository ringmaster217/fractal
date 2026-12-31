//go:build !(linux || darwin || freebsd || dragonfly || windows)

package fsaccess

import "errors"

// DiskUsage is not implemented on this system.
func DiskUsage(string) (total, available int64, err error) {
	return 0, 0, errors.New("disk usage is not supported on this system")
}
