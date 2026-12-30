package catalog

// The library scan.
//
// A scan walks every directory of a library before it changes anything. It
// fails, and changes nothing, if a directory cannot be read, or holds no media
// although the catalog has items under it: an unmounted drive must not empty
// the library. Otherwise the items whose files are gone are hidden, those
// whose files are back are restored, and the new and changed files are probed.
// A new file of the same movie or episode as a hidden item takes that item's
// ID.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/store"
)

// probers is how many files are probed at once.
const probers = 4

// The kinds of item.
const (
	kindMovie   = 1
	kindEpisode = 2
)

type scanOp = operation.Op[*fractalv1.ScanLibraryMetadata]

// ScanLibrary starts a scan of a library and returns its operation. A library
// that is being scanned already answers with that scan.
func (s *Service) ScanLibrary(ctx context.Context, owner, id string) (*fractalv1.Operation, error) {
	return s.startScan(ctx, owner, id, 0, nil)
}

// startScan starts a scan, which with a settle leaves for later the files
// written more recently than that and not among settled.
func (s *Service) startScan(ctx context.Context, owner, id string, settle time.Duration, settled map[string]bool,
) (*fractalv1.Operation, error) {
	lib, err := readLibrary(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	if !lib.out.Enabled {
		return nil, apierr.FailedPrecondition("the library is disabled")
	}
	s.mu.Lock()
	for {
		prev := s.scans[id]
		if prev == "" {
			break
		}
		op, err := s.ops.Get(ctx, operation.Scope{All: true}, prev)
		if err != nil || op.Done {
			break
		}
		// A scan asked for takes everything: one that leaves files for later
		// goes round again, or is waited for if it has finished looking.
		if r := s.running[id]; settle == 0 && r != nil && r.defers {
			if !r.ending {
				r.again = true
			} else {
				s.mu.Unlock()
				if err := s.ops.Wait(ctx, prev); err != nil {
					return nil, internal(err)
				}
				s.mu.Lock()
				continue
			}
		}
		s.mu.Unlock()
		return op, nil
	}
	defer s.mu.Unlock()
	s.running[id] = &runningScan{defers: settle > 0}
	op, err := operation.Start(ctx, s.ops, owner, &fractalv1.ScanLibraryMetadata{LibraryId: id},
		func(ctx context.Context, op *scanOp) (*fractalv1.ScanLibraryMetadata, error) {
			return s.runScan(ctx, id, op, settle, settled)
		})
	if err != nil {
		return nil, err
	}
	s.scans[id] = op.Id
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE libraries SET last_scan_operation_id = ? WHERE id = ?", op.Id, id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return op, nil
}

func (s *Service) setScanState(ctx context.Context, id string, state fractalv1.Library_ScanState, failure *statuspb.Status) error {
	var blob []byte
	if failure != nil {
		var err error
		if blob, err = proto.Marshal(failure); err != nil {
			return err
		}
	}
	// A scan that was cancelled has still to record that it stopped.
	ctx = context.WithoutCancel(ctx)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		query := "UPDATE libraries SET scan_state = ?, last_scan_error = ? WHERE id = ?"
		args := []any{int32(state), blob, id}
		if state == fractalv1.Library_IDLE {
			query = "UPDATE libraries SET scan_state = ?, last_scan_error = ?, last_scan_time = ? WHERE id = ?"
			args = []any{int32(state), blob, s.now().UnixMicro(), id}
		}
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	})
	if err == nil {
		s.refreshLibrary(ctx, id)
	}
	return err
}

