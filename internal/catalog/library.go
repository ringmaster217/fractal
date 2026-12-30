package catalog

// Libraries (spec section 7.7).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/language"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/store"
)

// maxDirectories is how many directories a library may have.
const maxDirectories = 50

// LibraryListSchema is what ListLibraries filters and sorts by.
var LibraryListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":           {Column: "l.id", Type: filter.String, Sortable: true, NotNull: true},
		"displayName":  {Column: "l.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"contentType":  {Column: "l.content_type", Type: filter.Enum, Enum: fractalv1.Library_ContentType(0).Descriptor(), Sortable: true, NotNull: true},
		"enabled":      {Column: "l.enabled", Type: filter.Bool},
		"scanState":    {Column: "l.scan_state", Type: filter.Enum, Enum: fractalv1.Library_ScanState(0).Descriptor()},
		"lastScanTime": {Column: "l.last_scan_time", Type: filter.Timestamp, Sortable: true},
		"createTime":   {Column: "l.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"updateTime":   {Column: "l.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"l.id"},
	DefaultOrder: "displayName",
}

const libraryColumns = "l.id, l.display_name, l.content_type, l.directories, l.enabled, l.metadata_language, " +
	"l.scan_state, l.last_scan_time, l.last_scan_operation_id, l.last_scan_error, l.revision, l.create_time, l.update_time, " +
	"(SELECT count(*) FROM items i WHERE i.library_id = l.id AND i.missing_since IS NULL), " +
	// The items the metadata lookup has yet to reach; 1 is PENDING.
	"(SELECT count(*) FROM items i LEFT JOIN movies m ON m.id = i.id LEFT JOIN episodes e ON e.id = i.id " +
	"WHERE i.library_id = l.id AND i.missing_since IS NULL " +
	"AND ((m.metadata_state = 1 AND m.metadata_locked = 0) OR (e.metadata_state = 1 AND e.metadata_locked = 0)))"

type libraryRow struct {
	out       *fractalv1.Library
	revision  int64
	createdUs int64
}

func scanLibrary(sc store.Scanner) (libraryRow, error) {
	var (
		out                       fractalv1.Library
		kind, state               int32
		directories               string
		lastScan                  sql.NullInt64
		scanError                 []byte
		revision, created, update int64
	)
	if err := sc.Scan(&out.Id, &out.DisplayName, &kind, &directories, &out.Enabled, &out.MetadataLanguage,
		&state, &lastScan, &out.LastScanOperationId, &scanError, &revision, &created, &update, &out.ItemCount,
		&out.MetadataPendingCount); err != nil {
		return libraryRow{}, err
	}
	if err := json.Unmarshal([]byte(directories), &out.Directories); err != nil {
		return libraryRow{}, err
	}
	out.ContentType = fractalv1.Library_ContentType(kind)
	out.ScanState = fractalv1.Library_ScanState(state)
	out.LastScanTime = store.Timestamp(lastScan)
	if len(scanError) > 0 {
		out.LastScanError = &statuspb.Status{}
		if err := proto.Unmarshal(scanError, out.LastScanError); err != nil {
			return libraryRow{}, err
		}
	}
	out.CreateTime = timestamppb.New(time.UnixMicro(created))
	out.UpdateTime = timestamppb.New(time.UnixMicro(update))
	out.Etag = entityTag(out.Id, created, revision)
	return libraryRow{out: &out, revision: revision, createdUs: created}, nil
}

func errLibraryNotFound(id string) error { return apierr.NotFound("library %q not found", id) }

