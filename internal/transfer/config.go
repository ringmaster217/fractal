package transfer

// Configuration is imported through the services that own it, so that what
// they would refuse from a client they refuse from an archive too. What is
// refused is reported and left out.

import (
	"context"
	"database/sql"
	"errors"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
)

// readMessages reads a record file of one message on each line.
func readMessages[T proto.Message](dir, name string, blank func() T) ([]T, error) {
	var out []T
	err := read(dir, name, func(line []byte) error {
		m := blank()
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(line, m); err != nil {
			return badArchive("a record in %s.ndjson is not as expected", name)
		}
		out = append(out, m)
		return nil
	})
	return out, err
}

// outcome reports what a service refused, and returns what else went wrong.
func (r *importRun) outcome(what string, err error) error {
	if err == nil {
		return nil
	}
	var e *apierr.Error
	if errors.As(err, &e) && e.Code != code.Code_INTERNAL && e.Code != code.Code_UNKNOWN {
		r.note("%s: %s", what, e.Message)
		return nil
	}
	return err
}

func isNotFound(err error) bool {
	var e *apierr.Error
	return errors.As(err, &e) && e.Code == code.Code_NOT_FOUND
}

// apply creates a resource, or under REPLACE changes the one of its ID.
func (r *importRun) apply(name, what string, get, create, change func() error) error {
	err := get()
	switch {
	case isNotFound(err):
		err = create()
	case err != nil:
		return err
	case !r.replace():
		return nil
	default:
		err = change()
	}
	if err != nil {
		return r.outcome(what, err)
	}
	r.count(name)
	return nil
}

func mask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

// config imports settings, libraries, storage locations and profiles.
func (r *importRun) config(ctx context.Context) error {
	s, dry := r.s, r.record.ValidateOnly
	if r.has(fractalv1.Export_STORAGE_LOCATIONS) {
		list, err := readMessages(r.dir, "storageLocations", func() *fractalv1.StorageLocation { return &fractalv1.StorageLocation{} })
		if err != nil {
			return err
		}
		for _, in := range list {
			err := r.apply("storageLocations", "storage location "+in.Id,
				func() error { _, err := s.o.Locations.Get(ctx, in.Id); return err },
				func() error {
					_, err := s.o.Locations.Create(ctx, in.Id, &fractalv1.StorageLocation{
						DisplayName: in.DisplayName, Path: in.Path, Enabled: in.Enabled, IsDefault: in.IsDefault,
						ReservedBytes: in.ReservedBytes,
					}, dry)
					return err
				},
				// Where it is, is this server's to say.
				func() error {
					_, err := s.o.Locations.Update(ctx, in.Id, &fractalv1.StorageLocation{
						DisplayName: in.DisplayName, Enabled: in.Enabled, ReservedBytes: in.ReservedBytes,
					}, mask("display_name", "enabled", "reserved_bytes"), dry)
					return err
				})
			if err != nil {
				return err
			}
		}
	}
	if r.has(fractalv1.Export_LIBRARIES) {
		list, err := readMessages(r.dir, "libraries", func() *fractalv1.Library { return &fractalv1.Library{} })
		if err != nil {
			return err
		}
		for _, in := range list {
			writable := &fractalv1.Library{
				DisplayName: in.DisplayName, ContentType: in.ContentType, Directories: in.Directories, Enabled: in.Enabled,
				MetadataLanguage: in.MetadataLanguage,
			}
			err := r.apply("libraries", "library "+in.Id,
				func() error { _, err := s.o.Library.GetLibrary(ctx, catalog.Everything, in.Id); return err },
				func() error { _, err := s.o.Library.CreateLibrary(ctx, in.Id, writable, dry); return err },
				func() error {
					_, err := s.o.Library.UpdateLibrary(ctx, in.Id, writable,
						mask("display_name", "directories", "enabled", "metadata_language"), dry)
					if err == nil {
						return nil
					}
					if err := r.outcome("library "+in.Id+" keeps its directories", err); err != nil {
						return err
					}
					_, err = s.o.Library.UpdateLibrary(ctx, in.Id, writable, mask("display_name", "enabled", "metadata_language"), dry)
					return err
				})
			if err != nil {
				return err
			}
		}
	}
	if r.has(fractalv1.Export_TRANSCODE_PROFILES) {
		list, err := readMessages(r.dir, "transcodeProfiles", func() *fractalv1.TranscodeProfile { return &fractalv1.TranscodeProfile{} })
		if err != nil {
			return err
		}
		for _, in := range list {
			id := in.Id
			in.Id, in.Etag, in.CreateTime, in.UpdateTime, in.RenditionCount = "", "", nil, nil, 0
			err := r.apply("transcodeProfiles", "profile "+id,
				func() error { _, err := s.o.Profiles.Get(ctx, id); return err },
				func() error { _, err := s.o.Profiles.Create(ctx, id, in, dry); return err },
				func() error {
					_, err := s.o.Profiles.Update(ctx, id, func(cur *fractalv1.TranscodeProfile) error {
						keep := proto.CloneOf(cur)
						overwrite(cur, in)
						cur.Id, cur.Etag, cur.CreateTime, cur.UpdateTime = keep.Id, keep.Etag, keep.CreateTime, keep.UpdateTime
						cur.RenditionCount = keep.RenditionCount
						return nil
					}, dry)
					return err
				})
			if err != nil {
				return err
			}
		}
	}
	if r.has(fractalv1.Export_SETTINGS) {
		return r.settings(ctx)
	}
	return nil
}

// settings applies the settings. They exist on every server, so MERGE, where
// the destination wins, only fills in a TMDB key that is not set.
func (r *importRun) settings(ctx context.Context) error {
	list, err := readMessages(r.dir, "settings", func() *fractalv1.Settings { return &fractalv1.Settings{} })
	if err != nil || len(list) == 0 {
		return err
	}
	in := list[0]
	if !r.replace() && (in.TmdbApiKey == "" || r.s.o.Settings.TMDBAPIKey() != "") {
		return nil
	}
	_, err = r.s.o.Settings.Update(ctx, settings.UpdateOptions{ValidateOnly: r.record.ValidateOnly},
		func(_ *sql.Tx, cur *fractalv1.Settings) error {
			if !r.replace() {
				cur.TmdbApiKey = in.TmdbApiKey
				return nil
			}
			next := proto.CloneOf(in)
			if next.TmdbApiKey == "" {
				next.TmdbApiKey = cur.TmdbApiKey
			}
			// Where this server keeps its images is its own.
			if next.ImageCache != nil {
				next.ImageCache.Path = cur.GetImageCache().GetPath()
			}
			next.Etag, next.UpdateTime = cur.Etag, cur.UpdateTime
			overwrite(cur, next)
			return nil
		})
	if err != nil {
		return r.outcome("settings", err)
	}
	r.count("settings")
	return nil
}