func (s *Service) runScan(ctx context.Context, id string, op *scanOp, settle time.Duration, settled map[string]bool,
) (*fractalv1.ScanLibraryMetadata, error) {
	if err := s.setScanState(ctx, id, fractalv1.Library_SCANNING, nil); err != nil {
		return nil, err
	}
	var err error
	for {
		var deferred int
		deferred, err = s.scan(ctx, id, op, settle, settled)
		s.mu.Lock()
		r := s.running[id]
		if err == nil && r.again {
			r.again, r.defers = false, false
			s.mu.Unlock()
			settle, settled = 0, nil
			op.Update(func(m *fractalv1.ScanLibraryMetadata) {
				m.FilesProcessed, m.ExtractionVideosTotal, m.ExtractionVideosProcessed = 0, 0, 0
			})
			continue
		}
		r.ending, r.defers = true, deferred > 0 || (err != nil && r.defers)
		s.mu.Unlock()
		break
	}
	s.KickMetadata()
	state, failure := fractalv1.Library_IDLE, (*statuspb.Status)(nil)
	switch {
	case ctx.Err() != nil:
		// Cancelled: nothing is wrong with the library, and it was not scanned.
		state = fractalv1.Library_FAILED
		failure = &statuspb.Status{Code: int32(apierr.From(ctx.Err()).Code), Message: "the scan was stopped before it finished"}
	case err != nil:
		e := apierr.From(err)
		state, failure = fractalv1.Library_FAILED, &statuspb.Status{Code: int32(e.Code), Message: e.Message}
		s.log.Warn("scan failed", "library", id, "error", err)
	}
	if serr := s.setScanState(ctx, id, state, failure); serr != nil {
		s.log.Error("recording the end of a scan", "library", id, "error", serr)
	}
	if err != nil {
		return nil, err
	}
	return op.Metadata(), nil
}

type existingItem struct {
	id          string
	kind        int
	size, mtime int64
	missing     bool
}

type scanState struct {
	service *Service
	library *fractalv1.Library
	op      *scanOp
	items   []string // added or changed by this scan
}

// progress changes the counters and tells subscribers.
func (st *scanState) progress(change func(m *fractalv1.ScanLibraryMetadata)) {
	st.op.Update(change)
	id := st.library.Id
	st.service.events.Publish(events.Event{
		Topics: []string{events.LibraryTopic(id), events.TopicLibraries}, Type: fractalv1.Event_SCAN_PROGRESS,
		ResourceType: "Library", ResourceID: id, LibraryID: id, Payload: st.op.Metadata(),
	})
}

func unreadableError(dir string, cause error) error {
	e := apierr.FailedPrecondition("the directory " + strconv.Quote(dir) + " cannot be read; nothing was changed")
	e.Cause = cause
	return e
}

// scan walks and applies a library once, and returns how many files it left
// for later.
func (s *Service) scan(ctx context.Context, id string, op *scanOp, settle time.Duration, settled map[string]bool,
) (deferred int, err error) {
	lib, err := readLibrary(ctx, s.db.Reader(), id)
	if err != nil {
		return 0, err
	}
	st := &scanState{service: s, library: lib.out, op: op}
	skip := compileIgnore(s.settings.Current().GetScanning().GetIgnoredPatterns())

	existing, err := s.existingItems(ctx, id)
	if err != nil {
		return 0, err
	}
	var files []mediaFile
	var sidecars []ScannedFile
	var unreadable []string
	beside := s.settings.Current().GetSubtitles().GetSidecarExtensions()
	found := map[string]bool{}
	for _, dir := range lib.out.Directories {
		real, err := s.fs.Canonical(ctx, "library.directories", dir)
		if err != nil {
			return 0, unreadableError(dir, err)
		}
		result, err := s.walk(ctx, dir, real, skip, beside)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			return 0, unreadableError(dir, err)
		}
		if len(result.files) == 0 {
			for path, item := range existing {
				if !item.missing && fsaccess.Within(dir, path) {
					return 0, apierr.FailedPrecondition("the directory " + strconv.Quote(dir) +
						" holds no media although the library has items in it; is its drive mounted? Nothing was changed")
				}
			}
		}
		unreadable = append(unreadable, result.unreadable...)
		sidecars = append(sidecars, result.sidecars...)
		for _, f := range result.files {
			if !found[f.path] {
				found[f.path] = true
				files = append(files, f)
			}
		}
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.FilesDiscovered = int32(len(files)) })
	}

	// Gone files first, so that a renamed file finds its item hidden.
	var gone, back []string
	lost := map[string]existingItem{} // by the path it had
	for path, item := range existing {
		if found[path] {
			continue
		}
		if !slices.ContainsFunc(unreadable, func(dir string) bool { return fsaccess.Within(dir, path) }) {
			lost[path] = item
		}
	}
	var toProbe []mediaFile
	failed, err := s.unreadableFiles(ctx, id)
	if err != nil {
		return 0, err
	}
	var writing []mediaFile
	for _, f := range files {
		item, known := existing[f.path]
		unchanged := known && item.size == f.size && item.mtime == f.mtime
		switch {
		case unchanged && item.missing:
			back = append(back, item.id)
		case unchanged, failed[f.path] == fileVersion{f.size, f.mtime}:
		default:
			moved := false
			if !known {
				// However new, a file just like a lost one is complete.
				if moved, err = s.move(ctx, st, f, lost); err != nil {
					return 0, err
				}
			}
			if moved {
				break
			}
			if settle > 0 && !settled[f.path] && time.Since(time.UnixMicro(f.mtime)) < settle {
				writing = append(writing, f)
			} else {
				toProbe = append(toProbe, f)
			}
			continue
		}
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.FilesProcessed++ })
	}
	s.deferFiles(id, writing)
	for _, item := range lost {
		if !item.missing {
			gone = append(gone, item.id)
		}
	}
	if err := s.setMissing(ctx, gone, true); err != nil {
		return 0, err
	}
	for _, itemID := range gone {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.ItemsRemoved++ })
		s.itemRemoved(ctx, id, itemID)
	}
	if err := s.setMissing(ctx, back, false); err != nil {
		return 0, err
	}
	for _, itemID := range back {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.ItemsAdded++ })
		s.itemAdded(ctx, id, itemID)
	}
	if err := s.probeAll(ctx, st, toProbe, existing); err != nil {
		return 0, err
	}
	scanned := Scanned{LibraryID: id, Sidecars: sidecars, Items: st.items, Count: func(imported, extracted int) {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) {
			m.SubtitlesImported += int32(imported)
			m.SubtitlesExtracted += int32(extracted)
		})
	}, Extracting: func(done, total int) {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) {
			m.ExtractionVideosProcessed, m.ExtractionVideosTotal = int32(done), int32(total)
		})
	}}
	// The titles are in the catalog, and what the hooks do can take hours.
	s.KickMetadata()
	for _, hook := range s.scanned {
		if err := hook(ctx, scanned); err != nil {
			return 0, err
		}
	}
	return len(writing), nil
}

