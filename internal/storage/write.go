package storage

// Create, Update and Delete. The order matters: path rules first (on the disk,
// without the mutex), then under the mutex the checks against the rows, then
// the marker, then the row, then a probe.

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const pathField = "storageLocation.path"

// violation is FAILED_PRECONDITION about subject, a field or a resource.
func violation(kind, subject, description string) error {
	return apierr.FailedPrecondition(description, &errdetails.PreconditionFailure_Violation{
		Type: kind, Subject: subject, Description: description,
	})
}

func errDirectoryTaken() error {
	return apierr.AlreadyExists("another storage location already uses this directory")
}

// checkPath applies the path rules to a path a location is to get, and returns
// its canonical form. except is the location being changed. With writeTest a
// file is written and removed.
func (s *Service) checkPath(ctx context.Context, path, except string, writeTest bool) (string, error) {
	if err := fsaccess.CheckPath(pathField, path); err != nil {
		return "", err
	}
	key := "storagePath\x00" + except + "\x00" + path
	if writeTest {
		key += "\x00write"
	}
	return fsaccess.Request(ctx, s.fs, key, func(ctx context.Context) (string, error) {
		report, err := s.fs.Inspect(ctx, pathField, path, fractalv1.ValidateFilesystemPathRequest_STORAGE_LOCATION, except)
		if err != nil {
			return "", err
		}
		if report.Issue(fsaccess.IssueNotFound) != nil {
			return "", apierr.InvalidField(pathField, "does not exist")
		}
		if report.Issue(fsaccess.IssueNotADirectory) != nil {
			return "", apierr.InvalidField(pathField, "is not a directory")
		}
		if report.Issue(fsaccess.IssueNotReadable) != nil || report.Issue(fsaccess.IssueNotWritable) != nil {
			return "", apierr.FailedPrecondition("the server needs to read and write the directory")
		}
		for _, code := range []string{fsaccess.IssueNestedUnderLibrary, fsaccess.IssueContainsLibrary} {
			if i := report.Issue(code); i != nil {
				return "", violation(code, pathField, i.Message)
			}
		}
		if report.Issue(fsaccess.IssueAlreadyStorageLocation) != nil {
			return "", errDirectoryTaken()
		}
		if i := report.Issue(fsaccess.IssueOverlapsStorageLocation); i != nil {
			return "", violation(i.Code, pathField, i.Message)
		}
		if writeTest {
			// access(2) does not see everything that stops a write.
			if err := writeProbe(report.Canonical); err != nil && !fsaccess.DiskFull(err) {
				e := apierr.FailedPrecondition("the server cannot write to the directory")
				e.Cause = err
				return "", e
			}
		}
		return report.Canonical, nil
	})
}

// checkOthers repeats by name, against the rows as they are now, the checks of
// checkPath that another change may since have made fail.
func checkOthers(rows []row, except, path string) error {
	for _, r := range rows {
		switch {
		case r.id == except:
		case r.path == path:
			return errDirectoryTaken()
		case fsaccess.Within(r.path, path) || fsaccess.Within(path, r.path):
			return violation(fsaccess.IssueOverlapsStorageLocation, pathField, "the path is inside a storage location or contains one")
		}
	}
	return nil
}

// validateFields checks what does not depend on the disk or other rows, and
// names the location after its ID if it has no name.
func validateFields(l *fractalv1.StorageLocation) error {
	l.DisplayName = strings.TrimSpace(l.DisplayName)
	if l.DisplayName == "" {
		l.DisplayName = l.Id
	}
	if utf8.RuneCountInString(l.DisplayName) > 100 || strings.ContainsFunc(l.DisplayName, unicode.IsControl) {
		return apierr.InvalidField("storageLocation.displayName", "must be at most 100 characters, without control characters")
	}
	if l.ReservedBytes < 0 {
		return apierr.InvalidField("storageLocation.reservedBytes", "must not be negative")
	}
	return nil
}

