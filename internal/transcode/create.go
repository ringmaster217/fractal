package transcode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

func itoa(n int32) string { return strconv.Itoa(int(n)) }

const (
	maxBatch = 1000
	// maxInline is the most jobs a fan-out returns.
	maxInline = 100
	// replayFor is how long a request_id is remembered (spec section 2.13).
	replayFor = 12 * time.Hour
)

var errDryRun = errors.New("transcode: nothing is to be written")

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// idempotent runs fn in a write transaction, rolled back if dryRun. A request
// with a request_id is remembered in that transaction, so that a repeat, also
// after a restart, gets the first answer and does nothing.
func idempotent[T proto.Message](ctx context.Context, j *Jobs, scope, requestID string, dryRun bool, req proto.Message, out T,
	fn func(*sql.Tx, *changes) (T, error),
) (T, error) {
	var zero T
	var key []any
	var fingerprint [sha256.Size]byte
	if requestID != "" && !dryRun {
		id := strings.ToLower(requestID)
		if !uuidPattern.MatchString(id) {
			return zero, apierr.InvalidField("requestId", "must be a UUID")
		}
		plain := proto.Clone(req)
		m := plain.ProtoReflect()
		m.Clear(m.Descriptor().Fields().ByName("request_id"))
		data, err := proto.MarshalOptions{Deterministic: true}.Marshal(plain)
		if err != nil {
			return zero, apierr.Internal(err)
		}
		fingerprint = sha256.Sum256(data)
		key = []any{scope, string(m.Descriptor().FullName()), id}
	}
	var (
		result   T
		c        changes
		replayed bool
	)
	err := j.db.Write(ctx, func(tx *sql.Tx) error {
		now := j.now()
		if key != nil {
			if _, err := tx.ExecContext(ctx, "DELETE FROM request_replays WHERE create_time <= ?", now.Add(-replayFor).UnixMicro()); err != nil {
				return err
			}
			var stored, response []byte
			err := tx.QueryRowContext(ctx, "SELECT fingerprint, response FROM request_replays WHERE scope = ? AND method = ? AND request_id = ?",
				key...).Scan(&stored, &response)
			switch {
			case err == nil:
				if string(stored) != string(fingerprint[:]) {
					return apierr.InvalidField("requestId", "was already used for a different request")
				}
				replayed, result = true, out
				return proto.Unmarshal(response, out)
			case !errors.Is(err, sql.ErrNoRows):
				return err
			}
		}
		var err error
		if result, err = fn(tx, &c); err != nil {
			return err
		}
		if dryRun {
			return errDryRun
		}
		if key == nil {
			return nil
		}
		response, err := proto.Marshal(result)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO request_replays VALUES (?, ?, ?, ?, ?, ?)",
			append(key, fingerprint[:], response, now.UnixMicro())...)
		return err
	})
	switch {
	case errors.Is(err, errDryRun):
		return result, nil
	case err != nil:
		return zero, internalUnlessAPI(err)
	}
	if !replayed {
		j.publish(ctx, &c)
	}
	return result, nil
}

// creation is one transaction that makes jobs.
type creation struct {
	j        *Jobs
	tx       *sql.Tx
	c        *changes
	v        catalog.Viewer
	userID   string
	batchID  string
	settings *fractalv1.Settings
	placer   *placer
}

func (j *Jobs) creation(ctx context.Context, tx *sql.Tx, c *changes, v catalog.Viewer, userID string) (*creation, error) {
	st := j.settings.Current()
	candidates, err := j.locations.Candidates(ctx, tx)
	if err != nil {
		return nil, err
	}
	return &creation{
		j: j, tx: tx, c: c, v: v, userID: userID, settings: st,
		placer: &placer{settings: st.GetTranscoding(), candidates: candidates},
	}, nil
}