// ScannedFile is a file a scan saw.
type ScannedFile struct {
	Path        string
	Size, Mtime int64 // Mtime in Unix microseconds
}

// Scanned is what a scan found, for the hooks of OnScanned.
type Scanned struct {
	LibraryID string
	// Sidecars are the files with an extension of
	// SubtitleSettings.sidecar_extensions.
	Sidecars []ScannedFile
	// Items are those added or whose files changed.
	Items []string
	// Count adds to the scan's counters of subtitles.
	Count func(imported, extracted int)
	// Extracting reports how many of the videos to be read for their embedded
	// subtitles are done.
	Extracting func(done, total int)
}

// ScannedFunc is told of a scan whose items are in the catalog.
type ScannedFunc func(ctx context.Context, scan Scanned) error

// OnScanned registers fn to run at the end of each scan. Call it before the
// service is used.
func (s *Service) OnScanned(fn ScannedFunc) { s.scanned = append(s.scanned, fn) }

type probed struct {
	file   mediaFile
	result *media.Result
	err    error
}

func (s *Service) probeAll(ctx context.Context, st *scanState, files []mediaFile, existing map[string]existingItem) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan mediaFile)
	results := make(chan probed)
	var wg sync.WaitGroup
	for range probers {
		wg.Go(func() {
			for f := range jobs {
				r, err := s.probe(ctx, f.path)
				select {
				case results <- probed{f, r, err}:
				case <-ctx.Done():
					return
				}
			}
		})
	}
	wg.Go(func() {
		defer close(jobs)
		for _, f := range files {
			if st.library.ContentType == fractalv1.Library_TV_SHOWS {
				if _, ok := ParseEpisode(f.rel); !ok {
					s.log.Info("scanning: no episode in the name", "library", st.library.Id, "path", f.path)
					st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.FilesProcessed++ })
					continue
				}
			}
			select {
			case jobs <- f:
			case <-ctx.Done():
				return
			}
		}
	})
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	var failure error
	for {
		select {
		case p := <-results:
			if failure == nil {
				if err := s.apply(ctx, st, p, existing); err != nil {
					failure = err
					cancel()
				}
			}
		case <-done:
			if failure != nil {
				return failure
			}
			return context.Cause(ctx)
		}
	}
}

