package transfer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	fetchTimeout = 10 * time.Minute
	maxSamples   = 100
	sourceField  = "importRecord.sourceUri"
)

// source checks a sourceUri and returns it parsed.
func (s *Service) source(ctx context.Context, uri string) (*url.URL, error) {
	if uri == "" {
		return nil, apierr.InvalidField(sourceField, "is required")
	}
	u, err := url.Parse(uri)
	if err != nil {
		return nil, apierr.InvalidField(sourceField, "is not a URI")
	}
	switch u.Scheme {
	case "http", "https":
		if u.Host == "" {
			return nil, apierr.InvalidField(sourceField, "names no host")
		}
	case "file":
		if (u.Host != "" && u.Host != "localhost") || u.Path == "" {
			return nil, apierr.InvalidField(sourceField, "must be file:///path")
		}
		if _, err := s.o.FS.Canonical(ctx, sourceField, filePath(u.Path)); err != nil {
			return nil, err
		}
	default:
		return nil, apierr.InvalidField(sourceField, "must be an http, https or file URI")
	}
	return u, nil
}

// filePath is the file that the path of a file URI names. On Windows the URI of
// C:\x is file:///C:/x, whose path has a slash too many.
func filePath(p string) string {
	if len(p) > 0 && filepath.VolumeName(p[1:]) != "" {
		p = p[1:]
	}
	if filepath.VolumeName(p) != "" {
		return filepath.FromSlash(p)
	}
	return p
}

// fetch puts the archive that u names at dest.
func (s *Service) fetch(ctx context.Context, u *url.URL, dest string) error {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	save := func(from io.Reader) error {
		out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(from, s.o.Limits.Download+1))
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		if n > s.o.Limits.Download {
			return apierr.FailedPrecondition(fmt.Sprintf("the archive is larger than %d bytes", s.o.Limits.Download))
		}
		return nil
	}
	if u.Scheme == "file" {
		// Resolved again: it may have moved since the request.
		real, err := s.o.FS.Canonical(ctx, sourceField, filePath(u.Path))
		if err != nil {
			return err
		}
		_, err = fsaccess.Do(ctx, s.o.FS.Background(), "import\x00"+real, real, fetchTimeout, func(context.Context) (struct{}, error) {
			info, err := os.Stat(real)
			if err != nil || !info.Mode().IsRegular() {
				return struct{}{}, apierr.FailedPrecondition("there is no file at the sourceUri")
			}
			f, err := os.Open(real)
			if err != nil {
				return struct{}{}, apierr.FailedPrecondition("the file at the sourceUri cannot be read")
			}
			defer func() { _ = f.Close() }()
			return struct{}{}, save(f)
		})
		return err
	}
	// Private addresses are allowed: the old server is often next door.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return apierr.FailedPrecondition("the sourceUri cannot be fetched")
	}
	client := &http.Client{Transport: &http.Transport{
		Proxy:       http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{Timeout: 30 * time.Second}).DialContext,
	}}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return apierr.FailedPrecondition("the sourceUri cannot be fetched")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return apierr.FailedPrecondition(fmt.Sprintf("fetching the sourceUri answered %d", resp.StatusCode))
	}
	return save(resp.Body)
}

// CreateImport starts an import and returns its operation, whose response is
// the Import. owner is whether the caller is the server's owner, whose account
// no one else may change.
func (s *Service) CreateImport(ctx context.Context, caller string, owner bool, in *fractalv1.Import) (*fractalv1.Operation, error) {
	uri, err := s.source(ctx, in.GetSourceUri())
	if err != nil {
		return nil, err
	}
	mode := in.GetMode()
	if mode != fractalv1.Import_MERGE && mode != fractalv1.Import_REPLACE {
		return nil, apierr.InvalidField("importRecord.mode", "must be MERGE or REPLACE")
	}
	scopes, err := s.checkScopes("importRecord.scopes", in.GetScopes())
	if err != nil {
		return nil, err
	}
	for _, local := range in.GetUserIdMapping() {
		if _, err := s.o.Auth.GetUser(ctx, s.db.Reader(), local); err != nil {
			return nil, apierr.InvalidField("importRecord.userIdMapping", "there is no user %q here", local)
		}
	}
	// What is stored and shown carries no password.
	shown := *uri
	shown.User = nil
	now := s.now()
	record := &fractalv1.Import{
		Id: store.NewID(store.PrefixImport), SourceUri: shown.String(), Mode: mode, Scopes: scopes,
		UserIdMapping: in.GetUserIdMapping(), ValidateOnly: in.GetValidateOnly(), State: fractalv1.Import_RUNNING,
		CreatedByUserId: caller, CreateTime: timestamppb.New(now),
	}
	value, err := protojson.Marshal(record)
	if err != nil {
		return nil, internal(err)
	}
	err = s.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO imports (id, value, state, created_by, create_time) VALUES (?, ?, ?, ?, ?)",
			record.Id, string(value), int32(record.State), caller, now.UnixMicro())
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return operation.Start(ctx, s.o.Operations, caller, &fractalv1.ImportMetadata{ImportId: record.Id},
		func(ctx context.Context, op *operation.Op[*fractalv1.ImportMetadata]) (*fractalv1.Import, error) {
			run := &importRun{s: s, record: record, caller: caller, owner: owner}
			err := run.run(ctx, uri)
			op.Update(func(m *fractalv1.ImportMetadata) {
				m.Matched, m.Unmatched, m.UnmatchedSamples = record.MatchedCount, record.UnmatchedCount, record.UnmatchedSamples
			})
			record.State, record.CompleteTime = fractalv1.Import_SUCCEEDED, timestamppb.New(s.now())
			if err != nil {
				record.State, record.Error = fractalv1.Import_FAILED, failureOf(err)
			}
			if serr := s.changeImport(ctx, record.Id, func(cur *fractalv1.Import) { overwrite(cur, record) }); serr != nil {
				return nil, errors.Join(err, serr)
			}
			if err != nil {
				return nil, err
			}
			return record, nil
		})
}