// insert places and writes a planned job and returns its ID.
func (n *creation) insert(ctx context.Context, r request, p *plannedJob) (string, error) {
	if r.priority < -100 || r.priority > 100 {
		return "", apierr.InvalidField(r.prefix+"priority", "must be -100 to 100")
	}
	estimate := p.estimate()
	location, err := n.placer.place(r.storageLocationID, r.prefix, estimate)
	if err != nil {
		return "", err
	}
	profiles, err := jsonOf(p.profileIDs)
	if err != nil {
		return "", err
	}
	id, now := store.NewID(store.PrefixJob), n.j.now().UnixMicro()
	kind := 2
	if p.item.Movie {
		kind = 1
	}
	if _, err := n.tx.ExecContext(ctx, `INSERT INTO transcode_jobs (id, item_id, item_kind, library_id, profile_ids,
		include_transcription, include_trickplay, include_marker_detection, storage_location_id, estimated_output_bytes, priority,
		state, batch_id, creator_id, create_time, update_time) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
		id, p.item.ID, kind, p.item.LibraryID, profiles, p.transcription, p.trickplay, p.markers, location, estimate, r.priority,
		n.batchID, n.userID, now, now); err != nil {
		return "", err
	}
	attempts := n.settings.GetTranscoding().GetDefaultTaskMaxAttempts()
	for i, t := range p.tasks {
		spec, err := protojson.Marshal(t.spec)
		if err != nil {
			return "", err
		}
		state, path := fractalv1.TranscodeTask_QUEUED, outputPath(p.item.ID, t)
		var ended sql.NullInt64
		if t.skip != "" {
			state, path, ended = fractalv1.TranscodeTask_SKIPPED, "", sql.NullInt64{Int64: now, Valid: true}
		}
		if _, err := n.tx.ExecContext(ctx, `INSERT INTO transcode_tasks (id, job_id, position, type, profile_id, profile_name,
			stream_index, spec, output_path, state, skip_reason, max_attempts, create_time, end_time, update_time, hardware_from_server)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID(store.PrefixTask), id, i, int32(t.typ), t.profileID, t.profileName, t.stream, string(spec), path, int32(state), t.skip,
			attempts, now, ended, now, t.serverHardware); err != nil {
			return "", err
		}
	}
	if err := n.j.recompute(ctx, n.tx, id, n.c); err != nil {
		return "", err
	}
	n.c.job(id, fractalv1.Event_RESOURCE_CREATED)
	return id, nil
}

func errNothingToDo() error {
	return apierr.FailedPrecondition("there is nothing to do", &errdetails.PreconditionFailure_Violation{
		Type: "NOTHING_TO_DO", Description: "no profile or task applies to this item",
	})
}

// create makes the job of one request and reads it back.
func (n *creation) create(ctx context.Context, r request) (*fractalv1.TranscodeJob, error) {
	p, err := plan(ctx, n.tx, n.settings, n.v, r)
	if err != nil {
		return nil, err
	}
	if len(p.tasks) == 0 {
		return nil, errNothingToDo()
	}
	id, err := n.insert(ctx, r, p)
	if err != nil {
		return nil, err
	}
	return readJob(ctx, n.tx, n.v, id)
}

// source returns the item a request names, which must be of the kind the
// field says.
func source(ctx context.Context, tx *sql.Tx, v catalog.Viewer, req *fractalv1.CreateTranscodeJobRequest, prefix string) (string, error) {
	id, movie := req.GetMovieId(), true
	if id == "" {
		id, movie = req.GetEpisodeId(), false
	}
	if id == "" {
		return "", apierr.InvalidField(prefix+"movieId", "a movieId or an episodeId is required")
	}
	item, err := catalog.LoadItem(ctx, tx, v, id)
	if err != nil {
		return "", err
	}
	if item.Movie != movie {
		return "", apierr.NotFound("item %q not found", id)
	}
	return id, nil
}

func fromCreate(itemID, prefix string, r *fractalv1.CreateTranscodeJobRequest) request {
	return request{
		itemID: itemID, prefix: prefix, profileIDs: r.ProfileIds, storageLocationID: r.StorageLocationId, priority: r.Priority,
		transcription: r.IncludeTranscription, trickplay: r.IncludeTrickplay, markers: r.IncludeMarkerDetection,
		override: r.TranscriptionOverride,
	}
}

// Create queues a job (spec section 8.5).
func (j *Jobs) Create(ctx context.Context, v catalog.Viewer, userID string, req *fractalv1.CreateTranscodeJobRequest,
) (*fractalv1.TranscodeJob, error) {
	return idempotent(ctx, j, userID, req.RequestId, req.ValidateOnly, req, &fractalv1.TranscodeJob{},
		func(tx *sql.Tx, c *changes) (*fractalv1.TranscodeJob, error) {
			n, err := j.creation(ctx, tx, c, v, userID)
			if err != nil {
				return nil, err
			}
			id, err := source(ctx, tx, v, req, "")
			if err != nil {
				return nil, err
			}
			return n.create(ctx, fromCreate(id, "", req))
		})
}