// apply puts what a probe found into the catalog.
func (s *Service) apply(ctx context.Context, st *scanState, p probed, existing map[string]existingItem) error {
	f, libraryID := p.file, st.library.Id
	defer st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.FilesProcessed++ })
	if p.err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(p.err, media.ErrNotMedia) {
			// ffprobe itself is missing or broken: every file would fail.
			e := apierr.FailedPrecondition("media files cannot be probed: is ffprobe installed?")
			e.Cause = p.err
			return e
		}
		s.log.Warn("scanning: a file cannot be read", "library", libraryID, "path", f.path, "error", p.err)
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO unreadable_files (library_id, file_path, file_size, file_mtime) VALUES (?, ?, ?, ?)
				ON CONFLICT (library_id, file_path) DO UPDATE SET file_size = excluded.file_size, file_mtime = excluded.file_mtime`,
				libraryID, f.path, f.size, f.mtime)
			return err
		})
	}

	source := p.result.Source
	source.ProbeTime = timestamppb.New(s.now())
	encoded, err := protojson.Marshal(source)
	if err != nil {
		return err
	}
	row := itemRow{
		libraryID: libraryID, path: f.path, size: f.size, mtime: f.mtime,
		source: string(encoded), duration: source.Duration.AsDuration().Microseconds(), now: s.now().UnixMicro(),
	}
	var itemID string
	added := false
	var after func(context.Context)
	err = s.db.Write(ctx, func(tx *sql.Tx) (err error) {
		if _, err := tx.ExecContext(ctx, "DELETE FROM unreadable_files WHERE library_id = ? AND file_path = ?", libraryID, f.path); err != nil {
			return err
		}
		// What follows is told of the item however it was found.
		defer func() {
			if err == nil && itemID != "" {
				after, err = tell(ctx, tx, s.changed, []string{itemID})
			}
		}()
		if item, ok := existing[f.path]; ok {
			itemID, added = item.id, item.missing
			return updateItem(ctx, tx, item.id, row)
		}
		if st.library.ContentType == fractalv1.Library_MOVIES {
			itemID, err = addMovie(ctx, tx, row, ParseMovie(f.rel))
		} else {
			name, ok := ParseEpisode(f.rel)
			if !ok {
				return fmt.Errorf("no episode in %q", f.rel)
			}
			itemID, err = addEpisode(ctx, tx, row, name)
		}
		added = true
		return err
	})
	if err != nil {
		if store.IsForeignKeyViolation(err) {
			return apierr.Aborted("the library was deleted")
		}
		return err
	}
	if after != nil {
		after(ctx)
	}
	st.items = append(st.items, itemID)
	if added {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.ItemsAdded++ })
		s.itemAdded(ctx, libraryID, itemID)
	} else {
		st.progress(func(m *fractalv1.ScanLibraryMetadata) { m.ItemsUpdated++ })
		s.itemUpdated(ctx, libraryID, itemID)
	}
	return nil
}

func (s *Service) existingItems(ctx context.Context, libraryID string) (map[string]existingItem, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT id, kind, file_path, file_size, file_mtime, missing_since IS NOT NULL FROM items WHERE library_id = ?", libraryID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]existingItem{}
	for rows.Next() {
		var item existingItem
		var path string
		if err := rows.Scan(&item.id, &item.kind, &path, &item.size, &item.mtime, &item.missing); err != nil {
			return nil, err
		}
		out[path] = item
	}
	return out, rows.Err()
}

type fileVersion struct{ size, mtime int64 }

func (s *Service) unreadableFiles(ctx context.Context, libraryID string) (map[string]fileVersion, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT file_path, file_size, file_mtime FROM unreadable_files WHERE library_id = ?", libraryID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]fileVersion{}
	for rows.Next() {
		var path string
		var v fileVersion
		if err := rows.Scan(&path, &v.size, &v.mtime); err != nil {
			return nil, err
		}
		out[path] = v
	}
	return out, rows.Err()
}

// setMissing hides items, or shows them again.
func (s *Service) setMissing(ctx context.Context, ids []string, missing bool) error {
	if len(ids) == 0 {
		return nil
	}
	now := s.now().UnixMicro()
	var since any
	hooks := s.changed
	if missing {
		since, hooks = now, s.missing
	}
	var after func(context.Context)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, "UPDATE items SET missing_since = ?, revision = revision + 1, update_time = ? WHERE id = ?",
				since, now, id); err != nil {
				return err
			}
		}
		var err error
		after, err = tell(ctx, tx, hooks, ids)
		return err
	})
	if err == nil {
		after(ctx)
	}
	return err
}

// move gives a new file the item of a lost one that it is: a file that was
// renamed or moved keeps its size and time, and with them its watch history and
// all else. It takes the item out of lost.
func (s *Service) move(ctx context.Context, st *scanState, f mediaFile, lost map[string]existingItem) (bool, error) {
	var from []string
	for path, item := range lost {
		if item.size == f.size && item.mtime == f.mtime {
			from = append(from, path)
		}
	}
	if len(from) > 1 {
		// Among several alike, only one of the same name can be told apart.
		from = slices.DeleteFunc(from, func(path string) bool { return filepath.Base(path) != filepath.Base(f.path) })
	}
	if len(from) != 1 {
		return false, nil
	}
	item := lost[from[0]]
	var name MovieName
	if st.library.ContentType == fractalv1.Library_MOVIES {
		name = ParseMovie(f.rel)
	} else {
		// A file renamed to another episode is that one.
		parsed, ok := ParseEpisode(f.rel)
		if !ok {
			return false, nil
		}
		var season, episode int
		err := s.db.Reader().QueryRowContext(ctx, "SELECT season_number, episode_number FROM episodes WHERE id = ?", item.id).
			Scan(&season, &episode)
		if err != nil || season != parsed.Season || episode != parsed.Episode {
			return false, err
		}
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var encoded string
		if err := tx.QueryRowContext(ctx, "SELECT source FROM items WHERE id = ?", item.id).Scan(&encoded); err != nil {
			return err
		}
		source := &fractalv1.MediaSource{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(encoded), source); err != nil {
			return err
		}
		source.FilePath = f.path
		moved, err := protojson.Marshal(source)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE items SET file_path = ?, source = ?, missing_since = NULL, revision = revision + 1,
			update_time = ? WHERE id = ?`, f.path, string(moved), s.now().UnixMicro(), item.id); err != nil {
			return err
		}
		if st.library.ContentType != fractalv1.Library_MOVIES {
			return nil
		}
		// The new name is what the movie is found by. A title that no lookup or
		// person has given is the name's too, and a movie that was not matched
		// is looked up again by it.
		_, err = tx.ExecContext(ctx, `UPDATE movies SET title = CASE WHEN title = scan_title AND metadata_locked = 0 THEN ?1 ELSE title END,
			sort_title = CASE WHEN title = scan_title AND metadata_locked = 0 THEN ?2 ELSE sort_title END,
			metadata_state = CASE WHEN metadata_locked = 0 AND metadata_state != ?6 AND scan_key != ?3 THEN ?7 ELSE metadata_state END,
			tmdb_id = CASE WHEN metadata_locked = 0 AND metadata_state != ?6 AND ?8 > 0 THEN ?8 ELSE tmdb_id END,
			scan_key = ?3, scan_title = ?1, scan_year = ?4 WHERE id = ?5`,
			name.Title, SortTitle(name.Title), Key(name.Title, name.Year), name.Year, item.id,
			stateMatched, statePending, name.TmdbID)
		return err
	})
	if err != nil {
		return false, err
	}
	delete(lost, from[0])
	st.progress(func(m *fractalv1.ScanLibraryMetadata) {
		if item.missing {
			m.ItemsAdded++
		} else {
			m.ItemsUpdated++
		}
	})
	if item.missing {
		s.itemAdded(ctx, st.library.Id, item.id)
	} else {
		s.itemUpdated(ctx, st.library.Id, item.id)
	}
	return true, nil
}

