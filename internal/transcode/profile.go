package transcode

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

// ProfileOptions configures Profiles.
type ProfileOptions struct {
	Settings *settings.Service // required: Delete strips the ID from the default lists through it
	Now      func() time.Time  // nil = time.Now
}

// Profiles stores transcode profiles (spec section 7.8).
type Profiles struct {
	db       *store.DB
	settings *settings.Service
	nowFn    func() time.Time
	hook     ProfileChangedFunc
}

// NewProfiles returns the profile store on db.
func NewProfiles(db *store.DB, opts ProfileOptions) *Profiles {
	p := &Profiles{db: db, settings: opts.Settings, nowFn: opts.Now}
	if p.nowFn == nil {
		p.nowFn = time.Now
	}
	return p
}

func (p *Profiles) now() time.Time { return p.nowFn().Truncate(time.Microsecond) }

// ProfileListSchema is what ListTranscodeProfiles filters and sorts by.
var ProfileListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":          {Column: "p.id", Type: filter.String, Sortable: true, NotNull: true},
		"displayName": {Column: "p.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"kind":        {Column: "p.kind", Type: filter.Enum, Enum: fractalv1.TranscodeProfile_Kind(0).Descriptor(), Sortable: true, NotNull: true},
		"enabled":     {Column: "p.enabled", Type: filter.Bool},
		"createTime":  {Column: "p.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"updateTime":  {Column: "p.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"p.id"},
	DefaultOrder: "id",
}

const profileColumns = "p.id, p.display_name, p.description, p.enabled, p.kind, p.spec, p.revision, p.create_time, p.update_time, " +
	"(SELECT count(*) FROM renditions r WHERE r.profile_id = p.id)"

type rowScanner interface{ Scan(dest ...any) error }

// scanProfile reads the profileColumns into the resource.
func scanProfile(row rowScanner) (*fractalv1.TranscodeProfile, int64, error) {
	var (
		id, name, description, spec string
		enabled                     bool
		kind                        int32
		revision, created, updated  int64
		renditions                  int32
	)
	if err := row.Scan(&id, &name, &description, &enabled, &kind, &spec, &revision, &created, &updated, &renditions); err != nil {
		return nil, 0, err
	}
	// Unmarshal resets the message, so it comes first.
	out := &fractalv1.TranscodeProfile{}
	if err := protojson.Unmarshal([]byte(spec), out); err != nil {
		return nil, 0, fmt.Errorf("transcode profile %q: decoding its spec: %w", id, err)
	}
	out.Id, out.DisplayName, out.Description, out.Enabled = id, name, description, enabled
	out.Kind = fractalv1.TranscodeProfile_Kind(kind)
	out.CreateTime = timestamppb.New(time.UnixMicro(created).UTC())
	out.UpdateTime = timestamppb.New(time.UnixMicro(updated).UTC())
	out.Etag = profileETag(id, created, revision)
	out.RenditionCount = renditions
	return out, revision, nil
}

// profileETag is made of stored state. create_time is in it because the
// revision starts again at 1 when a profile is deleted and created anew: the
// etag of the old one must not fit the new one.
func profileETag(id string, createMicros, revision int64) string {
	return codec.ETag(id, strconv.FormatInt(createMicros, 10), strconv.FormatInt(revision, 10))
}

// specOf is the JSON of the fields of a profile that no column holds.
func specOf(p *fractalv1.TranscodeProfile) (string, error) {
	spec := &fractalv1.TranscodeProfile{
		Video:                        p.Video,
		Audio:                        p.Audio,
		AudioTracks:                  p.AudioTracks,
		Packaging:                    p.Packaging,
		SkipIfSourceSmaller:          p.SkipIfSourceSmaller,
		SkipIfSourceSdr:              p.SkipIfSourceSdr,
		DynamicRangeHandling:         p.DynamicRangeHandling,
		HardwareAccelerationOverride: p.HardwareAccelerationOverride,
		WorkerSelector:               p.WorkerSelector,
	}
	b, err := protojson.Marshal(spec)
	return string(b), err
}