// BatchCreate queues all the jobs or none.
func (j *Jobs) BatchCreate(ctx context.Context, v catalog.Viewer, userID string, req *fractalv1.BatchCreateTranscodeJobsRequest,
) (*fractalv1.BatchCreateTranscodeJobsResponse, error) {
	if len(req.Requests) == 0 || len(req.Requests) > maxBatch {
		return nil, apierr.InvalidField("requests", "must hold 1 to %d requests", maxBatch)
	}
	return idempotent(ctx, j, userID, req.RequestId, req.ValidateOnly, req, &fractalv1.BatchCreateTranscodeJobsResponse{},
		func(tx *sql.Tx, c *changes) (*fractalv1.BatchCreateTranscodeJobsResponse, error) {
			n, err := j.creation(ctx, tx, c, v, userID)
			if err != nil {
				return nil, err
			}
			n.batchID = store.NewID(store.PrefixBatch)
			out := &fractalv1.BatchCreateTranscodeJobsResponse{}
			for i, r := range req.Requests {
				prefix := "requests[" + strconv.Itoa(i) + "]."
				id, err := source(ctx, tx, v, r, prefix)
				if err != nil {
					return nil, err
				}
				job, err := n.create(ctx, fromCreate(id, prefix, r))
				if err != nil {
					return nil, err
				}
				out.TranscodeJobs = append(out.TranscodeJobs, job)
			}
			return out, nil
		})
}

// TranscodeItem queues a job for one item. check, run in the transaction,
// is NOT_FOUND unless the path to the item holds.
func (j *Jobs) TranscodeItem(ctx context.Context, v catalog.Viewer, userID string, check func(*sql.Tx) error,
	req *fractalv1.TranscodeItemRequest,
) (*fractalv1.TranscodeJob, error) {
	r := request{
		itemID: req.ItemId, profileIDs: req.ProfileIds, storageLocationID: req.StorageLocationId, priority: req.Priority,
		transcription: req.IncludeTranscription, trickplay: req.IncludeTrickplay, markers: req.IncludeMarkerDetection,
		override: req.TranscriptionOverride,
	}
	return j.one(ctx, v, userID, req.RequestId, req.ValidateOnly, req, check, r)
}

// Transcribe queues a job that only transcribes.
func (j *Jobs) Transcribe(ctx context.Context, v catalog.Viewer, userID string, check func(*sql.Tx) error,
	req *fractalv1.TranscribeRequest,
) (*fractalv1.TranscodeJob, error) {
	yes, no := true, false
	r := request{
		itemID: req.ItemId, noProfiles: true, storageLocationID: req.StorageLocationId, priority: req.Priority,
		transcription: &yes, trickplay: &no, markers: &no, override: req.TranscriptionOverride,
	}
	return j.one(ctx, v, userID, req.RequestId, req.ValidateOnly, req, check, r)
}

func (j *Jobs) one(ctx context.Context, v catalog.Viewer, userID, requestID string, dryRun bool, req proto.Message,
	check func(*sql.Tx) error, r request,
) (*fractalv1.TranscodeJob, error) {
	return idempotent(ctx, j, userID, requestID, dryRun, req, &fractalv1.TranscodeJob{},
		func(tx *sql.Tx, c *changes) (*fractalv1.TranscodeJob, error) {
			if err := check(tx); err != nil {
				return nil, err
			}
			n, err := j.creation(ctx, tx, c, v, userID)
			if err != nil {
				return nil, err
			}
			return n.create(ctx, r)
		})
}

// FanOut is a request for jobs for many items.
type FanOut struct {
	// Request is the request as it came, path values set: what a request_id is
	// tied to.
	Request      proto.Message
	RequestID    string
	ValidateOnly bool
	SkipExisting bool
	// NoProfiles leaves the jobs without renditions.
	NoProfiles bool
	// Items returns the items, in the order their jobs are made.
	Items func(tx *sql.Tx) ([]string, error)
	// Common is what each job asks for.
	Common fractalv1.CreateTranscodeJobRequest
}

