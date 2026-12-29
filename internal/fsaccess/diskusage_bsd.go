//go:build darwin || freebsd || dragonfly

package fsaccess

import "golang.org/x/sys/unix"

// DiskUsage returns the size of the filesystem holding path and how much of it
// the server can still use.
func DiskUsage(path string) (total, available int64, err error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	return bytesOf(st.Blocks, st.Bsize), bytesOf(st.Bavail, st.Bsize), nil
}