func insertProfile(ctx context.Context, tx *sql.Tx, p *fractalv1.TranscodeProfile, now time.Time) error {
	spec, err := specOf(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		"INSERT INTO transcode_profiles (id, display_name, description, enabled, kind, spec, revision, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)",
		p.Id, p.DisplayName, p.Description, p.Enabled, int32(p.Kind), spec, now.UnixMicro(), now.UnixMicro())
	return err
}

func errNotFound(id string) error { return apierr.NotFound("transcode profile %q not found", id) }

func errExists(id string) error {
	return apierr.AlreadyExists("transcode profile %q already exists", id)
}

// Create adds a profile under the ID the client chose. With validateOnly it
// checks everything and writes nothing.
func (p *Profiles) Create(ctx context.Context, id string, in *fractalv1.TranscodeProfile, validateOnly bool) (*fractalv1.TranscodeProfile, error) {
	if err := ValidateProfileID(id); err != nil {
		return nil, err
	}
	pr := proto.CloneOf(in)
	pr.Id = id
	pr.RenditionCount, pr.CreateTime, pr.UpdateTime, pr.Etag = 0, nil, nil, ""
	normaliseProfile(pr)
	if err := validateProfile(pr); err != nil {
		return nil, err
	}
	now := p.now()
	after := func(context.Context) {}
	err := p.db.Write(ctx, func(tx *sql.Tx) error {
		// IDs are unique regardless of case.
		var existing string
		err := tx.QueryRowContext(ctx, "SELECT id FROM transcode_profiles WHERE id = ? COLLATE NOCASE", id).Scan(&existing)
		if err == nil {
			return errExists(existing)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if validateOnly {
			return nil
		}
		if err := insertProfile(ctx, tx, pr, now); err != nil {
			if store.IsUniqueViolation(err) {
				return errExists(id)
			}
			return err
		}
		after, err = p.changed(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	after(ctx)
	micros := now.UnixMicro()
	pr.CreateTime, pr.UpdateTime = timestamppb.New(now), timestamppb.New(now)
	pr.Etag = profileETag(id, micros, 1)
	return pr, nil
}

// Get returns one profile, or NOT_FOUND. The ID must match exactly.
func (p *Profiles) Get(ctx context.Context, id string) (*fractalv1.TranscodeProfile, error) {
	out, _, err := scanProfile(p.db.Reader().QueryRowContext(ctx, "SELECT "+profileColumns+" FROM transcode_profiles p WHERE p.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound(id)
	}
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	return out, nil
}

// List returns a page of profiles, the cursor of the next page (nil on the last
// one) and how many profiles match cond in all. cond and order come from
// ProfileListSchema.
func (p *Profiles) List(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	rows []*fractalv1.TranscodeProfile, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: profileColumns},
		From:   filter.SQL{Text: "transcode_profiles p"},
		Where:  []filter.SQL{cond},
		Order:  order,
	}
	err = p.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		rows, next, err = store.Page(ctx, tx, q, after, size, func(sc store.Scanner) (*fractalv1.TranscodeProfile, error) {
			out, _, err := scanProfile(sc)
			return out, err
		})
		if err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internalUnlessAPI(err)
	}
	return rows, next, total, nil
}

// Update changes a profile. fn gets the profile as a resource, with its etag, to
// check the etag and apply the change in place. The result is normalised and
// validated, and written only if it differs. With validateOnly nothing is
// written.
func (p *Profiles) Update(ctx context.Context, id string, fn func(cur *fractalv1.TranscodeProfile) error, validateOnly bool) (*fractalv1.TranscodeProfile, error) {
	var out *fractalv1.TranscodeProfile
	now := p.now()
	after := func(context.Context) {}
	err := p.db.Write(ctx, func(tx *sql.Tx) error {
		cur, revision, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM transcode_profiles p WHERE p.id = ?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound(id)
		}
		if err != nil {
			return err
		}
		created := cur.CreateTime.AsTime().UnixMicro()
		before := proto.CloneOf(cur)
		if err := fn(cur); err != nil {
			return err
		}
		cur.Id = id
		cur.RenditionCount, cur.CreateTime, cur.UpdateTime, cur.Etag = before.RenditionCount, before.CreateTime, before.UpdateTime, before.Etag
		normaliseProfile(cur)
		if err := validateProfile(cur); err != nil {
			return err
		}
		if proto.Equal(before, cur) {
			out = cur
			return nil
		}
		cur.UpdateTime = timestamppb.New(now)
		cur.Etag = profileETag(id, created, revision+1)
		out = cur
		if validateOnly {
			return nil
		}
		spec, err := specOf(cur)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx,
			"UPDATE transcode_profiles SET display_name = ?, description = ?, enabled = ?, spec = ?, revision = revision + 1, update_time = ? WHERE id = ?",
			cur.DisplayName, cur.Description, cur.Enabled, spec, now.UnixMicro(), id); err != nil {
			return err
		}
		after, err = p.changed(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	after(ctx)
	return out, nil
}

// Delete removes a profile, and its ID from both lists of default profiles, in
// one transaction. A stale etag is ABORTED; an empty one is not checked. With
// validateOnly nothing is deleted.
func (p *Profiles) Delete(ctx context.Context, id, etag string, validateOnly bool) error {
	after := func(context.Context) {}
	_, err := p.settings.Update(ctx, settings.UpdateOptions{ValidateOnly: validateOnly},
		func(tx *sql.Tx, cur *fractalv1.Settings) error {
			existing, _, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM transcode_profiles p WHERE p.id = ?", id))
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound(id)
			}
			if err != nil {
				return err
			}
			if err := codec.CheckETag(existing.Etag, etag); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM transcode_profiles WHERE id = ?", id); err != nil {
				return err
			}
			cur.Transcoding.DefaultProfileIds = slices.DeleteFunc(cur.Transcoding.DefaultProfileIds, func(s string) bool { return s == id })
			cur.Transcoding.DefaultAudioProfileIds = slices.DeleteFunc(cur.Transcoding.DefaultAudioProfileIds, func(s string) bool { return s == id })
			if validateOnly {
				return nil
			}
			after, err = p.changed(ctx, tx, id)
			return err
		})
	if err == nil {
		after(ctx)
	}
	return err
}

// ProfileChangedFunc is told, in the transaction that does it, that a profile
// was made, changed or deleted. What it returns runs after the commit.
type ProfileChangedFunc func(ctx context.Context, tx *sql.Tx, id string) (after func(context.Context), err error)

// OnChange registers fn. Call it before the service is used.
func (p *Profiles) OnChange(fn ProfileChangedFunc) { p.hook = fn }

func (p *Profiles) changed(ctx context.Context, tx *sql.Tx, id string) (func(context.Context), error) {
	if p.hook == nil {
		return func(context.Context) {}, nil
	}
	return p.hook(ctx, tx, id)
}

// CheckDefaultProfiles is settings.Options.Check for the default profile lists:
// each default video profile exists and is a VIDEO profile, and each default
// audio profile exists and is an AUDIO profile.
func CheckDefaultProfiles(ctx context.Context, q store.Querier, s *fractalv1.Settings) error {
	for _, l := range []struct {
		field string
		ids   []string
		kind  fractalv1.TranscodeProfile_Kind
	}{
		{"settings.transcoding.defaultProfileIds", s.GetTranscoding().GetDefaultProfileIds(), fractalv1.TranscodeProfile_VIDEO},
		{"settings.transcoding.defaultAudioProfileIds", s.GetTranscoding().GetDefaultAudioProfileIds(), fractalv1.TranscodeProfile_AUDIO},
	} {
		for _, id := range l.ids {
			var kind int32
			err := q.QueryRowContext(ctx, "SELECT kind FROM transcode_profiles WHERE id = ?", id).Scan(&kind)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.InvalidField(l.field, "%q is not a transcode profile", id)
			}
			if err != nil {
				return err
			}
			if fractalv1.TranscodeProfile_Kind(kind) != l.kind {
				return apierr.InvalidField(l.field, "%q is a %s profile: this list takes %s profiles", id, fractalv1.TranscodeProfile_Kind(kind), l.kind)
			}
		}
	}
	return nil
}

func internalUnlessAPI(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}
