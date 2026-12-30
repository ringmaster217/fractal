package subtitles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// MaxInline is the most a subtitle given in JSON or fetched from a URL may
	// be, and MaxFile the most a file may be however it arrives.
	MaxInline = 2 << 20
	MaxFile   = 16 << 20

	maxOffset = 24 * time.Hour
)

// Options are a Service's dependencies.
type Options struct {
	DataDir    string
	FS         *fsaccess.FS      // required: files beside videos are read through it
	Settings   *settings.Service // required
	Operations *operation.Runner // required
	// Changed announces items whose tracks changed.
	Changed func(ctx context.Context, itemIDs []string)
	FFmpeg  string // the ffmpeg program; "" = "ffmpeg"
	Log     *slog.Logger
	Now     func() time.Time
	// Transcript returns the transcript of an item, NOT_FOUND if it has none.
	Transcript func(ctx context.Context, itemID string, movie bool) (*fractalv1.TranscriptContent, error)
	// Allow says what a sourceUri may be fetched from; nil = Public. Tests
	// allow their own servers.
	Allow func(netip.Addr) bool
}

// Service is the subtitle tracks.
type Service struct {
	db  *store.DB
	o   Options
	dir string

	mu       sync.Mutex
	aligning map[string]int // the tracks being aligned
}