// itemRow is what the items table holds of a probed file.
type itemRow struct {
	libraryID, path, source    string
	size, mtime, duration, now int64
}

func updateItem(ctx context.Context, tx *sql.Tx, id string, r itemRow) error {
	_, err := tx.ExecContext(ctx, `UPDATE items SET file_path = ?, file_size = ?, file_mtime = ?, source = ?, duration = ?,
		missing_since = NULL, revision = revision + 1, update_time = ? WHERE id = ?`,
		r.path, r.size, r.mtime, r.source, r.duration, r.now, id)
	return err
}

func insertItem(ctx context.Context, tx *sql.Tx, id string, kind int, r itemRow) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO items (id, kind, library_id, file_path, file_size, file_mtime, source, duration,
		create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, kind, r.libraryID, r.path, r.size, r.mtime, r.source, r.duration, r.now, r.now)
	return err
}

// hidden returns the item that a query finds, or "".
func hidden(ctx context.Context, tx *sql.Tx, query string, args ...any) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, query, args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// addMovie makes a movie of a new file, or gives the file to the hidden movie
// of the same name.
func addMovie(ctx context.Context, tx *sql.Tx, r itemRow, name MovieName) (string, error) {
	key := Key(name.Title, name.Year)
	id, err := hidden(ctx, tx, `SELECT i.id FROM movies m JOIN items i ON i.id = m.id
		WHERE i.library_id = ? AND i.missing_since IS NOT NULL AND (m.scan_key = ? OR (? > 0 AND m.tmdb_id = ?))
		ORDER BY i.missing_since DESC, i.id LIMIT 1`, r.libraryID, key, name.TmdbID, name.TmdbID)
	if err != nil {
		return "", err
	}
	if id != "" {
		if _, err := tx.ExecContext(ctx, "UPDATE movies SET scan_key = ?, scan_title = ?, scan_year = ? WHERE id = ?",
			key, name.Title, name.Year, id); err != nil {
			return "", err
		}
		return id, updateItem(ctx, tx, id, r)
	}
	id = store.NewID(store.PrefixMovie)
	if err := insertItem(ctx, tx, id, kindMovie, r); err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO movies (id, scan_key, scan_title, scan_year, title, sort_title, tmdb_id, imdb_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, key, name.Title, name.Year, name.Title, SortTitle(name.Title), name.TmdbID, name.ImdbID)
	return id, err
}

