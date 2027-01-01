package transcode

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/storage"
	"github.com/ringmaster217/fractal/internal/store"
)

// Locations says where output can go. storage.Service is one.
type Locations interface {
	Candidates(ctx context.Context, q store.Querier) ([]storage.Candidate, error)
	// Dir returns a location's directory once it is known to be the right one.
	Dir(ctx context.Context, id string) (string, error)
	Paths(ctx context.Context) ([]fsaccess.StoragePath, error)
}

// JobOptions configures Jobs.
type JobOptions struct {
	Settings  *settings.Service // required
	Locations Locations         // required
	DataDir   string            // where task logs are kept; required
	Events    *events.Hub       // nil tells nobody
	// ItemsChanged announces items whose playback information changed; nil
	// does not.
	ItemsChanged func(ctx context.Context, ids []string)
	// Markers keeps what detection finds; nil keeps nothing.
	Markers MarkerStore
	Log     *slog.Logger     // nil discards
	Now     func() time.Time // nil = time.Now
}

// Jobs stores transcode jobs and their tasks (spec section 8).
type Jobs struct {
	db           *store.DB
	settings     *settings.Service
	locations    Locations
	dataDir      string
	events       *events.Hub
	itemsChanged func(context.Context, []string)
	transcribed  func(context.Context, string)
	markers      MarkerStore
	log          *slog.Logger
	nowFn        func() time.Time

	// wake is closed, and replaced, when there may be work that there was not.
	wakeMu sync.Mutex
	wake   chan struct{}
}

// wakes returns a channel that is closed at the next change that could give a
// waiting worker something.
func (j *Jobs) wakes() <-chan struct{} {
	j.wakeMu.Lock()
	defer j.wakeMu.Unlock()
	return j.wake
}

func (j *Jobs) notify() {
	j.wakeMu.Lock()
	defer j.wakeMu.Unlock()
	close(j.wake)
	j.wake = make(chan struct{})
}

// SettingsChanged lets waiting workers see new concurrency caps.
func (j *Jobs) SettingsChanged(settings.Change) { j.notify() }

// OnTranscribed has f told of each item whose transcript is new. It is called
// before any work is done.
func (j *Jobs) OnTranscribed(f func(ctx context.Context, itemID string)) { j.transcribed = f }

// NewJobs returns the job store on db.
func NewJobs(db *store.DB, opts JobOptions) *Jobs {
	j := &Jobs{
		wake: make(chan struct{}),
		db:   db, settings: opts.Settings, locations: opts.Locations, dataDir: opts.DataDir, events: opts.Events,
		itemsChanged: opts.ItemsChanged, markers: opts.Markers, log: opts.Log, nowFn: opts.Now,
	}
	if j.log == nil {
		j.log = slog.New(slog.DiscardHandler)
	}
	if j.nowFn == nil {
		j.nowFn = time.Now
	}
	return j
}

func (j *Jobs) now() time.Time { return j.nowFn().Truncate(time.Microsecond) }

