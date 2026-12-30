package worker

import (
	"bytes"
	"sync"
)

// logLimit is how much of the end of a task's log is kept.
const logLimit = 1 << 20

// logBuffer keeps the end of what is written to it.
type logBuffer struct {
	mu      sync.Mutex
	data    []byte
	written int // ever, so that a change can be seen
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.written += len(p)
	b.data = append(b.data, p...)
	if len(b.data) > 2*logLimit {
		b.data = append(b.data[:0], b.tail()...)
	}
	return len(p), nil
}

// tail is the kept part, from the start of a line if it was cut.
func (b *logBuffer) tail() []byte {
	if len(b.data) <= logLimit {
		return b.data
	}
	cut := b.data[len(b.data)-logLimit:]
	if i := bytes.IndexByte(cut, '\n'); i >= 0 {
		cut = cut[i+1:]
	}
	return cut
}

// snapshot returns the log and how much had been written to it.
func (b *logBuffer) snapshot() ([]byte, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.tail()), b.written
}
