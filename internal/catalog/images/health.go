package images

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Checks reports whether the image cache can be written to (spec section 7.11).
// A directory on a mount that hangs fails once ctx ends, and one probe of it at
// a time is left waiting.
func (s *Store) Checks(ctx context.Context) []*fractalv1.HealthCheck {
	check := &fractalv1.HealthCheck{Name: "imageCache", Status: fractalv1.HealthCheck_OK}
	s.checkMu.Lock()
	probe := s.checking
	if probe == nil {
		probe = &cacheProbe{done: make(chan struct{}), dir: s.cacheDir()}
		s.checking = probe
		go func() {
			probe.err = writeTest(probe.dir)
			s.checkMu.Lock()
			s.checking = nil
			s.checkMu.Unlock()
			close(probe.done)
		}()
	}
	s.checkMu.Unlock()
	err := errors.New("the image cache does not answer")
	select {
	case <-probe.done:
		err = probe.err
	case <-ctx.Done():
	}
	if err != nil {
		// No detail: this is read without signing in.
		s.log.WarnContext(ctx, "image cache check failed", "error", err)
		check.Status = fractalv1.HealthCheck_FAILED
	}
	return []*fractalv1.HealthCheck{check}
}

type cacheProbe struct {
	dir  string
	done chan struct{}
	err  error
}

// writeTest writes a file in dir, or if it has yet to be made, in the nearest
// directory above it that exists: asking makes nothing.
func writeTest(dir string) error {
	for {
		_, err := os.Stat(dir)
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(dir) == dir {
			if err != nil {
				return err
			}
			break
		}
		dir = filepath.Dir(dir)
	}
	f, err := os.CreateTemp(dir, ".check-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString("ok")
	return errors.Join(err, f.Close(), os.Remove(f.Name()))
}
