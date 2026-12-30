package catalog

// Scans that nobody asks for (spec section 7.6): at start-up, at intervals, and
// when the filesystem watcher sees a change. A file still being written is left
// until it has stopped growing, so that it is probed once.

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
)

// Automation configures RunAutomation.
type Automation struct {
	// Settle is how long a file has to stay as it is before it counts as
	// written; 0 means 30 s.
	Settle time.Duration
	// Tick is how often scans that are due are looked for; 0 means 30 s.
	Tick time.Duration
	// Fallback is how often a library that cannot be watched is scanned, if the
	// scan interval is longer; 0 means 15 min.
	Fallback time.Duration
	// MaxWatches is the most directories watched, for tests; 0 leaves it to
	// the system.
	MaxWatches int
}

// pendingFile is a path that has changed, and how it looked when last seen.
type pendingFile struct {
	size, mtime int64 // -1 when gone
	since       time.Time
}

// watched is a library as it is being watched.
type watched struct {
	signature string
	dirs      []string
	failed    bool // the system would not watch all of it
}

type automation struct {
	s       *Service
	o       Automation
	watcher *fsnotify.Watcher // nil while nothing is watched
	libs    map[string]*watched
	dirs    map[string]string // watched directory → library
	// attempted is when each library was last scanned by itself.
	attempted map[string]time.Time
}

type autoLibrary struct {
	id          string
	directories []string
	lastScan    time.Time
}

// runningScan is what a scan that is running leaves to others to see.
type runningScan struct {
	defers bool // it leaves, or left, files for later
	again  bool // someone wants a pass that takes everything
	ending bool // it will look no more
}

// deferFiles records files that a scan left because they may still be written.
func (s *Service) deferFiles(libraryID string, files []mediaFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range files {
		s.addPending(libraryID, f.path)
	}
}

// addPending notes a changed path. s.mu is held.
func (s *Service) addPending(libraryID, path string) {
	if s.pending[libraryID] == nil {
		s.pending[libraryID] = map[string]*pendingFile{}
	}
	if s.pending[libraryID][path] == nil {
		s.pending[libraryID][path] = &pendingFile{size: -2}
	}
}

// wakeAutomation has the libraries and settings looked at again.
func (s *Service) wakeAutomation() {
	select {
	case s.automate <- struct{}{}:
	default:
	}
}