// findShow returns the show of a library that the name means, or "". A name
// with a year matches the show without one, and the reverse when only one show
// could be meant.
func findShow(ctx context.Context, tx *sql.Tx, libraryID, title string, year int) (string, error) {
	id, err := hidden(ctx, tx, "SELECT id FROM tv_shows WHERE library_id = ? AND scan_key = ?", libraryID, Key(title, year))
	if err != nil || id != "" {
		return id, err
	}
	if year != 0 {
		return hidden(ctx, tx, "SELECT id FROM tv_shows WHERE library_id = ? AND scan_key = ?", libraryID, Key(title, 0))
	}
	prefix := Key(title, 0) + "|"
	return hidden(ctx, tx, `SELECT min(id) FROM tv_shows WHERE library_id = ? AND substr(scan_key, 1, length(?)) = ?
		HAVING count(*) = 1`, libraryID, prefix, prefix)
}

func addEpisode(ctx context.Context, tx *sql.Tx, r itemRow, name EpisodeName) (string, error) {
	showID, err := findShow(ctx, tx, r.libraryID, name.Show, name.ShowYear)
	if err != nil {
		return "", err
	}
	if showID == "" {
		showID = store.NewID(store.PrefixTvShow)
		if _, err := tx.ExecContext(ctx, `INSERT INTO tv_shows (id, library_id, scan_key, scan_title, scan_year, title, sort_title,
			create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			showID, r.libraryID, Key(name.Show, name.ShowYear), name.Show, name.ShowYear, name.Show, SortTitle(name.Show),
			r.now, r.now); err != nil {
			return "", err
		}
	}
	seasonTitle := "Season " + strconv.Itoa(name.Season)
	if name.Season == 0 {
		seasonTitle = "Specials"
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO seasons (tv_show_id, season_number, title, create_time, update_time)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, showID, name.Season, seasonTitle, r.now, r.now); err != nil {
		return "", err
	}
	id, err := hidden(ctx, tx, `SELECT i.id FROM episodes e JOIN items i ON i.id = e.id
		WHERE e.tv_show_id = ? AND e.season_number = ? AND e.episode_number = ? AND i.missing_since IS NOT NULL
		ORDER BY i.missing_since DESC, i.id LIMIT 1`, showID, name.Season, name.Episode)
	if err != nil {
		return "", err
	}
	if id != "" {
		return id, updateItem(ctx, tx, id, r)
	}
	id = store.NewID(store.PrefixEpisode)
	if err := insertItem(ctx, tx, id, kindEpisode, r); err != nil {
		return "", err
	}
	title := name.Title
	if title == "" {
		title = "Episode " + strconv.Itoa(name.Episode)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO episodes (id, tv_show_id, season_number, episode_number, end_episode_number, title)
		VALUES (?, ?, ?, ?, ?, ?)`, id, showID, name.Season, name.Episode, name.EndEpisode, title)
	return id, err
}
