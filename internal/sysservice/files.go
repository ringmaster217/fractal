package sysservice

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// marker is in a directory that a service was installed with.
const marker = ".fractal-service"

// owner is who a file is given to, where the system has user and group IDs.
type owner struct{ uid, gid int }

// writeFile writes what content holds to path, through a new file that takes its
// place. Install runs with every permission in folders that the service's
// account writes to: a link left there must not lead the writing elsewhere.
func writeFile(path string, content io.Reader, mode fs.FileMode, to *owner) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".fractal-write-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err := io.Copy(f, content); err != nil {
		return err
	}
	// Whatever the umask is. Windows has permissions of another kind.
	if err := f.Chmod(mode); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	if to != nil {
		if err := f.Chown(to.uid, to.gid); err != nil {
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// copyProgram copies the running program from to to, unless it is that file.
func copyProgram(from, to string, give *owner) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	if a, err := source.Stat(); err != nil {
		return err
	} else if b, err := os.Lstat(to); err == nil && os.SameFile(a, b) {
		if give != nil {
			return os.Lchown(to, give.uid, give.gid)
		}
		return nil
	}
	return writeFile(to, source, 0o755, give)
}

// removeProgram removes what install and updates put in dir, and dir if that
// was all it held.
func removeProgram(dir string, out io.Writer) {
	for _, pattern := range []string{"fractal", "fractal.exe", "fractal*.old*", ".fractal-update-*", ".fractal-write-*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			continue
		}
		for _, path := range matches {
			if err := os.Remove(path); err != nil {
				_, _ = fmt.Fprintf(out, "Remove %s yourself: %v\n", path, err)
			}
		}
	}
	_ = os.Remove(dir)
}

// checkDir makes the directory of the service, and refuses one that install
// should not take over: its permissions are replaced. trusted says whether
// whoever owns an existing one may have put things there.
func checkDir(s Setup, trusted func(path string) error) error {
	info, err := os.Lstat(s.Dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(s.Dir), 0o755); err != nil {
			return err
		}
		if err := os.Mkdir(s.Dir, 0o700); err != nil {
			return err
		}
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("%s is not a folder", s.Dir)
	default:
		if err := trusted(s.Dir); err != nil {
			return err
		}
		entries, err := os.ReadDir(s.Dir)
		if err != nil {
			return err
		}
		ours := len(entries) == 0
		for _, e := range entries {
			ours = ours || e.Name() == marker || (s.Role == Server && e.Name() == "fractal.db")
		}
		if !ours {
			return fmt.Errorf("%s holds other files: name an empty folder with --%s", s.Dir, s.Role.DirFlag)
		}
	}
	return writeFile(filepath.Join(s.Dir, marker), strings.NewReader(""), 0o600, nil)
}