// Usage is what renditions take up and what the jobs that have not finished
// will write, by location. It is storage.Options.Usage.
func Usage(ctx context.Context, q store.Querier) (map[string]storage.Usage, error) {
	rows, err := q.QueryContext(ctx, `SELECT storage_location_id, sum(renditions), sum(used), sum(pending), sum(jobs) FROM (
		SELECT storage_location_id, 0 AS renditions, 0 AS used, estimated_output_bytes AS pending, 1 AS jobs
			FROM transcode_jobs WHERE state IN (1, 2)
		UNION ALL SELECT storage_location_id, 1, size_bytes, 0, 0 FROM renditions
		UNION ALL SELECT storage_location_id, 0, size_bytes, 0, 0 FROM trickplay_sets
		UNION ALL SELECT storage_location_id, 0, size_bytes, 0, 0 FROM transcripts
		) GROUP BY storage_location_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]storage.Usage{}
	for rows.Next() {
		var (
			id string
			u  storage.Usage
		)
		if err := rows.Scan(&id, &u.Renditions, &u.UsedBytes, &u.PendingBytes, &u.PendingJobs); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}

// JobListSchema is what ListTranscodeJobs and PurgeTranscodeJobs filter by.
var JobListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":                {Column: "j.id", Type: filter.String, Sortable: true, NotNull: true},
		"movieId":           {Column: "(CASE WHEN j.item_kind = 1 THEN j.item_id ELSE '' END)", Type: filter.String},
		"episodeId":         {Column: "(CASE WHEN j.item_kind = 2 THEN j.item_id ELSE '' END)", Type: filter.String},
		"state":             {Column: "j.state", Type: filter.Enum, Enum: fractalv1.TranscodeJob_State(0).Descriptor(), Sortable: true, NotNull: true},
		"priority":          {Column: "j.priority", Type: filter.Int, Sortable: true, NotNull: true},
		"batchId":           {Column: "j.batch_id", Type: filter.String},
		"creatorId":         {Column: "j.creator_id", Type: filter.String},
		"pinnedWorkerId":    {Column: "j.pinned_worker_id", Type: filter.String},
		"storageLocationId": {Column: "j.storage_location_id", Type: filter.String},
		"progressPercent":   {Column: "j.progress_percent", Type: filter.Int, Sortable: true, NotNull: true},
		"createTime":        {Column: "j.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"startTime":         {Column: "j.start_time", Type: filter.Timestamp, Sortable: true},
		"endTime":           {Column: "j.end_time", Type: filter.Timestamp, Sortable: true},
		"updateTime":        {Column: "j.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"j.id"},
	DefaultOrder: "createTime desc",
}

// TaskListSchema is what ListTranscodeTasks filters and sorts by.
var TaskListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":               {Column: "t.id", Type: filter.String, Sortable: true, NotNull: true},
		"type":             {Column: "t.type", Type: filter.Enum, Enum: fractalv1.TranscodeTask_Type(0).Descriptor(), Sortable: true, NotNull: true},
		"state":            {Column: "t.state", Type: filter.Enum, Enum: fractalv1.TranscodeTask_State(0).Descriptor(), Sortable: true, NotNull: true},
		"profileId":        {Column: "t.profile_id", Type: filter.String},
		"assignedWorkerId": {Column: "t.assigned_worker_id", Type: filter.String},
		"attemptCount":     {Column: "t.attempt_count", Type: filter.Int, Sortable: true, NotNull: true},
		"createTime":       {Column: "t.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"updateTime":       {Column: "t.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"t.job_id", "t.position"},
	DefaultOrder: "createTime",
}

const jobColumns = `j.id, j.item_id, j.item_kind, j.profile_ids, j.include_transcription, j.include_trickplay,
	j.include_marker_detection, j.storage_location_id, j.estimated_output_bytes, j.priority, j.state, j.pinned_worker_id,
	coalesce((SELECT w.enabled AND w.state IN (2, 3) FROM workers w WHERE w.id = j.pinned_worker_id), 0),
	j.progress_percent, j.task_count, j.succeeded_count, j.failed_count, j.skipped_count, j.error, j.batch_id, j.creator_id,
	j.create_time, j.start_time, j.end_time, j.update_time`

func stamp(us int64) *timestamppb.Timestamp { return timestamppb.New(time.UnixMicro(us).UTC()) }

func optionalStamp(us sql.NullInt64) *timestamppb.Timestamp {
	if !us.Valid {
		return nil
	}
	return stamp(us.Int64)
}

func decodeStatus(b []byte) (*statuspb.Status, error) {
	if b == nil {
		return nil, nil
	}
	st := &statuspb.Status{}
	return st, proto.Unmarshal(b, st)
}

// jobRow is a job and the item it is for, whose summary is added afterwards.
type jobRow struct {
	out    *fractalv1.TranscodeJob
	itemID string
}

func scanJob(sc store.Scanner) (jobRow, error) {
	var (
		out            fractalv1.TranscodeJob
		itemID         string
		kind           int
		profiles       string
		state          int32
		failure        []byte
		created, upd   int64
		started, ended sql.NullInt64
	)
	if err := sc.Scan(&out.Id, &itemID, &kind, &profiles, &out.IncludeTranscription, &out.IncludeTrickplay,
		&out.IncludeMarkerDetection, &out.StorageLocationId, &out.EstimatedOutputBytes, &out.Priority, &state, &out.PinnedWorkerId,
		&out.PinnedWorkerOnline, &out.ProgressPercent, &out.TaskCount, &out.SucceededTaskCount, &out.FailedTaskCount, &out.SkippedTaskCount, &failure,
		&out.BatchId, &out.CreatorId, &created, &started, &ended, &upd); err != nil {
		return jobRow{}, err
	}
	if err := json.Unmarshal([]byte(profiles), &out.ProfileIds); err != nil {
		return jobRow{}, err
	}
	if kind == 1 {
		out.Source = &fractalv1.TranscodeJob_MovieId{MovieId: itemID}
	} else {
		out.Source = &fractalv1.TranscodeJob_EpisodeId{EpisodeId: itemID}
	}
	out.State = fractalv1.TranscodeJob_State(state)
	var err error
	if out.Error, err = decodeStatus(failure); err != nil {
		return jobRow{}, err
	}
	out.CreateTime, out.StartTime, out.EndTime, out.UpdateTime = stamp(created), optionalStamp(started), optionalStamp(ended), stamp(upd)
	return jobRow{&out, itemID}, nil
}

// withSummaries adds what each job is for.
func withSummaries(ctx context.Context, q store.Querier, rows []jobRow) ([]*fractalv1.TranscodeJob, error) {
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.itemID
	}
	summaries, err := catalog.Summaries(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*fractalv1.TranscodeJob, len(rows))
	for i, r := range rows {
		r.out.SourceSummary = summaries[r.itemID]
		out[i] = r.out
	}
	return out, nil
}

func errJobNotFound(id string) error  { return apierr.NotFound("transcode job %q not found", id) }
func errTaskNotFound(id string) error { return apierr.NotFound("transcode task %q not found", id) }

// readJob returns a job the viewer may see, or NOT_FOUND.
func readJob(ctx context.Context, q store.Querier, v catalog.Viewer, id string) (*fractalv1.TranscodeJob, error) {
	where := filter.And(filter.SQL{Text: "j.id = ?", Args: []any{id}}, v.Libraries("j.library_id"))
	r, err := scanJob(q.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM transcode_jobs j WHERE "+where.Text, where.Args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errJobNotFound(id)
	}
	if err != nil {
		return nil, err
	}
	out, err := withSummaries(ctx, q, []jobRow{r})
	if err != nil {
		return nil, err
	}
	return out[0], nil
}

const taskColumns = `t.id, t.job_id, t.type, t.profile_id, t.profile_name, t.stream_index, t.spec, t.result, t.progress,
	t.output_path, t.state, t.skip_reason, t.assigned_worker_id, t.lease_id, t.lease_expire_time, t.dispatch_tier,
	t.attempt_count, t.max_attempts, t.error, t.log_path, t.create_time, t.start_time, t.end_time, t.update_time,
	t.hardware_from_server`

func (j *Jobs) scanTask(sc store.Scanner) (*fractalv1.TranscodeTask, error) {
	var (
		id, jobID, profileID, profileName, spec, result, progress, outputPath, skip, worker, lease, logPath string
		typ, stream, state, tier, attempts, maxAttempts                                                     int32
		failure                                                                                             []byte
		created, updated                                                                                    int64
		expires, started, ended                                                                             sql.NullInt64
		serverHardware                                                                                      bool
	)
	if err := sc.Scan(&id, &jobID, &typ, &profileID, &profileName, &stream, &spec, &result, &progress, &outputPath, &state, &skip,
		&worker, &lease, &expires, &tier, &attempts, &maxAttempts, &failure, &logPath, &created, &started, &ended, &updated,
		&serverHardware); err != nil {
		return nil, err
	}
	out := &fractalv1.TranscodeTask{}
	if err := protojson.Unmarshal([]byte(spec), out); err != nil {
		return nil, fmt.Errorf("task %s: decoding its spec: %w", id, err)
	}
	if serverHardware && fractalv1.TranscodeTask_State(state) == fractalv1.TranscodeTask_QUEUED {
		followServer(out, j.settings.Current().GetTranscoding())
	}
	if result != "{}" {
		output := &fractalv1.TranscodeTask{}
		if err := protojson.Unmarshal([]byte(result), output); err != nil {
			return nil, fmt.Errorf("task %s: decoding its result: %w", id, err)
		}
		proto.Merge(out, output)
	}
	if progress != "{}" {
		out.Progress = &fractalv1.Progress{}
		if err := protojson.Unmarshal([]byte(progress), out.Progress); err != nil {
			return nil, fmt.Errorf("task %s: decoding its progress: %w", id, err)
		}
	}
	out.Id, out.JobId, out.Type = id, jobID, fractalv1.TranscodeTask_Type(typ)
	out.ProfileId, out.ProfileDisplayName, out.SourceAudioStreamIndex = profileID, profileName, stream
	out.OutputPath, out.State, out.SkipReason = outputPath, fractalv1.TranscodeTask_State(state), skip
	out.AssignedWorkerId, out.LeaseId, out.LeaseExpireTime = worker, lease, optionalStamp(expires)
	out.DispatchTier = fractalv1.TranscodeTask_DispatchTier(tier)
	out.AttemptCount, out.MaxAttempts, out.LogPath = attempts, maxAttempts, logPath
	var err error
	if out.Error, err = decodeStatus(failure); err != nil {
		return nil, err
	}
	out.CreateTime, out.StartTime, out.EndTime, out.UpdateTime = stamp(created), optionalStamp(started), optionalStamp(ended), stamp(updated)
	return out, nil
}

const taskTables = "transcode_tasks t JOIN transcode_jobs j ON j.id = t.job_id"

// readTask returns a task of a job the viewer may see, or NOT_FOUND.
func (j *Jobs) readTask(ctx context.Context, q store.Querier, v catalog.Viewer, jobID, id string) (*fractalv1.TranscodeTask, error) {
	where := filter.And(filter.SQL{Text: "t.id = ? AND t.job_id = ?", Args: []any{id, jobID}}, v.Libraries("j.library_id"))
	out, err := j.scanTask(q.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM "+taskTables+" WHERE "+where.Text, where.Args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errTaskNotFound(id)
	}
	return out, err
}

func (j *Jobs) read(ctx context.Context, fn func(*sql.Tx) error) error {
	if err := j.db.Read(ctx, fn); err != nil {
		return internalUnlessAPI(err)
	}
	return nil
}

// Get returns one job.
func (j *Jobs) Get(ctx context.Context, v catalog.Viewer, id string) (out *fractalv1.TranscodeJob, err error) {
	err = j.read(ctx, func(tx *sql.Tx) error {
		out, err = readJob(ctx, tx, v, id)
		return err
	})
	return out, err
}

// List returns a page of jobs, the cursor of the next page and how many match
// in all. cond and order come from JobListSchema.
func (j *Jobs) List(ctx context.Context, v catalog.Viewer, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.TranscodeJob, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: jobColumns}, From: filter.SQL{Text: "transcode_jobs j"},
		Where: []filter.SQL{v.Libraries("j.library_id"), cond}, Order: order,
	}
	err = j.read(ctx, func(tx *sql.Tx) error {
		rows, n, err := store.Page(ctx, tx, q, after, size, scanJob)
		if err != nil {
			return err
		}
		next = n
		if total, err = store.Count(ctx, tx, q); err != nil {
			return err
		}
		out, err = withSummaries(ctx, tx, rows)
		return err
	})
	return out, next, total, err
}

// GetTask returns one task.
func (j *Jobs) GetTask(ctx context.Context, v catalog.Viewer, jobID, id string) (out *fractalv1.TranscodeTask, err error) {
	err = j.read(ctx, func(tx *sql.Tx) error {
		if out, err = j.readTask(ctx, tx, v, jobID, id); err != nil {
			return err
		}
		return j.explain(ctx, tx, out)
	})
	return out, err
}

// ListTasks returns a page of the tasks of a job, or of every job for "-".
// cond and order come from TaskListSchema.
func (j *Jobs) ListTasks(ctx context.Context, v catalog.Viewer, jobID string, cond filter.SQL, order filter.Order,
	after filter.Cursor, size int,
) (out []*fractalv1.TranscodeTask, next *filter.Cursor, total int, err error) {
	where := []filter.SQL{v.Libraries("j.library_id"), cond}
	if jobID != "-" {
		where = append(where, filter.SQL{Text: "t.job_id = ?", Args: []any{jobID}})
	}
	q := store.Query{Select: filter.SQL{Text: taskColumns}, From: filter.SQL{Text: taskTables}, Where: where, Order: order}
	err = j.read(ctx, func(tx *sql.Tx) error {
		if jobID != "-" {
			if _, err := readJob(ctx, tx, v, jobID); err != nil {
				return err
			}
		}
		var err error
		if out, next, err = store.Page(ctx, tx, q, after, size, j.scanTask); err != nil {
			return err
		}
		if err := j.explain(ctx, tx, out...); err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	return out, next, total, err
}

func column[T any](ctx context.Context, q store.Querier, query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		var v T
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func exists(ctx context.Context, q store.Querier, query string, args ...any) (bool, error) {
	var found bool
	err := q.QueryRowContext(ctx, "SELECT EXISTS ("+query+")", args...).Scan(&found)
	return found, err
}

func jsonOf(values []string) (string, error) {
	if values == nil {
		return "[]", nil
	}
	b, err := json.Marshal(slices.Clone(values))
	return string(b), err
}
