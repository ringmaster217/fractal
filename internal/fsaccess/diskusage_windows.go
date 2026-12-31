package fsaccess

import "golang.org/x/sys/windows"

// DiskUsage returns the size of the volume holding path and how much of it the
// server may still use.
func DiskUsage(path string) (total, available int64, err error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var free, size uint64
	if err := windows.GetDiskFreeSpaceEx(name, &free, &size, nil); err != nil {
		return 0, 0, err
	}
	return int64(size), int64(free), nil //nolint:gosec // No volume is that large.
}