// bounded runs a marker write or removal. It does not stop when the caller
// goes away, so that what the database says and what is on disk agree.
func (s *Service) bounded(ctx context.Context, op, id, path string, fn func() error) error {
	_, err := fsaccess.Do(context.WithoutCancel(ctx), s.fs.Background(), op+"\x00"+id+"\x00"+path, path, s.fs.Timeouts().Marker,
		func(context.Context) (struct{}, error) { return struct{}{}, fn() })
	if errors.Is(err, fsaccess.ErrHung) || errors.Is(err, context.DeadlineExceeded) {
		return fsaccess.Unavailable()
	}
	return err
}

func (s *Service) putMarker(ctx context.Context, id, path string) error {
	err := s.bounded(ctx, "markerWrite", id, path, func() error { return writeMarker(path, id) })
	var e *apierr.Error
	if err == nil || errors.As(err, &e) {
		return err
	}
	e = apierr.FailedPrecondition("the server cannot write its marker file in the directory")
	e.Cause = err
	return e
}

// dropMarker removes a location's marker, as far as that can be done.
func (s *Service) dropMarker(ctx context.Context, id, path string) {
	if err := s.bounded(ctx, "markerRemove", id, path, func() error { return removeMarker(path, id) }); err != nil {
		s.log.Warn("removing a storage marker", "id", id, "path", path, "error", err)
	}
}

