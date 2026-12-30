package storage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

const (
	markerName     = ".fractal-storage"
	maxMarkerBytes = 256
)

var errNotThisLocation = errors.New("the directory's " + markerName + " file does not name this location")

// writeMarker puts the ID in dir. The file is made beside the marker and
// renamed over it, so that whatever has that name is replaced and never
// written through.
func writeMarker(dir, id string) (err error) {
	f, err := os.CreateTemp(dir, markerName+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			// Closing again after a close does nothing.
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := f.WriteString(id); err != nil {
		return err
	}
	// Some filesystems refuse to change modes; the marker works without.
	_ = f.Chmod(0o644)
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, markerName))
}

// checkMarker returns nil only if dir's marker is a small regular file holding
// id.
func checkMarker(dir, id string) error {
	f, err := openNoFollow(filepath.Join(dir, markerName))
	if err != nil {
		return errors.Join(errNotThisLocation, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return errors.Join(errNotThisLocation, err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxMarkerBytes {
		return errNotThisLocation
	}
	data, err := io.ReadAll(io.LimitReader(f, maxMarkerBytes+1))
	if err != nil {
		return errors.Join(errNotThisLocation, err)
	}
	if string(data) != id {
		return errNotThisLocation
	}
	return nil
}

// removeMarker removes dir's marker if it is the one of id. Anything else
// under that name is left alone.
func removeMarker(dir, id string) error {
	if checkMarker(dir, id) == nil {
		return os.Remove(filepath.Join(dir, markerName))
	}
	return nil
}

// writeProbe writes and removes a file in dir.
func writeProbe(dir string) error {
	f, err := os.CreateTemp(dir, ".fractal-probe-*")
	if err != nil {
		return err
	}
	_, err = f.Write([]byte("probe"))
	return errors.Join(err, f.Close(), os.Remove(f.Name()))
}

// isFull reports whether a write failed for lack of space, which is a matter of
// capacity and not of health.
func isFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
