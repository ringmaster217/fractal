package worker

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// sourceCache keeps the sources a remote worker has downloaded, so that each is
// fetched once for all the tasks that read it. One that no task is reading stays
// until another has to be downloaded.
type sourceCache struct {
	dir string
	// fetch downloads url into file, carrying on from what is there if etag
	// still names what the server has.
	fetch func(ctx context.Context, url, file string, etag *string) error

	mu      sync.Mutex
	entries map[string]*cacheEntry // by source ID
}

type cacheEntry struct {
	// turn is taken by the one task that may download the source, and guards
	// ready and etag.
	turn  chan struct{}
	ready bool
	etag  string // of what is in the part file
	file  string
	users int
}

// get returns the file of the source id, downloading it from url if it is not
// there. While one task downloads it the others wait; if that task fails, the
// next carries on with its own URL. done must be called once the file has been
// read.
func (c *sourceCache) get(ctx context.Context, id, ext, url string) (path string, done func(), err error) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]*cacheEntry{}
	}
	e := c.entries[id]
	if e == nil {
		e = &cacheEntry{turn: make(chan struct{}, 1), file: filepath.Join(c.dir, filepath.Base(id+ext))}
		c.entries[id] = e
	}
	e.users++
	c.mu.Unlock()
	release := sync.OnceFunc(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		e.users--
	})

	select {
	case e.turn <- struct{}{}:
		defer func() { <-e.turn }()
	case <-ctx.Done():
		release()
		return "", nil, ctx.Err()
	}
	if e.ready {
		return e.file, release, nil
	}
	c.removeIdle()
	part := e.file + ".part"
	err = c.fetch(ctx, url, part, &e.etag)
	if err == nil {
		err = os.Rename(part, e.file)
	}
	if err != nil {
		release()
		return "", nil, err
	}
	e.ready = true
	return e.file, release, nil
}

// removeIdle removes every source that no task is reading or waiting for, with
// what there is of those not wholly downloaded.
func (c *sourceCache) removeIdle() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, e := range c.entries {
		if e.users > 0 {
			continue
		}
		delete(c.entries, id)
		_ = os.Remove(e.file)
		_ = os.Remove(e.file + ".part")
	}
}

// ids are the sources held, whole or in part.
func (c *sourceCache) ids() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Sorted(maps.Keys(c.entries))
}