// clearDefault takes the default from whichever location has it.
// defaultID is the ID of the default location, or "".
func defaultID(ctx context.Context, tx *sql.Tx) (string, error) {
	var id string
	err := tx.QueryRowContext(ctx, "SELECT id FROM storage_locations WHERE is_default = 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

func clearDefault(ctx context.Context, tx *sql.Tx, now int64) error {
	_, err := tx.ExecContext(ctx,
		"UPDATE storage_locations SET is_default = 0, revision = revision + 1, update_time = ? WHERE is_default = 1", now)
	return err
}

// Create adds a location, with a new ID if id is "". With validateOnly it
// checks everything and writes nothing.
func (s *Service) Create(ctx context.Context, id string, in *fractalv1.StorageLocation, validateOnly bool) (*fractalv1.StorageLocation, error) {
	if id == "" {
		id = store.NewID(store.PrefixStorageLocation)
	} else if !store.ValidID(id) {
		return nil, apierr.InvalidField("id", "must be 1 to 63 letters, digits, - or _, starting with a letter or digit")
	}
	fields := &fractalv1.StorageLocation{Id: id, DisplayName: in.GetDisplayName(), ReservedBytes: in.GetReservedBytes()}
	if err := validateFields(fields); err != nil {
		return nil, err
	}
	path, err := s.checkPath(ctx, in.GetPath(), "", !validateOnly)
	if err != nil {
		return nil, err
	}
	r := row{
		id: id, displayName: fields.DisplayName, path: path, enabled: in.GetEnabled(), isDefault: in.GetIsDefault(),
		reserved: fields.ReservedBytes, revision: 1,
	}

	var demoted string // the default before this one
	probe, err := func() (*target, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		rows, err := allRows(ctx, s.db.Reader())
		if err != nil {
			return nil, err
		}
		for _, other := range rows {
			if other.id == id {
				return nil, errExists(id)
			}
		}
		if err := checkOthers(rows, id, path); err != nil {
			return nil, err
		}
		r.created = s.now().UnixMicro()
		r.updated = r.created
		if validateOnly {
			return nil, nil
		}
		if err := s.putMarker(ctx, id, path); err != nil {
			return nil, err
		}
		err = s.db.Write(ctx, func(tx *sql.Tx) error {
			if r.isDefault {
				var err error
				if demoted, err = defaultID(ctx, tx); err != nil {
					return err
				}
				if err := clearDefault(ctx, tx, r.updated); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx,
				"INSERT INTO storage_locations (id, display_name, path, enabled, is_default, reserved_bytes, revision, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
				r.id, r.displayName, r.path, r.enabled, r.isDefault, r.reserved, r.revision, r.created, r.updated)
			if store.IsUniqueViolation(err) {
				return errExists(id)
			}
			return err
		})
		if err != nil {
			s.dropMarker(ctx, id, path)
			return nil, err
		}
		t := s.renew(id, path)
		return &t, nil
	}()
	if err != nil {
		return nil, internal(err)
	}
	if probe != nil {
		// Always, so that the location does not stay without a state.
		s.probeOne(context.WithoutCancel(ctx), *probe)
	}
	if !validateOnly {
		s.announce(ctx, fractalv1.Event_RESOURCE_CREATED, id)
		if demoted != "" {
			s.announce(ctx, fractalv1.Event_RESOURCE_UPDATED, demoted)
		}
	}
	return s.resource(r, Usage{}), nil
}

func errExists(id string) error {
	return apierr.AlreadyExists("storage location %q already exists", id)
}

// Update changes the fields of a location that mask names to those of in.
//
// The path is checked and its marker written only when the mask is "path" alone
// (which re-adopts a directory, even the same one) or names a path that differs
// from the stored one. Any other update leaves the disk alone, so a location
// whose drive is gone can still be disabled.
func (s *Service) Update(ctx context.Context, id string, in *fractalv1.StorageLocation, mask *fieldmaskpb.FieldMask,
	validateOnly bool,
) (*fractalv1.StorageLocation, error) {
	before, err := readRow(ctx, s.db.Reader(), id)
	if err != nil {
		return nil, internal(err)
	}
	wanted := before.stored()
	applied, err := codec.ApplyUpdate(wanted, in, mask)
	if err != nil {
		return nil, err
	}
	if err := validateFields(wanted); err != nil {
		return nil, err
	}
	var pathNamed bool
	for _, p := range applied {
		pathNamed = pathNamed || p == "path"
	}
	reAdopt := pathNamed && len(mask.GetPaths()) == 1

	var (
		checked   string // a path that has passed the path rules
		respelled string // the canonical form of another spelling of the stored path
	)
	if pathNamed {
		switch {
		case reAdopt:
			checked, err = s.checkPath(ctx, wanted.Path, id, !validateOnly)
		case wanted.Path == before.path:
		default:
			var canonical string
			if canonical, err = s.fs.Canonical(ctx, pathField, wanted.Path); err != nil {
				break
			}
			if canonical == before.path {
				respelled = canonical
				break
			}
			checked, err = s.checkPath(ctx, wanted.Path, id, !validateOnly)
		}
		if err != nil {
			return nil, err
		}
	}

	var (
		after   row
		usage   map[string]Usage
		write   bool // the marker, for a new or re-adopted directory
		altered bool
		demoted string // the default before this one
	)
	probe, err := func() (*target, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Everything is applied to the row as it is now, so that a change made
		// meanwhile is not undone.
		cur, err := readRow(ctx, s.db.Reader(), id)
		if err != nil {
			return nil, err
		}
		if err := codec.CheckETag(cur.etag(), in.GetEtag()); err != nil {
			return nil, err
		}
		next := cur.stored()
		if _, err := codec.ApplyUpdate(next, in, mask); err != nil {
			return nil, err
		}
		if err := validateFields(next); err != nil {
			return nil, err
		}
		after = cur
		after.displayName, after.enabled, after.isDefault, after.reserved = next.DisplayName, next.Enabled, next.IsDefault, next.ReservedBytes
		switch {
		case !pathNamed:
		case checked != "":
			write = reAdopt || checked != cur.path
			after.path = checked
		case next.Path == cur.path || respelled == cur.path:
		default:
			return nil, apierr.Aborted("the storage location changed while its path was being checked; try again")
		}
		if write {
			rows, err := allRows(ctx, s.db.Reader())
			if err != nil {
				return nil, err
			}
			if err := checkOthers(rows, id, after.path); err != nil {
				return nil, err
			}
		}
		if usage, err = s.usage(ctx, s.db.Reader()); err != nil {
			return nil, err
		}
		changed := after != cur
		if changed {
			after.revision++
			after.updated = s.now().UnixMicro()
		}
		if validateOnly {
			return nil, nil
		}
		if write {
			if err := s.putMarker(ctx, id, after.path); err != nil {
				return nil, err
			}
		}
		altered = changed
		if changed {
			err = s.db.Write(ctx, func(tx *sql.Tx) error {
				if after.isDefault && !cur.isDefault {
					var err error
					if demoted, err = defaultID(ctx, tx); err != nil {
						return err
					}
					if err := clearDefault(ctx, tx, after.updated); err != nil {
						return err
					}
				}
				_, err := tx.ExecContext(ctx,
					"UPDATE storage_locations SET display_name = ?, path = ?, enabled = ?, is_default = ?, reserved_bytes = ?, revision = ?, update_time = ? WHERE id = ?",
					after.displayName, after.path, after.enabled, after.isDefault, after.reserved, after.revision, after.updated, id)
				if store.IsUniqueViolation(err) {
					return errDirectoryTaken()
				}
				return err
			})
			if err != nil {
				// A marker that was there before stays.
				if write && after.path != cur.path {
					s.dropMarker(ctx, id, after.path)
				}
				return nil, err
			}
		}
		if !write {
			return nil, nil
		}
		t := s.renew(id, after.path)
		return &t, nil
	}()
	if err != nil {
		return nil, internal(err)
	}
	if probe != nil {
		s.probeOne(context.WithoutCancel(ctx), *probe)
	}
	if altered {
		s.announce(ctx, fractalv1.Event_RESOURCE_UPDATED, id)
		if demoted != "" {
			s.announce(ctx, fractalv1.Event_RESOURCE_UPDATED, demoted)
		}
	}
	// A dry run of a new directory has nothing to say about its health.
	if validateOnly && write {
		return withUsage(after.stored(), usage[id]), nil
	}
	return s.resource(after, usage[id]), nil
}

// Delete removes a location, and its ID from the settings' default. It is
// refused while the location holds output, or while the settings place
// everything on it. A stale etag is ABORTED; an empty one is not checked.
// With validateOnly nothing is changed.
func (s *Service) Delete(ctx context.Context, id, etag string, validateOnly bool) error {
	path, err := func() (string, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var path string
		_, err := s.settings.Update(ctx, settings.UpdateOptions{ValidateOnly: validateOnly},
			func(tx *sql.Tx, cur *fractalv1.Settings) error {
				r, err := readRow(ctx, tx, id)
				if err != nil {
					return err
				}
				if err := codec.CheckETag(r.etag(), etag); err != nil {
					return err
				}
				usage, err := s.usage(ctx, tx)
				if err != nil {
					return err
				}
				if usage[id].Renditions > 0 || usage[id].UsedBytes > 0 {
					return violation("STORAGE_LOCATION_IN_USE", id, "the storage location still holds renditions or other output")
				}
				if usage[id].PendingJobs > 0 {
					return violation("STORAGE_LOCATION_IN_USE", id, "unfinished transcode jobs are placed on the storage location")
				}
				if cur.Transcoding.DefaultStorageLocationId == id {
					if cur.Transcoding.StoragePlacementPolicy == fractalv1.TranscodingSettings_FIXED {
						return violation("DEFAULT_STORAGE_LOCATION", id, "the settings place every job on this storage location")
					}
					cur.Transcoding.DefaultStorageLocationId = ""
				}
				path = r.path
				_, err = tx.ExecContext(ctx, "DELETE FROM storage_locations WHERE id = ?", id)
				return err
			})
		// A dry run is rolled back and returns no error: nothing is gone.
		if err != nil || validateOnly {
			return "", err
		}
		s.forget(id)
		return path, nil
	}()
	if err != nil {
		return internal(err)
	}
	// Outside the mutex: a dead drive must not hold up other changes.
	if path != "" {
		s.dropMarker(ctx, id, path)
		s.announce(ctx, fractalv1.Event_RESOURCE_DELETED, id)
	}
	return nil
}
