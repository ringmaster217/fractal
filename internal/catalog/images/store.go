// Package images stores the pictures of the catalog and of users (spec
// sections 4.2 and 10.4), addressed by the hash of their bytes. Downloaded
// pictures are a cache under ImageCacheSettings.path, which may be bounded,
// purged and filled again; uploaded ones are kept under the data directory.
// Resized copies are made when first asked for.
package images

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/events"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	maxDownload = 30 << 20
	// idPrefix and the first 32 hex digits of a SHA-256 make an image ID.
	idPrefix = "img_"
)

// Sizes are the widths that GetImage resizes to, besides "original".
var Sizes = []int{92, 154, 185, 342, 500, 780, 1280}

// ErrNotFound is an image that does not exist, or never will; ErrPending one
// that is still being fetched.
var (
	ErrNotFound = errors.New("no such image")
	ErrPending  = errors.New("the image is still being fetched")
)

const (
	statePending = int32(fractalv1.Image_PENDING)
	stateCached  = int32(fractalv1.Image_CACHED)
	stateFailed  = int32(fractalv1.Image_FAILED)
)

// Options configures a Store.
type Options struct {
	DataDir  string            // required
	Settings *settings.Service // required
	Events   *events.Hub
	HTTP     *http.Client // nil = one with a timeout
	// Wait is how long GetImage waits for a picture being fetched; 0 = 10s.
	Wait time.Duration
	Log  *slog.Logger
	Now  func() time.Time
}

// Store is the image store.
type Store struct {
	db       *store.DB
	dataDir  string
	settings *settings.Service
	events   *events.Hub
	http     *http.Client
	wait     time.Duration
	log      *slog.Logger
	now      func() time.Time
	// ctx is that of fetches, which outlive the request that began them.
	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	fetching map[string]chan struct{} // source ID to what closes when done
	slots    chan struct{}
	wg       sync.WaitGroup

	checkMu  sync.Mutex
	checking *cacheProbe // the probe of the cache that has not ended
}