// New returns a Service that keeps its files under o.DataDir.
func New(db *store.DB, o Options) *Service {
	if o.FFmpeg == "" {
		o.FFmpeg = "ffmpeg"
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Allow == nil {
		o.Allow = Public
	}
	if o.Changed == nil {
		o.Changed = func(context.Context, []string) {}
	}
	return &Service{db: db, o: o, dir: filepath.Join(o.DataDir, "subtitles"), aligning: map[string]int{}}
}

// Item names the movie or episode that a method is under.
type Item struct {
	ID    string
	Movie bool
}

func (i Item) path() string {
	if i.Movie {
		return "/v1/movies/" + i.ID
	}
	return "/v1/episodes/" + i.ID
}

// check is NOT_FOUND unless the item is of its kind and the viewer sees it.
func check(ctx context.Context, q store.Querier, v catalog.Viewer, item Item) (*catalog.Item, error) {
	found, err := catalog.LoadItem(ctx, q, v, item.ID)
	if err == nil && found.Movie != item.Movie {
		kind := "episode"
		if item.Movie {
			kind = "movie"
		}
		err = apierr.NotFound("%s %q not found", kind, item.ID)
	}
	return found, err
}

// track is a row of subtitle_tracks.
type track struct {
	id, itemID                     string
	movie                          bool
	language, label                string
	format, origin, streamIndex    int32
	sourcePath                     string
	sourceSize, sourceMtime        int64
	uploadedBy                     string
	forced, hearing, preset        bool
	enabled                        bool
	offset, anchor                 int64 // microseconds
	rate                           float64
	syncState                      int32
	alignment                      []byte
	cues                           int32
	size                           int64
	encoding                       string
	firstCue, lastCue              int64
	revision, createTime, modified int64
}

const columns = `s.id, s.item_id, i.kind = 1, s.language_code, s.display_label, s.format, s.origin, s.source_stream_index,
	s.source_file_path, s.source_size, s.source_mtime, s.uploaded_by_user_id, s.is_forced, s.is_hearing_impaired, s.is_default,
	s.enabled, s.offset_us, s.anchor_us, s.rate_factor, s.sync_state, s.last_alignment, s.cue_count, s.size_bytes,
	s.character_encoding, s.first_cue_us, s.last_cue_us, s.revision, s.create_time, s.update_time`

const tables = "subtitle_tracks s JOIN items i ON i.id = s.item_id"

func scanTrack(sc store.Scanner) (*track, error) {
	var t track
	return &t, sc.Scan(&t.id, &t.itemID, &t.movie, &t.language, &t.label, &t.format, &t.origin, &t.streamIndex,
		&t.sourcePath, &t.sourceSize, &t.sourceMtime, &t.uploadedBy, &t.forced, &t.hearing, &t.preset,
		&t.enabled, &t.offset, &t.anchor, &t.rate, &t.syncState, &t.alignment, &t.cues, &t.size,
		&t.encoding, &t.firstCue, &t.lastCue, &t.revision, &t.createTime, &t.modified)
}

func (t *track) timing() Timing {
	return Timing{
		Offset: time.Duration(t.offset) * time.Microsecond, Rate: t.rate, Anchor: time.Duration(t.anchor) * time.Microsecond,
	}
}

func (t *track) name() string {
	if t.label != "" {
		return t.label
	}
	return label(t.language, t.forced, t.hearing)
}

func (t *track) etag() string {
	return codec.ETag(t.id, strconv.FormatInt(t.createTime, 10), strconv.FormatInt(t.revision, 10))
}

func micros(us int64) *durationpb.Duration {
	return durationpb.New(time.Duration(us) * time.Microsecond)
}

func (t *track) message() (*fractalv1.SubtitleTrack, error) {
	item := Item{ID: t.itemID, Movie: t.movie}
	out := &fractalv1.SubtitleTrack{
		Id: t.id, LanguageCode: t.language, DisplayLabel: t.name(), Format: fractalv1.SubtitleTrack_Format(t.format),
		Origin: fractalv1.SubtitleTrack_Origin(t.origin), SourceStreamIndex: t.streamIndex, UploadedByUserId: t.uploadedBy,
		IsForced: t.forced, IsHearingImpaired: t.hearing, IsDefault: t.preset, Enabled: t.enabled,
		Timing:      &fractalv1.TimingAdjustment{Offset: micros(t.offset), RateFactor: t.rate, AnchorTime: micros(t.anchor)},
		SyncState:   fractalv1.SubtitleTrack_SyncState(t.syncState),
		ContentPath: item.path() + "/subtitles/" + t.id + "/content",
		CueCount:    t.cues, SizeBytes: t.size, CharacterEncoding: t.encoding,
		FirstCueTime: micros(t.firstCue), LastCueTime: micros(t.lastCue),
		CreateTime: timestamppb.New(time.UnixMicro(t.createTime)), UpdateTime: timestamppb.New(time.UnixMicro(t.modified)),
		Etag: t.etag(),
	}
	if t.origin == int32(fractalv1.SubtitleTrack_SIDECAR) {
		out.SourceFilePath = t.sourcePath
	}
	if t.movie {
		out.Item = &fractalv1.SubtitleTrack_MovieId{MovieId: t.itemID}
	} else {
		out.Item = &fractalv1.SubtitleTrack_EpisodeId{EpisodeId: t.itemID}
	}
	if t.alignment != nil {
		out.LastAlignment = &fractalv1.AlignmentResult{}
		if err := proto.Unmarshal(t.alignment, out.LastAlignment); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func errNotFound(id string) error { return apierr.NotFound("subtitle track %q not found", id) }

// load returns a track of an item.
func load(ctx context.Context, q store.Querier, itemID, id string) (*track, error) {
	t, err := scanTrack(q.QueryRowContext(ctx, "SELECT "+columns+" FROM "+tables+" WHERE s.id = ? AND s.item_id = ?", id, itemID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound(id)
	}
	return t, err
}

func internal(err error) error {
	if err == nil {
		return nil
	}
	return apierr.From(err)
}

// Get returns one track of an item.
func (s *Service) Get(ctx context.Context, v catalog.Viewer, item Item, id string) (*fractalv1.SubtitleTrack, error) {
	var out *fractalv1.SubtitleTrack
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		t, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		out, err = t.message()
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return s.show(out), nil
}

var listSchema = &filter.Schema{
	Fields:       map[string]filter.Field{"createTime": {Column: "s.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true}},
	Key:          []string{"s.id"},
	DefaultOrder: "createTime",
}

// List returns a page of an item's tracks, in the order they were made.
func (s *Service) List(ctx context.Context, v catalog.Viewer, item Item, after filter.Cursor, size int) (
	[]*fractalv1.SubtitleTrack, *filter.Cursor, int, error,
) {
	order, err := listSchema.Order("")
	if err != nil {
		return nil, nil, 0, apierr.Internal(err)
	}
	q := store.Query{
		Select: filter.SQL{Text: columns}, From: filter.SQL{Text: tables},
		Where: []filter.SQL{{Text: "s.item_id = ?", Args: []any{item.ID}}}, Order: order,
	}
	var (
		out   []*fractalv1.SubtitleTrack
		next  *filter.Cursor
		total int
	)
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		var rows []*track
		rows, next, err = store.Page(ctx, tx, q, after, size, scanTrack)
		if err != nil {
			return err
		}
		for _, t := range rows {
			m, err := t.message()
			if err != nil {
				return err
			}
			out = append(out, s.show(m))
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return out, next, total, nil
}

// invalidFile is the refusal of a file that cannot be read.
func invalidFile(field string, bad *ParseError) error {
	violation := &errdetails.BadRequest_FieldViolation{Field: field, Description: bad.Error()}
	if bad.Unsupported {
		violation.Reason = "UNSUPPORTED_FORMAT"
	}
	return &apierr.Error{
		Code: code.Code_INVALID_ARGUMENT, Message: field + ": " + bad.Error(),
		Details: []proto.Message{&errdetails.BadRequest{FieldViolations: []*errdetails.BadRequest_FieldViolation{violation}}},
	}
}

// languageCode reads a BCP-47 tag as a track keeps it.
func languageCode(field, value string) (string, error) {
	if strings.EqualFold(strings.TrimSpace(value), undetermined) {
		return undetermined, nil
	}
	if code := media.Language(value); code != "" {
		return code, nil
	}
	return "", apierr.InvalidField(field, "%q is not a BCP-47 language tag", value)
}

func labelText(field, value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > 200 || strings.ContainsFunc(value, func(r rune) bool { return r < ' ' }) {
		return "", apierr.InvalidField(field, "must be one line of at most 200 bytes")
	}
	return value, nil
}

// Upload adds a track from the file given: the multipart file, or else what
// the request holds or names.
func (s *Service) Upload(ctx context.Context, v catalog.Viewer, item Item, req *fractalv1.UploadSubtitleTrackRequest, file []byte) (
	*fractalv1.SubtitleTrack, error,
) {
	if _, err := check(ctx, s.db.Reader(), v, item); err != nil {
		return nil, internal(err)
	}
	if req.LanguageCode == "" {
		return nil, apierr.InvalidField("languageCode", "is required")
	}
	lang, err := languageCode("languageCode", req.LanguageCode)
	if err != nil {
		return nil, err
	}
	title, err := labelText("displayLabel", req.DisplayLabel)
	if err != nil {
		return nil, err
	}

	field, data := "file", file
	switch source := req.Source.(type) {
	case *fractalv1.UploadSubtitleTrackRequest_Content:
		field, data = "content", []byte(source.Content)
		if file != nil {
			return nil, apierr.InvalidField(field, "cannot be given with a file")
		}
		if len(data) > MaxInline {
			return nil, apierr.InvalidField(field, "is larger than 2 MiB; upload it as a file")
		}
	case *fractalv1.UploadSubtitleTrackRequest_SourceUri:
		field = "sourceUri"
		if file != nil {
			return nil, apierr.InvalidField(field, "cannot be given with a file")
		}
		data, err = fetch(ctx, httpClient(s.o.Allow), source.SourceUri, MaxInline)
		if err != nil {
			return nil, apierr.InvalidField(field, "%v", err)
		}
	default:
		if file == nil {
			return nil, apierr.InvalidField("content", "is required, or else sourceUri or a file")
		}
	}
	if len(data) > MaxFile {
		return nil, apierr.InvalidField(field, "is too large")
	}
	parsed, err := Parse(data, lang)
	if err != nil {
		var bad *ParseError
		if errors.As(err, &bad) {
			return nil, invalidFile(field, bad)
		}
		return nil, apierr.Internal(err)
	}

	t := &track{
		itemID: item.ID, language: lang, label: title, origin: int32(fractalv1.SubtitleTrack_UPLOADED),
		forced: req.IsForced, hearing: req.IsHearingImpaired, preset: req.IsDefault, uploadedBy: v.UserID,
	}
	if err := s.add(ctx, t, parsed, data, nil); err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	if req.AutoAlign {
		// Without a transcript the track stays as it came, to be aligned later.
		a, err := s.prepare(ctx, item, AlignOptions{Apply: true})
		if err == nil {
			_, err = s.startOne(ctx, v.UserID, item.ID, t.id, a)
		}
		if err != nil {
			s.o.Log.Info("not aligning an upload", "track", t.id, "error", err)
		}
	}
	return s.Get(ctx, v, item, t.id)
}

// measure records what a file holds on its track.
func (t *track) measure(f *File, size int) {
	first, last := f.Cues[0].Start, time.Duration(0)
	for _, c := range f.Cues {
		last = max(last, c.End)
	}
	t.format, t.encoding, t.cues, t.size = int32(f.Format), f.Encoding, int32(len(f.Cues)), int64(size)
	t.firstCue, t.lastCue = first.Microseconds(), last.Microseconds()
}

func (s *Service) file(id string) string { return filepath.Join(s.dir, id) }

// Path is where the file of a track is kept, for exports.
func (s *Service) Path(id string) string { return s.file(id) }

// Restore puts back the file of a track that an import is about to add, and
// Discard removes those of tracks that were not added after all.
func (s *Service) Restore(id string, data []byte) error { return s.write(id, data) }

// Discard removes the files of tracks that do not exist.
func (s *Service) Discard(ids ...string) { s.remove(ids...) }

// write puts a file in place in one step, so that it is never half there.
func (s *Service) write(id string, data []byte) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".incoming-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return os.Rename(tmp.Name(), s.file(id))
}

func (s *Service) remove(ids ...string) {
	for _, id := range ids {
		if err := os.Remove(s.file(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.o.Log.Warn("removing a subtitle file", "track", id, "error", err)
		}
	}
}

// add stores a new track and its file. keep, if given, is asked within the
// transaction whether the track is still wanted.
func (s *Service) add(ctx context.Context, t *track, f *File, data []byte, keep func(*sql.Tx) (bool, error)) error {
	t.id = store.NewID(store.PrefixSubtitle)
	t.measure(f, len(data))
	if err := s.write(t.id, data); err != nil {
		return err
	}
	now := s.o.Now().UnixMicro()
	added := false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if keep != nil {
			wanted, err := keep(tx)
			if err != nil || !wanted {
				return err
			}
		}
		if t.preset {
			if err := clearDefault(ctx, tx, t.itemID, t.language, now); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO subtitle_tracks (id, item_id, language_code, display_label, format, origin,
				source_stream_index, source_file_path, source_size, source_mtime, uploaded_by_user_id, is_forced,
				is_hearing_impaired, is_default, cue_count, size_bytes, character_encoding, first_cue_us, last_cue_us,
				create_time, update_time)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			t.id, t.itemID, t.language, t.label, t.format, t.origin, t.streamIndex, t.sourcePath, t.sourceSize, t.sourceMtime,
			t.uploadedBy, t.forced, t.hearing, t.preset, t.cues, t.size, t.encoding, t.firstCue, t.lastCue, now, now)
		added = err == nil
		return err
	})
	if !added {
		s.remove(t.id)
	}
	if store.IsForeignKeyViolation(err) {
		return apierr.NotFound("item %q not found", t.itemID)
	}
	return err
}

// clearDefault leaves no track of an item in a language marked as the default.
func clearDefault(ctx context.Context, tx *sql.Tx, itemID, lang string, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE subtitle_tracks SET is_default = 0, revision = revision + 1, update_time = ?
		WHERE item_id = ? AND language_code = ? AND is_default = 1`, now, itemID, lang)
	return err
}

var updatable = []string{
	"language_code", "display_label", "is_forced", "is_hearing_impaired", "is_default", "enabled",
	"timing", "timing.offset", "timing.rate_factor", "timing.anchor_time",
}

// Update changes what a track says of itself and when its cues show.
func (s *Service) Update(ctx context.Context, v catalog.Viewer, item Item, id string, in *fractalv1.SubtitleTrack,
	mask *fieldmaskpb.FieldMask,
) (*fractalv1.SubtitleTrack, error) {
	var out *fractalv1.SubtitleTrack
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		t, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(t.etag(), in.GetEtag()); err != nil {
			return err
		}
		next, err := t.message()
		if err != nil {
			return err
		}
		applied, err := codec.ApplyUpdate(next, in, mask)
		if err != nil {
			return err
		}
		timed := false
		for _, path := range applied {
			if !slices.Contains(updatable, path) {
				return apierr.InvalidField("updateMask", "%s cannot be changed", path)
			}
			switch path {
			case "language_code":
				if t.language, err = languageCode("subtitle.languageCode", next.LanguageCode); err != nil {
					return err
				}
			case "display_label":
				if t.label, err = labelText("subtitle.displayLabel", next.DisplayLabel); err != nil {
					return err
				}
			case "is_forced":
				t.forced = next.IsForced
			case "is_hearing_impaired":
				t.hearing = next.IsHearingImpaired
			case "is_default":
				t.preset = next.IsDefault
			case "enabled":
				t.enabled = next.Enabled
			default:
				timed = true
			}
		}
		now := s.o.Now().UnixMicro()
		if timed {
			if err := t.retime(next.Timing); err != nil {
				return err
			}
		}
		if t.preset && (slices.Contains(applied, "is_default") || slices.Contains(applied, "language_code")) {
			if err := clearDefault(ctx, tx, item.ID, t.language, now); err != nil {
				return err
			}
		}
		if err := save(ctx, tx, t, now); err != nil {
			return err
		}
		if t, err = load(ctx, tx, item.ID, id); err != nil {
			return err
		}
		out, err = t.message()
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return out, nil
}

// retime sets a track's timing by hand.
func (t *track) retime(timing *fractalv1.TimingAdjustment) error {
	offset, rate, anchor := timing.GetOffset().AsDuration(), timing.GetRateFactor(), timing.GetAnchorTime().AsDuration()
	if rate == 0 {
		rate = 1
	}
	switch {
	case offset < -maxOffset || offset > maxOffset:
		return apierr.InvalidField("subtitle.timing.offset", "must be within 24 hours either way")
	case !(rate >= 0.5 && rate <= 2):
		return apierr.InvalidField("subtitle.timing.rateFactor", "must be between 0.5 and 2")
	case anchor < 0 || anchor > maxOffset:
		return apierr.InvalidField("subtitle.timing.anchorTime", "must be between 0 and 24 hours")
	}
	t.offset, t.rate, t.anchor = offset.Microseconds(), rate, anchor.Microseconds()
	t.syncState = int32(fractalv1.SubtitleTrack_MANUAL)
	if t.offset == 0 && t.rate == 1 {
		t.syncState = int32(fractalv1.SubtitleTrack_UNADJUSTED)
	}
	return nil
}

func save(ctx context.Context, tx *sql.Tx, t *track, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE subtitle_tracks SET language_code = ?, display_label = ?, is_forced = ?,
			is_hearing_impaired = ?, is_default = ?, enabled = ?, offset_us = ?, rate_factor = ?, anchor_us = ?, sync_state = ?,
			revision = revision + 1, update_time = ? WHERE id = ?`,
		t.language, t.label, t.forced, t.hearing, t.preset, t.enabled, t.offset, t.rate, t.anchor, t.syncState, now, t.id)
	return err
}

// ResetTiming puts a track's cues back where its file has them.
func (s *Service) ResetTiming(ctx context.Context, v catalog.Viewer, item Item, id string) (*fractalv1.SubtitleTrack, error) {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		t, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		t.offset, t.rate, t.anchor = 0, 1, 0
		t.syncState = int32(fractalv1.SubtitleTrack_UNADJUSTED)
		return save(ctx, tx, t, s.o.Now().UnixMicro())
	})
	if err != nil {
		return nil, internal(err)
	}
	s.o.Changed(ctx, []string{item.ID})
	return s.Get(ctx, v, item, id)
}

// Delete removes a track. A scan does not bring it back.
func (s *Service) Delete(ctx context.Context, v catalog.Viewer, item Item, id, etag string) error {
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := check(ctx, tx, v, item); err != nil {
			return err
		}
		t, err := load(ctx, tx, item.ID, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(t.etag(), etag); err != nil {
			return err
		}
		if t.origin == int32(fractalv1.SubtitleTrack_EMBEDDED) || t.origin == int32(fractalv1.SubtitleTrack_SIDECAR) {
			if err := dismiss(ctx, tx, t); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM subtitle_tracks WHERE id = ?", id)
		return err
	})
	if err != nil {
		return internal(err)
	}
	s.remove(id)
	s.o.Changed(ctx, []string{item.ID})
	return nil
}

// dismiss keeps a scan from making a track of the same thing again.
func dismiss(ctx context.Context, tx *sql.Tx, t *track) error {
	_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO dismissed_subtitles
		(item_id, origin, source_stream_index, source_file_path, source_size, source_mtime) VALUES (?, ?, ?, ?, ?, ?)`,
		t.itemID, t.origin, t.streamIndex, t.sourcePath, t.sourceSize, t.sourceMtime)
	return err
}

// ItemsDeleting is a catalog.ItemsFunc: the rows go with their items, and the
// files after.
func (s *Service) ItemsDeleting(ctx context.Context, tx *sql.Tx, itemIDs []string) (func(context.Context), error) {
	var files []string
	for chunk := range slices.Chunk(itemIDs, 500) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		rows, err := tx.QueryContext(ctx, "SELECT id FROM subtitle_tracks WHERE item_id IN ("+
			strings.TrimSuffix(strings.Repeat("?, ", len(args)), ", ")+")", args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return nil, errors.Join(err, rows.Close())
			}
			files = append(files, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return nil, err
		}
	}
	return func(context.Context) { s.remove(files...) }, nil
}

// Format is how Content writes a track.
type Format string

// The formats of the content endpoint.
const (
	FormatWebVTT   Format = "WEBVTT"
	FormatSRT      Format = "SRT"
	FormatOriginal Format = "ORIGINAL"
)

// Content is a track as it is served.
type Content struct {
	Data     []byte
	Type     string
	Modified time.Time
}

var originalTypes = map[fractalv1.SubtitleTrack_Format]string{
	fractalv1.SubtitleTrack_SRT:    "application/x-subrip",
	fractalv1.SubtitleTrack_WEBVTT: "text/vtt; charset=utf-8",
	fractalv1.SubtitleTrack_ASS:    "text/x-ssa",
	fractalv1.SubtitleTrack_SSA:    "text/x-ssa",
	fractalv1.SubtitleTrack_TTML:   "application/ttml+xml",
}

// Content reads a track of an item, which the caller has been let see. An
// ORIGINAL is the file as it came; the others are UTF-8.
func (s *Service) Content(ctx context.Context, item Item, id string, format Format, applyTiming bool) (*Content, error) {
	t, err := load(ctx, s.db.Reader(), item.ID, id)
	if err == nil && t.movie != item.Movie {
		err = errNotFound(id)
	}
	if err != nil {
		return nil, internal(err)
	}
	data, err := os.ReadFile(s.file(t.id))
	if err != nil {
		return nil, apierr.Internal(fmt.Errorf("subtitle %s: %w", t.id, err))
	}
	out := &Content{Modified: time.UnixMicro(t.modified)}
	if format == FormatOriginal {
		out.Data, out.Type = data, originalTypes[fractalv1.SubtitleTrack_Format(t.format)]
		return out, nil
	}
	// The language tells the encoding, which it did when the file came.
	parsed, err := Parse(data, t.language)
	if err == nil && parsed.Encoding != t.encoding {
		parsed, err = reparse(data, t.encoding)
	}
	if err != nil {
		return nil, apierr.Internal(fmt.Errorf("subtitle %s: %w", t.id, err))
	}
	timing := Timing{}
	if applyTiming {
		timing = t.timing()
	}
	if format == FormatSRT {
		out.Data, out.Type = SRT(parsed.Cues, timing), "application/x-subrip; charset=utf-8"
	} else {
		out.Data, out.Type = WebVTT(parsed.Cues, timing), "text/vtt; charset=utf-8"
	}
	return out, nil
}

// TextTrack is an enabled track, as a manifest lists it.
type TextTrack struct {
	ID, Language, Label             string
	Forced, HearingImpaired, Preset bool
	Revision                        int64
	Modified                        time.Time
}

// TextTracks are the tracks a manifest of an item is to hold.
func (s *Service) TextTracks(ctx context.Context, itemID string) ([]TextTrack, error) {
	rows, err := s.db.Reader().QueryContext(ctx,
		"SELECT "+columns+" FROM "+tables+" WHERE s.item_id = ? AND s.enabled = 1 ORDER BY s.is_default DESC, s.language_code, s.create_time, s.id",
		itemID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []TextTrack
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, TextTrack{
			ID: t.id, Language: t.language, Label: t.name(), Forced: t.forced, HearingImpaired: t.hearing, Preset: t.preset,
			Revision: t.revision, Modified: time.UnixMicro(t.modified),
		})
	}
	return out, rows.Err()
}
