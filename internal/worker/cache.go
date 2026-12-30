package worker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// sourceCache keeps the sources a remote worker has downloaded, for the other
// tasks of a job. Files nothing is reading are removed, the least recently used
// first, once the whole is over the limit.
type sourceCache struct {
	dir   string
	limit int64
	fetch func(ctx context.Context, url, file string) error

	mu      sync.Mutex
	entries map[string]*cacheEntry
	clock   int
}

type cacheEntry struct {
	fetching sync.Mutex // held while it is downloaded
	ready    bool
	users    int
	size     int64
	used     int
}

// get returns the file of name, downloading it from url if it is not there.
// done must be called once it has been read.
func (c *sourceCache) get(ctx context.Context, name, url string, size int64) (path string, done func(), err error) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]*cacheEntry{}
	}
	e := c.entries[name]
	if e == nil {
		e = &cacheEntry{}
		c.entries[name] = e
	}
	e.users++
	c.mu.Unlock()

	path = filepath.Join(c.dir, filepath.Base(name))
	release := sync.OnceFunc(func() { c.release(name, e) })

	e.fetching.Lock()
	defer e.fetching.Unlock()
	// The source may have been replaced since it was downloaded.
	if e.ready && (size <= 0 || e.size == size) {
		return path, release, nil
	}
	c.evict(size)
	part := path + ".part"
	if err := c.fetch(ctx, url, part); err != nil {
		_ = os.Remove(part)
		release()
		return "", nil, err
	}
	info, err := os.Stat(part)
	if err == nil {
		err = os.Rename(part, path)
	}
	if err != nil {
		release()
		return "", nil, err
	}
	c.mu.Lock()
	e.ready, e.size = true, info.Size()
	c.mu.Unlock()
	return path, release, nil
}

func (c *sourceCache) release(name string, e *cacheEntry) {
	c.mu.Lock()
	e.users--
	c.clock++
	e.used = c.clock
	if e.users == 0 && !e.ready {
		delete(c.entries, name)
	}
	c.mu.Unlock()
	c.evict(0)
}

// evict removes unused files until incoming more bytes fit within the limit.
func (c *sourceCache) evict(incoming int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := incoming
	var idle []string
	for name, e := range c.entries {
		if e.ready {
			total += e.size
			if e.users == 0 {
				idle = append(idle, name)
			}
		}
	}
	slices.SortFunc(idle, func(a, b string) int { return c.entries[a].used - c.entries[b].used })
	for _, name := range idle {
		if total <= c.limit {
			return
		}
		total -= c.entries[name].size
		delete(c.entries, name)
		_ = os.Remove(filepath.Join(c.dir, filepath.Base(name)))
	}
}