// New returns a Store. Close it to stop its downloads.
func New(db *store.DB, opts Options) *Store {
	s := &Store{
		db: db, dataDir: opts.DataDir, settings: opts.Settings, events: opts.Events,
		http: opts.HTTP, wait: opts.Wait, log: opts.Log, now: opts.Now,
		fetching: map[string]chan struct{}{}, slots: make(chan struct{}, 4),
	}
	if s.http == nil {
		s.http = &http.Client{Timeout: time.Minute}
	}
	if s.wait == 0 {
		s.wait = 10 * time.Second
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.now == nil {
		s.now = time.Now
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	return s
}

// Close stops the downloads and waits for them.
func (s *Store) Close() {
	s.cancel()
	s.wg.Wait()
}

func hashID(data []byte) string {
	sum := sha256.Sum256(data)
	return idPrefix + hex.EncodeToString(sum[:16])
}

func (s *Store) cacheDir() string {
	if dir := s.settings.Current().GetImageCache().GetPath(); dir != "" {
		return dir
	}
	return filepath.Join(s.dataDir, "images")
}

func (s *Store) dir(uploaded bool) string {
	if uploaded {
		return filepath.Join(s.dataDir, "uploads", "images")
	}
	return s.cacheDir()
}

// file is where a picture, or with a width a copy of it, is kept.
func (s *Store) file(id, format string, uploaded bool, width int) string {
	name := id
	if width > 0 {
		name += "_w" + strconv.Itoa(width)
	}
	return filepath.Join(s.dir(uploaded), id[len(idPrefix):len(idPrefix)+2], name+"."+format)
}

// write puts data at path, whole or not at all.
func write(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// add stores a picture and records it in tx. The same bytes are stored once; an
// upload of bytes that were downloaded keeps them for good.
func (s *Store) add(ctx context.Context, tx *sql.Tx, p picture, uploaded bool) (string, error) {
	id := hashID(p.data)
	var was bool
	var format string
	err := tx.QueryRowContext(ctx, "SELECT uploaded, format FROM image_files WHERE id = ?", id).Scan(&was, &format)
	switch {
	case err == nil && (was || !uploaded):
		// Put the bytes back if the file was lost, as when the path changed.
		path := s.file(id, format, was, 0)
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return id, write(path, p.data)
		}
		return id, nil
	case err == nil:
		if err := write(s.file(id, p.format, true, 0), p.data); err != nil {
			return "", err
		}
		s.removeFiles(id, format, false)
		_, err = tx.ExecContext(ctx, "UPDATE image_files SET uploaded = 1, variant_bytes = 0 WHERE id = ?", id)
		return id, err
	case !errors.Is(err, sql.ErrNoRows):
		return "", err
	}
	if err := write(s.file(id, p.format, uploaded, 0), p.data); err != nil {
		return "", err
	}
	now := s.now().UnixMicro()
	_, err = tx.ExecContext(ctx, `INSERT INTO image_files (id, format, width, height, size_bytes, blurhash, dominant_color,
		uploaded, access_time, create_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, p.format, p.width, p.height, len(p.data), p.blurhash, p.color, uploaded, now, now)
	return id, err
}

// removeFiles deletes a picture and its copies from disk.
func (s *Store) removeFiles(id, format string, uploaded bool) {
	paths := []string{s.file(id, format, uploaded, 0)}
	for _, w := range Sizes {
		paths = append(paths, s.file(id, format, uploaded, w))
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Warn("removing an image", "path", p, "error", err)
		}
	}
}

// Source is a picture that a provider has for something.
type Source struct {
	Type          fractalv1.Image_Type
	URI           string
	Width, Height int
	Language      string
}

// SetSources replaces, in tx, the pictures a provider has for an owner. The
// first of each type is selected, unless someone chose that type's image.
func (s *Store) SetSources(ctx context.Context, tx *sql.Tx, owner string, sources []Source) error {
	chosen, err := choices(ctx, tx, owner)
	if err != nil {
		return err
	}
	// What someone uploaded or chose stays.
	if _, err := tx.ExecContext(ctx, `DELETE FROM image_uses WHERE owner = ? AND source_id IS NOT NULL
		AND (selected = 0 OR type NOT IN (SELECT type FROM image_choices WHERE owner = ?))`, owner, owner); err != nil {
		return err
	}
	seen := map[fractalv1.Image_Type][]string{}
	for _, src := range sources {
		if src.URI == "" {
			continue
		}
		id := hashID([]byte(src.URI))
		if slices.Contains(seen[src.Type], id) {
			continue
		}
		selected := len(seen[src.Type]) == 0 && !chosen[src.Type]
		seen[src.Type] = append(seen[src.Type], id)
		if _, err := tx.ExecContext(ctx, `INSERT INTO image_sources (id, source_uri, width, height) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, id, src.URI, src.Width, src.Height); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO image_uses (owner, type, source_id, selected, language, position)
			SELECT ?, ?, ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM image_uses WHERE owner = ? AND type = ? AND source_id = ?)`,
			owner, int32(src.Type), id, selected, src.Language, len(seen[src.Type]),
			owner, int32(src.Type), id); err != nil {
			return err
		}
	}
	return nil
}

func choices(ctx context.Context, tx *sql.Tx, owner string) (map[fractalv1.Image_Type]bool, error) {
	rows, err := tx.QueryContext(ctx, "SELECT type FROM image_choices WHERE owner = ?", owner)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[fractalv1.Image_Type]bool{}
	for rows.Next() {
		var t int32
		if err := rows.Scan(&t); err != nil {
			return nil, err
		}
		out[fractalv1.Image_Type(t)] = true
	}
	return out, rows.Err()
}

// Path is the URL path of an image.
func Path(id string) string { return "/v1/images/" + id }

const useColumns = `u.owner, u.type, u.selected, u.language, coalesce(nullif(src.content_id, ''), u.source_id), coalesce(u.file_id, src.file_id),
	src.source_uri, coalesce(src.state, 2), src.error, src.width, src.height,
	f.width, f.height, f.size_bytes, f.blurhash, f.dominant_color`

const useTables = `image_uses u LEFT JOIN image_sources src ON src.id = u.source_id
	LEFT JOIN image_files f ON f.id = coalesce(u.file_id, src.file_id)`

func scanUse(rows *sql.Rows) (owner string, selected bool, img *fractalv1.Image, err error) {
	var (
		t, state              int32
		language              string
		sourceID, fileID, uri sql.NullString
		blob                  []byte
		sw, sh, fw, fh, size  sql.NullInt64
		blur, dominant        sql.NullString
	)
	if err := rows.Scan(&owner, &t, &selected, &language, &sourceID, &fileID, &uri, &state, &blob, &sw, &sh,
		&fw, &fh, &size, &blur, &dominant); err != nil {
		return "", false, nil, err
	}
	img = &fractalv1.Image{
		Id: sourceID.String, Type: fractalv1.Image_Type(t), LanguageCode: language,
		CacheState: fractalv1.Image_CacheState(state), SourceUri: uri.String,
		Width: int32(sw.Int64), Height: int32(sh.Int64),
	}
	if fileID.Valid {
		img.Id, img.CacheState = fileID.String, fractalv1.Image_CACHED
		img.Width, img.Height, img.SizeBytes = int32(fw.Int64), int32(fh.Int64), size.Int64
		img.Blurhash, img.DominantColor = blur.String, dominant.String
	}
	if img.Height > 0 {
		img.AspectRatio = float64(img.Width) / float64(img.Height)
	}
	if img.CacheState == fractalv1.Image_FAILED && len(blob) > 0 {
		img.CacheError = &statuspb.Status{}
		if err := proto.Unmarshal(blob, img.CacheError); err != nil {
			return "", false, nil, err
		}
	}
	img.Path = Path(img.Id)
	return owner, selected, img, nil
}

// Load returns the images of the owners, in one query. Alternates are included
// only if asked for. An owner with no image has no entry.
func Load(ctx context.Context, q store.Querier, owners []string, alternates bool) (map[string]*fractalv1.ImageSet, error) {
	out := map[string]*fractalv1.ImageSet{}
	if len(owners) == 0 {
		return out, nil
	}
	args := make([]any, len(owners))
	for i, o := range owners {
		args[i] = o
	}
	where := "u.owner IN (" + strings.TrimSuffix(strings.Repeat("?,", len(owners)), ",") + ")"
	if !alternates {
		where += " AND u.selected = 1"
	}
	rows, err := q.QueryContext(ctx, "SELECT "+useColumns+" FROM "+useTables+" WHERE "+where+
		" ORDER BY u.type, u.selected DESC, u.position", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		owner, selected, img, err := scanUse(rows)
		if err != nil {
			return nil, err
		}
		set := out[owner]
		if set == nil {
			set = &fractalv1.ImageSet{}
			out[owner] = set
		}
		if !selected {
			set.Alternates = append(set.Alternates, img)
			continue
		}
		switch img.Type {
		case fractalv1.Image_POSTER, fractalv1.Image_PROFILE, fractalv1.Image_AVATAR:
			set.Poster = img
		case fractalv1.Image_BACKDROP:
			set.Backdrop = img
		case fractalv1.Image_LOGO:
			set.Logo = img
		case fractalv1.Image_STILL:
			set.Still = img
		case fractalv1.Image_BANNER:
			set.Banner = img
		}
	}
	return out, rows.Err()
}

// One returns the selected image of each owner that has one: a person's
// picture or a user's avatar.
func One(ctx context.Context, q store.Querier, owners []string) (map[string]*fractalv1.Image, error) {
	sets, err := Load(ctx, q, owners, false)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*fractalv1.Image, len(sets))
	for owner, set := range sets {
		out[owner] = set.Poster
	}
	return out, nil
}

// MaxUpload is the largest file that can be uploaded.
const MaxUpload = 20 << 20

// ErrBadImage is an upload that is not a picture that can be stored.
type ErrBadImage struct{ Reason string }

func (e *ErrBadImage) Error() string { return e.Reason }

// Upload is a checked and re-encoded picture, not yet stored.
type Upload struct{ p picture }

// Prepare reads an uploaded file, shrinking one wider than maxWidth unless
// that is 0. It returns ErrBadImage for what cannot be stored.
func Prepare(data []byte, maxWidth int) (*Upload, error) {
	if len(data) > MaxUpload {
		return nil, &ErrBadImage{"the file is larger than 20 MiB"}
	}
	p, err := prepare(data, true, maxWidth)
	if err != nil {
		return nil, &ErrBadImage{err.Error()}
	}
	return &Upload{p}, nil
}

// Select gives an owner an image of a type, in tx: an alternate by ID, an
// upload, or with neither, none. ErrNotFound means the owner has no such
// alternate. Call Collect once tx is committed.
func (s *Store) Select(ctx context.Context, tx *sql.Tx, owner string, typ fractalv1.Image_Type, imageID string, upload *Upload) error {
	// Earlier uploads of this type are dropped, others only deselected.
	if _, err := tx.ExecContext(ctx, "DELETE FROM image_uses WHERE owner = ? AND type = ? AND file_id IS NOT NULL AND file_id != ?",
		owner, int32(typ), imageID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE image_uses SET selected = 0 WHERE owner = ? AND type = ?", owner, int32(typ)); err != nil {
		return err
	}
	switch {
	case upload != nil:
		id, err := s.add(ctx, tx, upload.p, true)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO image_uses (owner, type, file_id, selected) VALUES (?, ?, ?, 1)",
			owner, int32(typ), id); err != nil {
			return err
		}
	case imageID != "":
		res, err := tx.ExecContext(ctx, `UPDATE image_uses SET selected = 1 WHERE rowid = (SELECT u.rowid FROM image_uses u
			LEFT JOIN image_sources src ON src.id = u.source_id WHERE u.owner = ? AND u.type = ?
			AND (u.file_id = ? OR u.source_id = ? OR src.content_id = ?) LIMIT 1)`,
			owner, int32(typ), imageID, imageID, imageID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return ErrNotFound
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO image_choices (owner, type) VALUES (?, ?) ON CONFLICT DO NOTHING", owner, int32(typ))
	return err
}

// Avatars returns the avatars of the users who have one.
func (s *Store) Avatars(ctx context.Context, userIDs []string) (map[string]*fractalv1.Image, error) {
	return One(ctx, s.db.Reader(), userIDs)
}

// avatarWidth is the most an avatar needs.
const avatarWidth = 512

// SetAvatar gives a user the avatar in content; empty content removes it.
func (s *Store) SetAvatar(ctx context.Context, userID string, content []byte) error {
	var upload *Upload
	if len(content) > 0 {
		var err error
		if upload, err = Prepare(content, avatarWidth); err != nil {
			return err
		}
	}
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		return s.Select(ctx, tx, userID, fractalv1.Image_AVATAR, "", upload)
	})
	if err != nil {
		return err
	}
	return s.Collect(ctx)
}

// Collect removes the pictures that nothing uses any more.
func (s *Store) Collect(ctx context.Context) error {
	type orphan struct {
		id, format string
		uploaded   bool
	}
	var orphans []orphan
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM image_sources WHERE NOT EXISTS (SELECT 1 FROM image_uses u WHERE u.source_id = image_sources.id)"); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `DELETE FROM image_files WHERE NOT EXISTS (SELECT 1 FROM image_uses u WHERE u.file_id = image_files.id)
			AND NOT EXISTS (SELECT 1 FROM image_sources s WHERE s.file_id = image_files.id) RETURNING id, format, uploaded`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var o orphan
			if err := rows.Scan(&o.id, &o.format, &o.uploaded); err != nil {
				return err
			}
			orphans = append(orphans, o)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	for _, o := range orphans {
		s.removeFiles(o.id, o.format, o.uploaded)
	}
	return nil
}

func failure(c code.Code, message string) ([]byte, error) {
	return proto.Marshal(&statuspb.Status{Code: int32(c), Message: message})
}

// permanentError is a failure that trying again will not mend.
type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }

func (s *Store) download(ctx context.Context, uri string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, permanentError{err}
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return nil, fmt.Errorf("the provider answered %s", resp.Status)
	case resp.StatusCode != http.StatusOK:
		return nil, permanentError{fmt.Errorf("the provider answered %s", resp.Status)}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err == nil && len(data) > maxDownload {
		return nil, permanentError{errors.New("the image is too large")}
	}
	return data, err
}

// fetchNow downloads a source and records how it went.
func (s *Store) fetchNow(ctx context.Context, id string) error {
	var uri string
	var fileID sql.NullString
	err := s.db.Reader().QueryRowContext(ctx, "SELECT source_uri, file_id FROM image_sources WHERE id = ?", id).Scan(&uri, &fileID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	data, err := s.download(ctx, uri)
	var p picture
	if err == nil {
		if p, err = prepare(data, false, 0); err != nil {
			err = permanentError{err}
		}
	}
	var permanent permanentError
	if errors.As(err, &permanent) {
		blob, merr := failure(code.Code_NOT_FOUND, permanent.Error())
		if merr != nil {
			return merr
		}
		if werr := s.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE image_sources SET state = ?, error = ? WHERE id = ?", stateFailed, blob, id)
			return err
		}); werr != nil {
			return werr
		}
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		fileID, err := s.add(ctx, tx, p, false)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE image_sources SET file_id = ?, content_id = ?, state = ?, error = NULL WHERE id = ?",
			fileID, fileID, stateCached, id)
		return err
	})
	if err == nil {
		s.evict(ctx)
	}
	return err
}

// fetch starts a download of a source, or joins the one under way, and returns
// a channel that closes when it is over.
func (s *Store) fetch(id string) <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if done := s.fetching[id]; done != nil {
		return done
	}
	done := make(chan struct{})
	s.fetching[id] = done
	s.wg.Go(func() {
		defer func() {
			s.mu.Lock()
			delete(s.fetching, id)
			s.mu.Unlock()
			close(done)
		}()
		select {
		case s.slots <- struct{}{}:
			defer func() { <-s.slots }()
		case <-s.ctx.Done():
			return
		}
		if err := s.fetchNow(s.ctx, id); err != nil && s.ctx.Err() == nil {
			s.log.Warn("fetching an image", "image", id, "error", err)
		}
	})
	return done
}

// pendingSources lists the selected sources of the types that have no file yet,
// of the owners that where selects.
func (s *Store) pendingSources(ctx context.Context, types []fractalv1.Image_Type, where string, args []any, failed bool) ([]string, error) {
	if len(types) == 0 {
		return nil, nil
	}
	list := make([]string, len(types))
	for i, t := range types {
		list[i] = strconv.Itoa(int(t))
	}
	states := strconv.Itoa(int(statePending))
	if failed {
		states += "," + strconv.Itoa(int(stateFailed))
	}
	query := "SELECT DISTINCT src.id FROM image_uses u JOIN image_sources src ON src.id = u.source_id" +
		" WHERE src.file_id IS NULL AND u.selected = 1 AND src.state IN (" + states + ") AND u.type IN (" + strings.Join(list, ",") + ")"
	if where != "" {
		query += " AND " + where
	}
	rows, err := s.db.Reader().QueryContext(ctx, query+" ORDER BY src.id", args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// await waits for a download, and says whether it gave a file.
func (s *Store) await(ctx context.Context, id string) (bool, error) {
	select {
	case <-s.fetch(id):
	case <-ctx.Done():
		return false, ctx.Err()
	}
	var file sql.NullString
	err := s.db.Reader().QueryRowContext(ctx, "SELECT file_id FROM image_sources WHERE id = ?", id).Scan(&file)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return file.Valid, err
}

// Prefetch downloads what a lookup found, if the settings ask for it.
func (s *Store) Prefetch(ctx context.Context) error {
	cfg := s.settings.Current().GetImageCache()
	if !cfg.GetDownloadOnScan() {
		return nil
	}
	ids, err := s.pendingSources(ctx, cfg.GetCachedTypes(), "", nil, false)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := s.await(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Warm downloads the selected images of the types that are not yet cached,
// those that failed before included: of the libraries, or of everything.
// progress is told the counts as they change.
func (s *Store) Warm(ctx context.Context, libraryIDs []string, types []fractalv1.Image_Type,
	progress func(total, cached, failed int),
) error {
	if len(types) == 0 {
		types = s.settings.Current().GetImageCache().GetCachedTypes()
	}
	where, args := "", []any{}
	if len(libraryIDs) > 0 {
		marks := strings.TrimSuffix(strings.Repeat("?,", len(libraryIDs)), ",")
		// Titles of the libraries, and the people they credit.
		where = `u.owner IN (
			SELECT id FROM items WHERE library_id IN (` + marks + `)
			UNION SELECT id FROM tv_shows WHERE library_id IN (` + marks + `)
			UNION SELECT sn.tv_show_id || '/' || sn.season_number FROM seasons sn JOIN tv_shows t ON t.id = sn.tv_show_id WHERE t.library_id IN (` + marks + `)
			UNION SELECT c.person_id FROM credits c JOIN items i ON i.id = c.item_id WHERE i.library_id IN (` + marks + `)
			UNION SELECT c.person_id FROM credits c JOIN tv_shows t ON t.id = c.tv_show_id WHERE t.library_id IN (` + marks + `))`
		for range 5 {
			for _, id := range libraryIDs {
				args = append(args, id)
			}
		}
	}
	ids, err := s.pendingSources(ctx, types, where, args, true)
	if err != nil {
		return err
	}
	cached, failed := 0, 0
	progress(len(ids), 0, 0)
	for _, id := range ids {
		if err := s.retry(ctx, id); err != nil {
			return err
		}
		ok, err := s.await(ctx, id)
		if err != nil {
			return err
		}
		if ok {
			cached++
		} else {
			failed++
		}
		progress(len(ids), cached, failed)
	}
	s.announce(ctx)
	return nil
}

// retry makes a failed source pending again.
func (s *Store) retry(ctx context.Context, id string) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE image_sources SET state = ?, error = NULL WHERE id = ? AND state = ?",
			statePending, id, stateFailed)
		return err
	})
}

// Stats counts the cache.
func (s *Store) Stats(ctx context.Context) (*fractalv1.ImageCacheStats, error) {
	out := &fractalv1.ImageCacheStats{MaxSizeBytes: s.settings.Current().GetImageCache().GetMaxSizeBytes()}
	err := s.db.Reader().QueryRowContext(ctx, `SELECT
		(SELECT coalesce(sum(size_bytes + variant_bytes), 0) FROM image_files WHERE uploaded = 0),
		(SELECT count(*) FROM image_sources WHERE file_id IS NOT NULL),
		(SELECT count(*) FROM image_sources WHERE file_id IS NULL AND state != ?),
		(SELECT count(*) FROM image_sources WHERE file_id IS NULL AND state = ?)`, stateFailed, stateFailed).
		Scan(&out.TotalSizeBytes, &out.CachedCount, &out.PendingCount, &out.FailedCount)
	return out, err
}

func (s *Store) announce(ctx context.Context) {
	stats, err := s.Stats(context.WithoutCancel(ctx))
	if err != nil {
		return
	}
	s.events.Publish(events.Event{
		Topics: []string{events.TopicImageCache}, Type: fractalv1.Event_RESOURCE_UPDATED,
		ResourceType: "ImageCache", ResourceID: "imageCache", Payload: stats,
	})
}

type cached struct {
	id, format string
	bytes      int64
}

// drop removes downloaded files, whose sources become pending again.
func (s *Store) drop(ctx context.Context, files []cached) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		for _, f := range files {
			if _, err := tx.ExecContext(ctx, "UPDATE image_sources SET state = ?, file_id = NULL WHERE file_id = ?", statePending, f.id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM image_files WHERE id = ? AND uploaded = 0", f.id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, f := range files {
		s.removeFiles(f.id, f.format, false)
	}
	return nil
}

func (s *Store) cachedFiles(ctx context.Context, where string) ([]cached, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT f.id, f.format, f.size_bytes + f.variant_bytes FROM image_files f WHERE f.uploaded = 0"+where+" ORDER BY f.access_time, f.id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []cached
	for rows.Next() {
		var c cached
		if err := rows.Scan(&c.id, &c.format, &c.bytes); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// evict keeps the cache within its bound by dropping what was used longest ago.
func (s *Store) evict(ctx context.Context) {
	limit := s.settings.Current().GetImageCache().GetMaxSizeBytes()
	if limit <= 0 {
		return
	}
	files, err := s.cachedFiles(ctx, "")
	if err != nil {
		s.log.Warn("evicting images", "error", err)
		return
	}
	var total int64
	for _, f := range files {
		total += f.bytes
	}
	var victims []cached
	for _, f := range files[:max(0, len(files)-1)] { // the newest stays
		if total <= limit {
			break
		}
		victims, total = append(victims, f), total-f.bytes
	}
	if len(victims) > 0 {
		if err := s.drop(ctx, victims); err != nil {
			s.log.Warn("evicting images", "error", err)
		}
	}
}

// Purge empties the cache of the types, or of all of them; with failedOnly it
// only forgets the failures. Uploads are never touched.
func (s *Store) Purge(ctx context.Context, types []fractalv1.Image_Type, failedOnly bool) (count int, freed int64, err error) {
	if err := s.Collect(ctx); err != nil {
		return 0, 0, err
	}
	ofType := ""
	if len(types) > 0 {
		list := make([]string, len(types))
		for i, t := range types {
			list[i] = strconv.Itoa(int(t))
		}
		ofType = " AND u.type IN (" + strings.Join(list, ",") + ")"
	}
	if failedOnly {
		err = s.db.Write(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE image_sources SET state = 1, error = NULL WHERE state = 3
				AND EXISTS (SELECT 1 FROM image_uses u WHERE u.source_id = image_sources.id`+ofType+`)`)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			count = int(n)
			return err
		})
	} else {
		var files []cached
		files, err = s.cachedFiles(ctx, ` AND EXISTS (SELECT 1 FROM image_sources src JOIN image_uses u ON u.source_id = src.id
			WHERE src.file_id = f.id`+ofType+`)`)
		if err == nil {
			count = len(files)
			for _, f := range files {
				freed += f.bytes
			}
			err = s.drop(ctx, files)
		}
	}
	if err == nil {
		s.announce(ctx)
	}
	return count, freed, err
}