func readLibrary(ctx context.Context, q store.Querier, id string) (libraryRow, error) {
	r, err := scanLibrary(q.QueryRowContext(ctx, "SELECT "+libraryColumns+" FROM libraries l WHERE l.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return libraryRow{}, errLibraryNotFound(id)
	}
	return r, err
}

// GetLibrary returns a library that the viewer may see, or NOT_FOUND.
func (s *Service) GetLibrary(ctx context.Context, v Viewer, id string) (*fractalv1.Library, error) {
	if !v.Sees(id) {
		return nil, errLibraryNotFound(id)
	}
	r, err := readLibrary(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	return r.out, nil
}

// ListLibraries returns a page of the libraries that the viewer may see.
func (s *Service) ListLibraries(ctx context.Context, v Viewer, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.Library, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: libraryColumns},
		From:   filter.SQL{Text: "libraries l"},
		Where:  []filter.SQL{cond, v.Libraries("l.id")},
		Order:  order,
	}
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, n, err := store.Page(ctx, tx, q, after, size, scanLibrary)
		if err != nil {
			return err
		}
		next = n
		for _, r := range rows {
			out = append(out, r.out)
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return out, next, total, nil
}

// Directories returns the directories of every library. It is
// fsaccess.Options.LibraryDirectories.
func (s *Service) Directories(ctx context.Context) ([]string, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT d.value FROM libraries l, json_each(l.directories) d ORDER BY l.id")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func violation(kind, subject, description string) error {
	return apierr.FailedPrecondition(description, &errdetails.PreconditionFailure_Violation{
		Type: kind, Subject: subject, Description: description,
	})
}

const directoriesField = "library.directories"

// checkDirectories applies the path rules to the directories a library is to
// have and returns their canonical forms. Those it has already are kept as
// they are, so that a library whose drive is gone can still be edited.
func (s *Service) checkDirectories(ctx context.Context, wanted, have []string) ([]string, error) {
	if len(wanted) == 0 {
		return nil, apierr.InvalidField(directoriesField, "is required")
	}
	if len(wanted) > maxDirectories {
		return nil, apierr.InvalidField(directoriesField, "at most %d directories", maxDirectories)
	}
	var out []string
	for _, dir := range wanted {
		if !slices.Contains(have, dir) {
			canonical, err := s.checkDirectory(ctx, dir)
			if err != nil {
				return nil, err
			}
			dir = canonical
		}
		for _, other := range out {
			if fsaccess.Within(other, dir) || fsaccess.Within(dir, other) {
				return nil, apierr.InvalidField(directoriesField, "%q and %q overlap", other, dir)
			}
		}
		out = append(out, dir)
	}
	return out, nil
}

func (s *Service) checkDirectory(ctx context.Context, dir string) (string, error) {
	if err := fsaccess.CheckPath(directoriesField, dir); err != nil {
		return "", err
	}
	return fsaccess.Request(ctx, s.fs, "libraryDirectory\x00"+dir, func(ctx context.Context) (string, error) {
		report, err := s.fs.Inspect(ctx, directoriesField, dir, fractalv1.ValidateFilesystemPathRequest_LIBRARY, "")
		if err != nil {
			return "", err
		}
		switch {
		case report.Issue(fsaccess.IssueNotFound) != nil:
			return "", apierr.InvalidField(directoriesField, "%q does not exist", dir)
		case report.Issue(fsaccess.IssueNotADirectory) != nil:
			return "", apierr.InvalidField(directoriesField, "%q is not a directory", dir)
		case report.Issue(fsaccess.IssueNotReadable) != nil:
			return "", apierr.FailedPrecondition("the server cannot read " + strconv.Quote(dir))
		}
		for _, code := range []string{fsaccess.IssueNestedUnderStorageLocation, fsaccess.IssueContainsStorageLocation} {
			if i := report.Issue(code); i != nil {
				return "", violation(code, directoriesField, i.Message)
			}
		}
		return report.Canonical, nil
	})
}

func validateLibrary(l *fractalv1.Library) error {
	l.DisplayName = strings.TrimSpace(l.DisplayName)
	switch {
	case l.DisplayName == "":
		return apierr.InvalidField("library.displayName", "is required")
	case utf8.RuneCountInString(l.DisplayName) > 100 || strings.ContainsFunc(l.DisplayName, unicode.IsControl):
		return apierr.InvalidField("library.displayName", "must be at most 100 characters, without control characters")
	case l.ContentType != fractalv1.Library_MOVIES && l.ContentType != fractalv1.Library_TV_SHOWS:
		return apierr.InvalidField("library.contentType", "is required: MOVIES or TV_SHOWS")
	}
	if l.MetadataLanguage != "" {
		if _, err := language.Parse(l.MetadataLanguage); err != nil || len(l.MetadataLanguage) > 35 {
			return apierr.InvalidField("library.metadataLanguage", "is not a language code")
		}
	}
	return nil
}

func jsonStrings(list []string) (string, error) {
	if list == nil {
		list = []string{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

// CreateLibrary adds a library under the ID the client chose.
func (s *Service) CreateLibrary(ctx context.Context, id string, in *fractalv1.Library, validateOnly bool) (*fractalv1.Library, error) {
	if !store.ValidID(id) || id == "-" {
		return nil, apierr.InvalidField("id", "is required: 1 to 63 letters, digits, - or _, starting with a letter or digit")
	}
	l := &fractalv1.Library{
		Id: id, DisplayName: in.GetDisplayName(), ContentType: in.GetContentType(),
		Enabled: in.GetEnabled(), MetadataLanguage: in.GetMetadataLanguage(),
		ScanState: fractalv1.Library_IDLE,
	}
	if err := validateLibrary(l); err != nil {
		return nil, err
	}
	directories, err := s.checkDirectories(ctx, in.GetDirectories(), nil)
	if err != nil {
		return nil, internal(err)
	}
	l.Directories = directories
	encoded, err := jsonStrings(directories)
	if err != nil {
		return nil, internal(err)
	}
	now := s.now()
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		var existing string
		err := tx.QueryRowContext(ctx, "SELECT id FROM libraries WHERE id = ? COLLATE NOCASE", id).Scan(&existing)
		if err == nil {
			return apierr.AlreadyExists("library %q already exists", existing)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if validateOnly {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO libraries (id, display_name, content_type, directories, enabled,
			metadata_language, scan_state, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, l.DisplayName, int32(l.ContentType), encoded, l.Enabled, l.MetadataLanguage,
			int32(l.ScanState), now.UnixMicro(), now.UnixMicro())
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	l.CreateTime, l.UpdateTime = timestamppb.New(now), timestamppb.New(now)
	l.Etag = entityTag(id, now.UnixMicro(), 1)
	if !validateOnly {
		s.announceLibrary(fractalv1.Event_RESOURCE_CREATED, l)
	}
	return l, nil
}

// UpdateLibrary changes the fields of a library that mask names.
func (s *Service) UpdateLibrary(ctx context.Context, id string, in *fractalv1.Library, mask *fieldmaskpb.FieldMask,
	validateOnly bool,
) (*fractalv1.Library, error) {
	before, err := readLibrary(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	// The disk is looked at outside the transaction.
	wanted := proto.CloneOf(before.out)
	applied, err := codec.ApplyUpdate(wanted, in, mask)
	if err != nil {
		return nil, err
	}
	var directories []string
	if slices.Contains(applied, "directories") {
		if directories, err = s.checkDirectories(ctx, wanted.Directories, before.out.Directories); err != nil {
			return nil, internal(err)
		}
	}

	var out *fractalv1.Library
	var rescoped, changed bool
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		cur, err := readLibrary(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(cur.out.Etag, in.GetEtag()); err != nil {
			return err
		}
		next := proto.CloneOf(cur.out)
		if _, err := codec.ApplyUpdate(next, in, mask); err != nil {
			return err
		}
		if directories != nil {
			next.Directories = directories
		}
		if err := validateLibrary(next); err != nil {
			return err
		}
		out = next
		if proto.Equal(cur.out, next) {
			return nil
		}
		now := s.now()
		next.UpdateTime = timestamppb.New(now)
		next.Etag = entityTag(id, cur.createdUs, cur.revision+1)
		if validateOnly {
			return nil
		}
		encoded, err := jsonStrings(next.Directories)
		if err != nil {
			return err
		}
		changed, rescoped = true, !slices.Equal(cur.out.Directories, next.Directories)
		_, err = tx.ExecContext(ctx, `UPDATE libraries SET display_name = ?, directories = ?, enabled = ?,
			metadata_language = ?, revision = revision + 1, update_time = ? WHERE id = ?`,
			next.DisplayName, encoded, next.Enabled, next.MetadataLanguage, now.UnixMicro(), id)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	// A scan of the old directories must not decide what is missing.
	if rescoped {
		s.cancelScan(ctx, id)
	}
	if changed {
		s.announceLibrary(fractalv1.Event_RESOURCE_UPDATED, out)
	}
	return out, nil
}

// DeleteLibrary removes a library and its catalog entries. Source files are
// never touched.
func (s *Service) DeleteLibrary(ctx context.Context, id, etag string, validateOnly bool) error {
	if !validateOnly {
		s.cancelScan(ctx, id)
	}
	var (
		movies, shows []string
		after         func(context.Context)
	)
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		cur, err := readLibrary(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(cur.out.Etag, etag); err != nil {
			return err
		}
		if validateOnly {
			return nil
		}
		if movies, err = collect(ctx, tx, "SELECT id FROM items WHERE library_id = ? AND kind = 1 AND missing_since IS NULL",
			[]any{id}, scanID); err != nil {
			return err
		}
		if shows, err = collect(ctx, tx, "SELECT id FROM tv_shows WHERE library_id = ?", []any{id}, scanID); err != nil {
			return err
		}
		if after, err = s.deleteItems(ctx, tx, "SELECT id FROM items WHERE library_id = ?", id); err != nil {
			return err
		}
		// A user limited to this library keeps its ID in their list: an
		// emptied list would let them see everything.
		if _, err := tx.ExecContext(ctx, "DELETE FROM libraries WHERE id = ?", id); err != nil {
			return err
		}
		return prunePeople(ctx, tx)
	})
	if err != nil {
		return internal(err)
	}
	if !validateOnly {
		after(ctx)
		s.collectImages(ctx)
		s.publishRemovedItems(id, movies, shows)
		s.events.Publish(events.Event{
			Topics: []string{events.LibraryTopic(id), events.TopicLibraries}, Type: fractalv1.Event_RESOURCE_DELETED,
			ResourceType: "Library", ResourceID: id, LibraryID: id, Payload: &fractalv1.ResourceDeletedPayload{Id: id},
		})
	}
	return nil
}

func (s *Service) announceLibrary(typ fractalv1.Event_Type, l *fractalv1.Library) {
	s.wakeAutomation()
	s.events.Publish(libraryEvent(typ, l))
}

func libraryEvent(typ fractalv1.Event_Type, l *fractalv1.Library) events.Event {
	return events.Event{
		Topics: []string{events.LibraryTopic(l.Id), events.TopicLibraries}, Type: typ,
		ResourceType: "Library", ResourceID: l.Id, LibraryID: l.Id, Payload: l,
	}
}

// announceLookups publishes a library for its count of titles waiting to be
// looked up. Nothing about the library has changed, so the automation is left
// asleep and the progress of a scan still goes out.
func (s *Service) announceLookups(ctx context.Context, id string) {
	r, err := readLibrary(context.WithoutCancel(ctx), s.db.Reader(), id)
	if err != nil {
		return // deleted meanwhile
	}
	e := libraryEvent(fractalv1.Event_RESOURCE_UPDATED, r.out)
	e.KeepsProgress = true
	s.events.Publish(e)
}

// refreshLibrary announces a library as it is now.
func (s *Service) refreshLibrary(ctx context.Context, id string) {
	r, err := readLibrary(context.WithoutCancel(ctx), s.db.Reader(), id)
	if err != nil {
		return // deleted meanwhile
	}
	s.announceLibrary(fractalv1.Event_RESOURCE_UPDATED, r.out)
}

// cancelScan stops a scan of the library, if one is running.
func (s *Service) cancelScan(ctx context.Context, id string) {
	s.mu.Lock()
	op := s.scans[id]
	s.mu.Unlock()
	if op == "" {
		return
	}
	if err := s.ops.Cancel(ctx, operation.Scope{All: true}, op); err != nil {
		s.log.Debug("cancelling a scan", "library", id, "operation", op, "error", err)
	}
	if err := s.ops.Wait(ctx, op); err != nil {
		s.log.Debug("waiting for a scan to stop", "library", id, "operation", op, "error", err)
	}
}

// publishRemovedItems tells catalog subscribers what went with a library.
func (s *Service) publishRemovedItems(libraryID string, movies, shows []string) {
	for _, id := range movies {
		s.publishDeleted(movieTopics(id), "Movie", id, libraryID)
	}
	for _, id := range shows {
		s.publishDeleted(showTopics, "TvShow", id, libraryID)
	}
}
