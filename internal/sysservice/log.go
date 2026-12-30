package sysservice

import (
	"os"
	"path/filepath"
	"sync"
)

// LogFile is a log that is moved to <name>.1 when it has grown large, so that a
// service's logs stay bounded.
type LogFile struct {
	path string
	max  int64

	mu   sync.Mutex // guards what follows
	file *os.File   // nil if it could not be opened again
	size int64
}

// OpenLog appends to the log at path, making its directory if needed. It is
// moved aside before it would grow beyond max bytes.
func OpenLog(path string, max int64) (*LogFile, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	l := &LogFile{path: path, max: max}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *LogFile) open() error {
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	l.file, l.size = f, info.Size()
	return nil
}

func (l *LogFile) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil && l.size > 0 && l.size+int64(len(p)) > l.max {
		_ = l.file.Close()
		l.file = nil
		// Windows does not rename a file that a reader holds. Then this one
		// grows by as much again before the next try.
		moved := os.Rename(l.path, l.path+".1") == nil
		if err := l.open(); err != nil {
			return 0, err
		}
		if !moved {
			l.size = 0
		}
	}
	if l.file == nil {
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}

// Close closes the log. A later Write opens it again.
func (l *LogFile) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
