package update

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// Executable is the file of the running program, with links resolved. Ask for
// it as the program starts: once the file has been replaced, the system may name
// the old one.
func Executable() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(path)
}

// tempPattern names the files of a download in the program's directory. Windows
// runs only a file whose name ends in .exe.
func tempPattern() string {
	if runtime.GOOS == "windows" {
		return ".fractal-update-*.exe"
	}
	return ".fractal-update-*"
}

// writable reports whether a file beside binary can be made, and so binary be
// replaced.
func writable(binary string) error {
	f, err := os.CreateTemp(filepath.Dir(binary), ".fractal-write-check-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// probeTimeout is how long a program may take to say what it is.
const probeTimeout = 30 * time.Second

// probe checks that file runs here and is the release version.
func probe(ctx context.Context, file, version string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	var out []byte
	var err error
	for attempt := 1; ; attempt++ {
		out, err = exec.CommandContext(ctx, file, "version").Output()
		// A file just written is "busy" while a process started meanwhile still
		// holds the descriptor it was written through.
		if !errors.Is(err, syscall.ETXTBSY) || attempt == 10 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("running the new program: %w", err)
	}
	if got, want := strings.TrimSpace(string(out)), "fractal "+version; got != want {
		return fmt.Errorf("the new program says it is %q, not %q", got, want)
	}
	return nil
}

// swap puts the program next where current is, keeping current as current.old.
// The running program goes on from the old file.
func swap(current, next string) error {
	old := current + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Windows does not remove a program that is running, as the one that
		// supervises after a restart is.
		old = fmt.Sprintf("%s.old-%d", current, time.Now().UnixNano())
	}
	// Where the system allows it, current is never missing.
	if runtime.GOOS != "windows" && os.Link(current, old) == nil {
		return os.Rename(next, current)
	}
	// Windows renames a running program but does not rename over it.
	if err := os.Rename(current, old); err != nil {
		return err
	}
	if err := os.Rename(next, current); err != nil {
		return errors.Join(err, os.Rename(old, current))
	}
	return nil
}

// cleanOld removes the programs that earlier swaps left under a second name,
// which are the ones that were in use at the time.
func cleanOld(binary string) {
	matches, err := filepath.Glob(binary + ".old-*")
	if err != nil {
		return
	}
	for _, path := range matches {
		_ = os.Remove(path)
	}
}
