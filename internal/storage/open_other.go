//go:build !unix

package storage

import (
	"errors"
	"os"
)

// openNoFollow opens path for reading if it is a regular file and not a
// symlink.
func openNoFollow(path string) (*os.File, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	refused := errors.New("not a regular file")
	if !before.Mode().IsRegular() {
		return nil, refused
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	// It may have been swapped in between.
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, errors.Join(refused, err)
	}
	return f, nil
}