// covered reports whether what a task would make is there or on its way.
func covered(ctx context.Context, tx *sql.Tx, itemID string, t plannedTask) (bool, error) {
	if t.typ == fractalv1.TranscodeTask_RENDITION || t.typ == fractalv1.TranscodeTask_AUDIO_RENDITION {
		have, err := renditionsOf(ctx, tx, itemID)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(have, func(r rendition) bool { return r.profileID == t.profileID && r.stream == t.stream && !r.stale }) {
			return true, nil
		}
		return exists(ctx, tx, `SELECT 1 FROM transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id
			WHERE j.item_id = ? AND t.type = ? AND t.profile_id = ? AND t.stream_index = ? AND t.state IN (1, 2, 3)`,
			itemID, int32(t.typ), t.profileID, t.stream)
	}
	if t.typ == fractalv1.TranscodeTask_TRICKPLAY {
		current, err := trickplayCurrent(ctx, tx, itemID, t.spec.GetTrickplaySpec())
		if err != nil || current {
			return current, err
		}
		return exists(ctx, tx, `SELECT 1 FROM transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id
			WHERE j.item_id = ? AND t.type = ? AND t.state IN (1, 2, 3)`, itemID, int32(t.typ))
	}
	if t.typ == fractalv1.TranscodeTask_TRANSCRIPTION {
		current, err := exists(ctx, tx, `SELECT 1 FROM transcripts s JOIN items i ON i.id = s.item_id
			WHERE s.item_id = ? AND s.source_size = i.file_size AND s.source_mtime = i.file_mtime`, itemID)
		if err != nil || current {
			return current, err
		}
		return exists(ctx, tx, `SELECT 1 FROM transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id
			WHERE j.item_id = ? AND t.type = ? AND t.state IN (1, 2, 3)`, itemID, int32(t.typ))
	}
	if t.typ == fractalv1.TranscodeTask_MARKER_DETECTION {
		current, err := exists(ctx, tx, `SELECT 1 FROM marker_analyses a JOIN items i ON i.id = a.item_id
			WHERE a.item_id = ? AND a.source_size = i.file_size AND a.source_mtime = i.file_mtime`, itemID)
		if err != nil || current {
			return current, err
		}
		return exists(ctx, tx, `SELECT 1 FROM transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id
			WHERE j.item_id = ? AND t.type = ? AND t.state IN (1, 2, 3)`, itemID, int32(t.typ))
	}
	return false, nil
}

// remaining drops the tasks of a plan that have nothing left to do.
func remaining(ctx context.Context, tx *sql.Tx, p *plannedJob) error {
	var (
		kept                              []plannedTask
		profiles                          []string
		transcription, trickplay, markers bool
	)
	for _, t := range p.tasks {
		done, err := covered(ctx, tx, p.item.ID, t)
		if err != nil {
			return err
		}
		if done || t.skip != "" {
			continue
		}
		kept = append(kept, t)
		switch t.typ {
		case fractalv1.TranscodeTask_TRANSCRIPTION:
			transcription = true
		case fractalv1.TranscodeTask_TRICKPLAY:
			trickplay = true
		case fractalv1.TranscodeTask_MARKER_DETECTION:
			markers = true
		}
	}
	for _, id := range p.profileIDs {
		for _, t := range kept {
			if t.profileID == id {
				profiles = append(profiles, id)
				break
			}
		}
	}
	p.tasks, p.profileIDs = kept, profiles
	p.transcription, p.trickplay, p.markers = transcription, trickplay, markers
	return nil
}

// TranscodeMany queues a job for each item of a fan-out that has something to
// do, all or none.
func (j *Jobs) TranscodeMany(ctx context.Context, v catalog.Viewer, userID string, f *FanOut,
) (*fractalv1.TranscodeFanOutResponse, error) {
	return idempotent(ctx, j, userID, f.RequestID, f.ValidateOnly, f.Request, &fractalv1.TranscodeFanOutResponse{},
		func(tx *sql.Tx, c *changes) (*fractalv1.TranscodeFanOutResponse, error) {
			ids, err := f.Items(tx)
			if err != nil {
				return nil, err
			}
			n, err := j.creation(ctx, tx, c, v, userID)
			if err != nil {
				return nil, err
			}
			n.batchID = store.NewID(store.PrefixBatch)
			out := &fractalv1.TranscodeFanOutResponse{}
			for _, itemID := range ids {
				r := fromCreate(itemID, "", &f.Common)
				r.noProfiles = f.NoProfiles
				p, err := plan(ctx, tx, n.settings, v, r)
				if err != nil {
					return nil, err
				}
				if f.SkipExisting {
					if err := remaining(ctx, tx, p); err != nil {
						return nil, err
					}
				}
				if len(p.tasks) == 0 {
					continue
				}
				id, err := n.insert(ctx, r, p)
				if err != nil {
					return nil, err
				}
				out.JobsCreated++
				if len(out.TranscodeJobs) < maxInline {
					job, err := readJob(ctx, tx, v, id)
					if err != nil {
						return nil, err
					}
					out.TranscodeJobs = append(out.TranscodeJobs, job)
				}
			}
			if out.JobsCreated > 0 {
				out.BatchId = n.batchID
			}
			return out, nil
		})
}
