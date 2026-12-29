//go:build !unix

package fsaccess

import "os"

const openNonblock = 0

// access reports whether the server may read and write path, from its mode.
func access(path string, _ bool) (readable, writable bool) {
	info, err := os.Stat(path)
	if err != nil {
		return false, false
	}
	return true, info.Mode()&0o200 != 0
}
