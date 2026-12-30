//go:build unix

package fsaccess

import (
	"syscall"

	"golang.org/x/sys/unix"
)

// openNonblock keeps an open from blocking on a FIFO.
const openNonblock = syscall.O_NONBLOCK

// access reports whether the server may read and write path. A directory also
// has to be searchable for either.
func access(path string, isDir bool) (readable, writable bool) {
	var search uint32
	if isDir {
		search = unix.X_OK
	}
	return unix.Access(path, unix.R_OK|search) == nil, unix.Access(path, unix.W_OK|search) == nil
}