func (s *Service) autoLibraries(ctx context.Context) ([]autoLibrary, error) {
	rows, err := s.db.Reader().QueryContext(ctx, "SELECT "+libraryColumns+" FROM libraries l WHERE l.enabled = 1")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []autoLibrary
	for rows.Next() {
		r, err := scanLibrary(rows)
		if err != nil {
			return nil, err
		}
		l := autoLibrary{id: r.out.Id, directories: r.out.Directories}
		if r.out.LastScanTime != nil {
			l.lastScan = r.out.LastScanTime.AsTime()
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RunAutomation scans and watches the libraries as the settings say, until ctx
// ends. Call it after Open.
func (s *Service) RunAutomation(ctx context.Context, o Automation) {
	if o.Settle <= 0 {
		o.Settle = 30 * time.Second
	}
	if o.Tick <= 0 {
		o.Tick = 30 * time.Second
	}
	if o.Fallback <= 0 {
		o.Fallback = 15 * time.Minute
	}
	a := &automation{s: s, o: o, libs: map[string]*watched{}, dirs: map[string]string{}, attempted: map[string]time.Time{}}
	defer a.close()

	if s.settings.Current().GetScanning().GetScanOnStartup() {
		libs, err := s.autoLibraries(ctx)
		if err != nil {
			s.log.Warn("listing the libraries to scan", "error", err)
		}
		for _, l := range libs {
			a.scan(ctx, l.id, nil)
		}
	}

	tick := time.NewTicker(o.Tick)
	defer tick.Stop()
	settle := time.NewTicker(max(o.Settle/4, 10*time.Millisecond))
	defer settle.Stop()
	a.check(ctx)
	for {
		var events <-chan fsnotify.Event
		var failures <-chan error
		if a.watcher != nil {
			events, failures = a.watcher.Events, a.watcher.Errors
		}
		select {
		case <-ctx.Done():
			return
		case <-s.automate:
			a.check(ctx)
		case <-tick.C:
			a.check(ctx)
		case <-settle.C:
			a.settle(ctx)
		case e := <-events:
			a.event(ctx, e)
		case err := <-failures:
			// Events were lost: everything watched has to be looked at.
			s.log.Warn("watching the filesystem", "error", err)
			for id := range a.libs {
				a.scan(ctx, id, nil)
			}
		}
	}
}

// scan starts a scan of a library, leaving for later what may still be being
// written unless it is among settled.
func (a *automation) scan(ctx context.Context, id string, settled map[string]bool) {
	a.attempted[id] = a.s.now()
	if _, err := a.s.startScan(ctx, "", id, a.o.Settle, settled); err != nil && ctx.Err() == nil {
		a.s.log.Warn("starting a scan", "library", id, "error", err)
	}
}

// check brings the watches into line with the libraries and settings, and
// starts the scans that are due.
func (a *automation) check(ctx context.Context) {
	libs, err := a.s.autoLibraries(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.s.log.Warn("listing the libraries to scan", "error", err)
		}
		return
	}
	scanning := a.s.settings.Current().GetScanning()
	a.watch(ctx, libs, scanning)
	a.s.mu.Lock()
	for id := range a.s.pending {
		if !slices.ContainsFunc(libs, func(l autoLibrary) bool { return l.id == id }) {
			delete(a.s.pending, id) // disabled or deleted
		}
	}
	a.s.mu.Unlock()

	for _, l := range libs {
		every := scanning.GetScanInterval().AsDuration()
		if w := a.libs[l.id]; w != nil && w.failed && (every <= 0 || every > a.o.Fallback) {
			every = a.o.Fallback
		}
		if every <= 0 {
			continue
		}
		last := l.lastScan
		if t := a.attempted[l.id]; t.After(last) {
			last = t
		}
		if a.s.now().Sub(last) >= every {
			a.scan(ctx, l.id, nil)
		}
	}
}

func (a *automation) close() {
	if a.watcher != nil {
		_ = a.watcher.Close()
		a.watcher = nil
	}
	a.libs, a.dirs = map[string]*watched{}, map[string]string{}
}

func (a *automation) unwatch(id string) {
	w := a.libs[id]
	if w == nil {
		return
	}
	for _, dir := range w.dirs {
		if a.dirs[dir] == id {
			delete(a.dirs, dir)
			_ = a.watcher.Remove(dir) // already gone with its directory
		}
	}
	delete(a.libs, id)
}

// watch watches the directories of the libraries, if the settings say so.
func (a *automation) watch(ctx context.Context, libs []autoLibrary, scanning *fractalv1.ScanSettings) {
	if !scanning.GetWatchFilesystem() {
		a.close()
		return
	}
	if a.watcher == nil {
		w, err := fsnotify.NewWatcher()
		if err != nil {
			a.s.log.Warn("the filesystem cannot be watched; libraries are scanned instead", "error", err)
			for _, l := range libs {
				a.libs[l.id] = &watched{failed: true}
			}
			return
		}
		a.watcher = w
	}
	have := map[string]bool{}
	for _, l := range libs {
		have[l.id] = true
		signature := strings.Join(l.directories, "\x00") + "\x01" + strings.Join(scanning.GetIgnoredPatterns(), "\x00")
		if w := a.libs[l.id]; w != nil && w.signature == signature {
			continue
		}
		first := a.libs[l.id] == nil
		a.unwatch(l.id)
		w := &watched{signature: signature}
		a.libs[l.id] = w
		skip := compileIgnore(scanning.GetIgnoredPatterns())
		for _, dir := range l.directories {
			a.watchTree(ctx, l.id, w, dir, dir, skip, false)
		}
		// What changed between the last scan and the watch is not seen.
		if !first {
			a.scan(ctx, l.id, nil)
		}
	}
	for id := range a.libs {
		if !have[id] {
			a.unwatch(id)
		}
	}
}

// fail gives up watching a library.
func (a *automation) fail(id string, w *watched, err error) {
	a.s.log.Warn("a library cannot be watched and is scanned at intervals instead", "library", id, "error", err)
	for _, dir := range w.dirs {
		delete(a.dirs, dir)
		_ = a.watcher.Remove(dir)
	}
	w.dirs, w.failed = nil, true
}

// watchTree watches a directory and those below it. With note, the files in it
// count as changed: they may have arrived before the watch did.
func (a *automation) watchTree(ctx context.Context, id string, w *watched, root, dir string, skip ignore, note bool) {
	var visit func(dir string, depth int)
	visit = func(dir string, depth int) {
		if w.failed || depth > maxDepth || ctx.Err() != nil || a.dirs[dir] != "" {
			return
		}
		entries, err := a.s.readDir(ctx, dir)
		if err != nil {
			return // the scan says what is wrong with it
		}
		if a.o.MaxWatches > 0 && len(a.dirs) >= a.o.MaxWatches {
			a.fail(id, w, fsnotify.ErrEventOverflow)
			return
		}
		if err := a.watcher.Add(dir); err != nil {
			a.fail(id, w, err)
			return
		}
		a.dirs[dir] = id
		w.dirs = append(w.dirs, dir)
		for _, e := range entries {
			full := filepath.Join(dir, e.name)
			rel, err := filepath.Rel(root, full)
			if err != nil || skip.match(filepath.ToSlash(rel)) {
				continue
			}
			switch {
			case e.mode.IsDir():
				visit(full, depth+1)
			case note && a.relevant(e.name):
				a.s.mu.Lock()
				a.s.addPending(id, full)
				a.s.mu.Unlock()
			}
		}
	}
	visit(dir, 0)
}

// relevant reports whether a scan looks at a file of this name.
func (a *automation) relevant(name string) bool {
	return isMedia(name) || slices.ContainsFunc(a.s.settings.Current().GetSubtitles().GetSidecarExtensions(), func(ext string) bool {
		return strings.EqualFold(ext, filepath.Ext(name))
	})
}

// event notes what the watcher saw.
func (a *automation) event(ctx context.Context, e fsnotify.Event) {
	if e.Op == fsnotify.Chmod {
		return
	}
	id := a.dirs[filepath.Dir(e.Name)]
	w := a.libs[id]
	if w == nil {
		return
	}
	root := ""
	for _, dir := range w.dirs {
		if (root == "" || len(dir) < len(root)) && fsaccess.Within(dir, e.Name) {
			root = dir
		}
	}
	rel, err := filepath.Rel(root, e.Name)
	skip := compileIgnore(a.s.settings.Current().GetScanning().GetIgnoredPatterns())
	if root == "" || err != nil || skip.match(filepath.ToSlash(rel)) {
		return
	}
	wasDir := a.dirs[e.Name] != ""
	if e.Has(fsnotify.Remove) || e.Has(fsnotify.Rename) {
		// The directory and what was below it are watched under names that are
		// no more.
		for dir := range a.dirs {
			if dir == e.Name || fsaccess.Within(e.Name, dir) {
				delete(a.dirs, dir)
				_ = a.watcher.Remove(dir)
				w.dirs = slices.DeleteFunc(w.dirs, func(d string) bool { return d == dir })
			}
		}
	}
	info, err := os.Lstat(e.Name)
	isDir := err == nil && info.IsDir()
	if isDir && e.Has(fsnotify.Create) {
		a.watchTree(ctx, id, w, root, e.Name, skip, true)
	}
	// Writes to a directory's own entry say nothing; its files speak for
	// themselves.
	if !isDir && !wasDir && !a.relevant(e.Name) && err == nil && info.Mode()&fs.ModeSymlink == 0 {
		return
	}
	a.s.mu.Lock()
	a.s.addPending(id, e.Name)
	a.s.mu.Unlock()
}

// settle scans the libraries that have changed files which have stayed as
// they are. A file still growing waits for a later turn.
func (a *automation) settle(ctx context.Context) {
	a.s.mu.Lock()
	paths := map[string][]string{}
	for id, files := range a.s.pending {
		for path := range files {
			paths[id] = append(paths[id], path)
		}
	}
	a.s.mu.Unlock()

	for id, list := range paths {
		looks := map[string]pendingFile{}
		for _, path := range list {
			seen, err := fsaccess.Do(ctx, a.s.fs.Background(), "settle\x00"+path, path, readDirTimeout,
				func(context.Context) (pendingFile, error) {
					info, err := os.Stat(path)
					switch {
					case errors.Is(err, fs.ErrNotExist):
						return pendingFile{size: -1, mtime: -1}, nil
					case err != nil:
						return pendingFile{}, err
					case info.IsDir():
						return pendingFile{}, nil
					}
					return pendingFile{size: info.Size(), mtime: info.ModTime().UnixNano()}, nil
				})
			if err == nil {
				looks[path] = seen
			}
		}
		now := time.Now()
		settled := map[string]bool{}
		a.s.mu.Lock()
		for path, seen := range looks {
			p := a.s.pending[id][path]
			if p == nil {
				continue
			}
			if p.size != seen.size || p.mtime != seen.mtime {
				p.size, p.mtime, p.since = seen.size, seen.mtime, now
			}
			if now.Sub(p.since) >= a.o.Settle {
				settled[path] = true
			}
		}
		running := a.s.scans[id]
		a.s.mu.Unlock()
		if len(settled) == 0 {
			continue
		}
		// A scan that is running may have passed the change by.
		if running != "" {
			if op, err := a.s.ops.Get(ctx, operation.Scope{All: true}, running); err == nil && !op.Done {
				continue
			}
		}
		a.s.mu.Lock()
		for path := range settled {
			delete(a.s.pending[id], path)
		}
		a.s.mu.Unlock()
		a.scan(ctx, id, settled)
	}
}