// Content is the bytes of an image, to be closed after serving.
type Content struct {
	io.ReadSeekCloser
	Type     string // media type
	ModTime  time.Time
	ETag     string
	Uploaded bool
}

var mediaTypes = map[string]string{"jpg": "image/jpeg", "png": "image/png"}

// Open returns an image, at width if it is narrower than the original, else as
// stored. A pending image is fetched first, which may give ErrPending.
func (s *Store) Open(ctx context.Context, id string, width int) (*Content, error) {
	if !strings.HasPrefix(id, idPrefix) || len(id) != len(idPrefix)+32 || !store.ValidID(id) {
		return nil, ErrNotFound
	}
	for attempt := range 2 {
		var fileID, format string
		var original, accessed int64
		var uploaded bool
		err := s.db.Reader().QueryRowContext(ctx, `SELECT f.id, f.format, f.width, f.uploaded, f.access_time FROM image_files f
			WHERE f.id = ? OR f.id = (SELECT file_id FROM image_sources WHERE (id = ? OR content_id = ?) AND file_id IS NOT NULL LIMIT 1)`,
			id, id, id).
			Scan(&fileID, &format, &original, &uploaded, &accessed)
		switch {
		case err == nil:
			content, err := s.openFile(ctx, fileID, format, uploaded, int(original), width)
			if errors.Is(err, fs.ErrNotExist) && !uploaded && attempt == 0 {
				// The file was lost, as when the cache moved: fetch it again.
				if err := s.drop(ctx, []cached{{id: fileID, format: format}}); err != nil {
					return nil, err
				}
				continue
			}
			if err == nil && s.now().UnixMicro()-accessed > time.Hour.Microseconds() {
				_ = s.db.Write(ctx, func(tx *sql.Tx) error {
					_, err := tx.ExecContext(ctx, "UPDATE image_files SET access_time = ? WHERE id = ?", s.now().UnixMicro(), fileID)
					return err
				})
			}
			return content, err
		case !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
		var state int32
		var sourceID string
		err = s.db.Reader().QueryRowContext(ctx, `SELECT id, state FROM image_sources WHERE id = ? OR content_id = ?
			ORDER BY state = 3 LIMIT 1`, id, id).Scan(&sourceID, &state)
		switch {
		case errors.Is(err, sql.ErrNoRows), err == nil && state == stateFailed:
			return nil, ErrNotFound
		case err != nil:
			return nil, err
		}
		if attempt > 0 {
			break
		}
		select {
		case <-s.fetch(sourceID):
		case <-time.After(s.wait):
			return nil, ErrPending
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, ErrPending
}

func (s *Store) openFile(ctx context.Context, id, format string, uploaded bool, original, width int) (*Content, error) {
	path := s.file(id, format, uploaded, 0)
	etag := `"` + id + `"`
	if width > 0 && width < original {
		variant := s.file(id, format, uploaded, width)
		if _, err := os.Stat(variant); errors.Is(err, fs.ErrNotExist) {
			if err := s.makeVariant(ctx, id, path, variant, width); err != nil {
				return nil, err
			}
		}
		path, etag = variant, `"`+id+"-"+strconv.Itoa(width)+`"`
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &Content{ReadSeekCloser: f, Type: mediaTypes[format], ModTime: info.ModTime(), ETag: etag, Uploaded: uploaded}, nil
}

func (s *Store) makeVariant(ctx context.Context, id, original, variant string, width int) error {
	data, err := os.ReadFile(original)
	if err != nil {
		return err
	}
	img, _, err := decode(data)
	if err != nil {
		return err
	}
	scaled, err := encode(scale(img, width), strings.TrimPrefix(filepath.Ext(variant), "."))
	if err != nil {
		return err
	}
	if err := write(variant, scaled); err != nil {
		return err
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE image_files SET variant_bytes = variant_bytes + ? WHERE id = ?", len(scaled), id)
		return err
	})
}