func (s *Service) changeImport(ctx context.Context, id string, change func(*fractalv1.Import)) error {
	return s.db.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		i, err := readImport(context.WithoutCancel(ctx), tx, id)
		if err != nil {
			return err
		}
		change(i)
		value, err := protojson.Marshal(i)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.WithoutCancel(ctx), "UPDATE imports SET value = ?, state = ? WHERE id = ?",
			string(value), int32(i.State), id)
		return err
	})
}

func readImport(ctx context.Context, q store.Querier, id string) (*fractalv1.Import, error) {
	var value string
	err := q.QueryRowContext(ctx, "SELECT value FROM imports WHERE id = ?", id).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("import %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	i := &fractalv1.Import{}
	return i, protojson.Unmarshal([]byte(value), i)
}

// GetImport returns an import.
func (s *Service) GetImport(ctx context.Context, id string) (*fractalv1.Import, error) {
	i, err := readImport(ctx, s.db.Reader(), id)
	return i, internal(err)
}

// ListImports returns a page of imports.
func (s *Service) ListImports(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	[]*fractalv1.Import, *filter.Cursor, int, error,
) {
	return list(ctx, s.db, "imports", cond, order, after, size, func() *fractalv1.Import { return &fractalv1.Import{} })
}

// importRun is one import as it goes.
type importRun struct {
	s      *Service
	record *fractalv1.Import
	dir    string
	caller string
	owner  bool
}

func (r *importRun) has(scope fractalv1.Export_Scope) bool {
	return len(r.record.Scopes) == 0 || slices.Contains(r.record.Scopes, scope)
}

func (r *importRun) replace() bool { return r.record.Mode == fractalv1.Import_REPLACE }

// count adds to the records that are, or would be, written.
func (r *importRun) count(name string) {
	if r.record.RecordCounts == nil {
		r.record.RecordCounts = map[string]int64{}
	}
	r.record.RecordCounts[name]++
}

// note reports something that was left out.
func (r *importRun) note(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if len(r.record.UnmatchedSamples) < maxSamples && !slices.Contains(r.record.UnmatchedSamples, text) {
		r.record.UnmatchedSamples = append(r.record.UnmatchedSamples, text)
	}
}

func (r *importRun) run(ctx context.Context, uri *url.URL) error {
	s := r.s
	s.importing.Lock()
	defer s.importing.Unlock()
	if err := os.MkdirAll(s.scratch(), 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(s.scratch(), "import-*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(tmp); err != nil {
			s.o.Log.Warn("removing an unpacked import", "error", err)
		}
	}()
	archive := filepath.Join(tmp, "archive")
	if err := s.fetch(ctx, uri, archive); err != nil {
		return err
	}
	r.dir = filepath.Join(tmp, "files")
	if err := os.Mkdir(r.dir, 0o700); err != nil {
		return err
	}
	if err := unpack(archive, r.dir, s.o.Limits); err != nil {
		return err
	}
	m, err := readManifest(r.dir)
	if err != nil {
		if v, ok := strings.CutPrefix(m.FormatVersion, "mediaserver-export-"); ok && len(v) < 10 {
			r.record.FormatVersion = m.FormatVersion
		}
		return err
	}
	r.record.FormatVersion = m.FormatVersion
	if err := r.config(ctx); err != nil {
		return err
	}
	return r.data(ctx)
}
