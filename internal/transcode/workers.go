package transcode

// Workers and the pools they enroll in (spec sections 9.1 to 9.4).

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// The prefixes of the credentials of the worker plane (spec section 2.2).
const (
	enrollmentPrefix   = "wet_"
	registrationPrefix = "wrt_"
	// WorkerTokenPrefix is what auth sends to Workers.Authenticate.
	WorkerTokenPrefix = "wtk_"
)

func newToken(prefix string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Workers manages workers and pools.
type Workers struct {
	jobs *Jobs
	db   *store.DB
	// started is when the server came up: workers that were connected then are
	// given time to call again.
	started time.Time

	// stop is closed to send home the workers that are waiting for work.
	stop     chan struct{}
	stopOnce sync.Once

	finalizing sync.Mutex // one set of files is moved into place at a time
}

// NewWorkers returns the worker store that goes with jobs.
func NewWorkers(jobs *Jobs) *Workers {
	return &Workers{jobs: jobs, db: jobs.db, started: jobs.now(), stop: make(chan struct{})}
}

func (w *Workers) now() time.Time { return w.jobs.now() }

func (w *Workers) heartbeatInterval() time.Duration {
	return w.jobs.settings.Current().GetWorkers().GetHeartbeatInterval().AsDuration()
}

// missed is how long without a heartbeat before a worker counts as gone.
func (w *Workers) missed() time.Duration { return 3 * w.heartbeatInterval() }

// write runs fn in a write transaction and announces what it changed.
func (w *Workers) write(ctx context.Context, fn func(*sql.Tx, *changes) error) error {
	var c changes
	err := w.db.Write(ctx, func(tx *sql.Tx) error {
		c = changes{}
		return fn(tx, &c)
	})
	if err != nil {
		return internalUnlessAPI(err)
	}
	w.publish(ctx, &c)
	return nil
}

func (w *Workers) publish(ctx context.Context, c *changes) {
	w.jobs.publish(ctx, c)
	hub := w.jobs.events
	if hub == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	for id, typ := range c.workers {
		var payload proto.Message = &fractalv1.ResourceDeletedPayload{Id: id}
		if typ != fractalv1.Event_RESOURCE_DELETED {
			worker, err := w.readWorker(ctx, w.db.Reader(), id)
			if err != nil {
				continue // deleted meanwhile
			}
			payload = worker
		}
		hub.Publish(events.Event{
			Topics: []string{events.WorkerTopic(id), events.TopicWorkers}, Type: typ,
			ResourceType: "Worker", ResourceID: id, Payload: payload,
		})
	}
	for id, typ := range c.pools {
		var payload proto.Message = &fractalv1.ResourceDeletedPayload{Id: id}
		if typ != fractalv1.Event_RESOURCE_DELETED {
			pool, err := readPool(ctx, w.db.Reader(), id)
			if err != nil {
				continue
			}
			payload = pool.out
		}
		hub.Publish(events.Event{
			Topics: []string{events.WorkerPoolTopic(id)}, Type: typ,
			ResourceType: "WorkerPool", ResourceID: id, Payload: payload,
		})
	}
}

// The limits on what workers and administrators say about workers.
const (
	maxTasksLimit = 64
	maxGrace      = 7 * 24 * time.Hour
)

var labelKey = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,63}$`)

func checkName(field string, s *string) error {
	*s = strings.TrimSpace(*s)
	if utf8.RuneCountInString(*s) > 200 || strings.ContainsFunc(*s, unicode.IsControl) {
		return apierr.InvalidField(field, "must be at most 200 characters, without control characters")
	}
	return nil
}

func checkLabels(field string, labels map[string]string) error {
	if len(labels) > 64 {
		return apierr.InvalidField(field, "at most 64 labels")
	}
	for k, v := range labels {
		if !labelKey.MatchString(k) || utf8.RuneCountInString(v) > 200 || strings.ContainsFunc(v, unicode.IsControl) {
			return apierr.InvalidField(field, "%q is not a label: keys are 1 to 63 of A-Z a-z 0-9 . _ / -", k)
		}
	}
	return nil
}

func checkMaxTasks(field string, n int32) error {
	if n < 0 || n > maxTasksLimit {
		return apierr.InvalidField(field, "must be 0 to %d", maxTasksLimit)
	}
	return nil
}

func checkClientID(id string) error {
	if !store.ValidID(id) || id == "-" || id == "me" {
		return apierr.InvalidField("id", "must be 1 to 63 letters, digits, - or _, starting with a letter or digit")
	}
	return nil
}

func labelsJSON(labels map[string]string) (string, error) {
	if len(labels) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(labels)
	return string(b), err
}

func protoString(m proto.Message) (string, error) {
	b, err := protojson.Marshal(m)
	return string(b), err
}

func protoParse(s string, m proto.Message) error {
	return (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(s), m)
}

// addStats adds the counts of one into another.
func addStats(into, from *fractalv1.WorkerStats) {
	seconds := into.GetTotalMediaDuration().AsDuration()
	busy := into.GetTotalProcessingTime().AsDuration()
	into.TasksSucceeded += from.GetTasksSucceeded()
	into.TasksFailed += from.GetTasksFailed()
	into.LeasesExpired += from.GetLeasesExpired()
	into.BytesWritten += from.GetBytesWritten()
	seconds += from.GetTotalMediaDuration().AsDuration()
	busy += from.GetTotalProcessingTime().AsDuration()
	into.TotalMediaDuration, into.TotalProcessingTime = durationpb.New(seconds), durationpb.New(busy)
	if busy > 0 {
		into.AverageSpeedFactor = seconds.Seconds() / busy.Seconds()
	}
}

// PoolListSchema is what ListWorkerPools filters and sorts by.
var PoolListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":          {Column: "p.id", Type: filter.String, Sortable: true, NotNull: true},
		"displayName": {Column: "p.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"enabled":     {Column: "p.enabled", Type: filter.Bool, Sortable: true, NotNull: true},
		"maxWorkers":  {Column: "p.max_workers", Type: filter.Int, Sortable: true, NotNull: true},
		"createTime":  {Column: "p.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
		"updateTime":  {Column: "p.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"p.id"},
	DefaultOrder: "id",
}

// WorkerListSchema is what ListWorkers filters and sorts by.
var WorkerListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"id":          {Column: "w.id", Type: filter.String, Sortable: true, NotNull: true},
		"displayName": {Column: "w.display_name", Type: filter.String, Sortable: true, NotNull: true},
		"workerClass": {Column: "w.class", Type: filter.Enum, Enum: fractalv1.Worker_Class(0).Descriptor(), Sortable: true, NotNull: true},
		"poolId":      {Column: "w.pool_id", Type: filter.String, Sortable: true, NotNull: true},
		"state":       {Column: "w.state", Type: filter.Enum, Enum: fractalv1.Worker_State(0).Descriptor(), Sortable: true, NotNull: true},
		"enabled":     {Column: "w.enabled", Type: filter.Bool, Sortable: true, NotNull: true},
		"hostname":    {Column: "w.hostname", Type: filter.String, Sortable: true, NotNull: true},
		"version":     {Column: "w.version", Type: filter.String},
		"capabilities.accelerators.backend": {
			Column: "json_extract(a.value, '$.backend')", Type: filter.EnumName,
			Enum: fractalv1.HardwareAccelerationSettings_Backend(0).Descriptor(),
			List: &filter.List{From: "json_each(w.capabilities, '$.accelerators') AS a", Member: true},
		},
		"registerTime":      {Column: "w.register_time", Type: filter.Timestamp, Sortable: true},
		"lastHeartbeatTime": {Column: "w.last_heartbeat_time", Type: filter.Timestamp, Sortable: true},
		"createTime":        {Column: "w.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
	},
	Key:          []string{"w.id"},
	DefaultOrder: "id",
}

// Pools.

type poolRow struct {
	out                          *fractalv1.WorkerPool
	tokenHash, oldHash           string
	oldExpire, revision, created int64
}

const poolColumns = `p.id, p.display_name, p.enabled, p.token_hash, p.token_prefix, p.token_expire_time, p.old_token_hash,
	p.old_expire_time, p.max_workers, p.registration_ttl, p.default_labels, p.default_max_tasks, p.lifetime_workers, p.stats,
	p.capabilities, p.last_enrollment_time, p.revision, p.create_time, p.update_time,
	(SELECT count(*) FROM workers w WHERE w.pool_id = p.id),
	(SELECT json_group_array(json(w.stats)) FROM workers w WHERE w.pool_id = p.id)`

func scanPool(sc store.Scanner) (poolRow, error) {
	var (
		r                                  = poolRow{out: &fractalv1.WorkerPool{}}
		expires, enrolled                  sql.NullInt64
		ttl, updated                       int64
		labels, stats, capabilities, alive string
	)
	o := r.out
	if err := sc.Scan(&o.Id, &o.DisplayName, &o.Enabled, &r.tokenHash, &o.EnrollmentTokenPrefix, &expires, &r.oldHash,
		&r.oldExpire, &o.MaxWorkers, &ttl, &labels, &o.DefaultMaxConcurrentTasks, &o.LifetimeWorkerCount, &stats,
		&capabilities, &enrolled, &r.revision, &r.created, &updated, &o.ActiveWorkerCount, &alive); err != nil {
		return r, err
	}
	if err := json.Unmarshal([]byte(labels), &o.DefaultLabels); err != nil {
		return r, err
	}
	o.AggregateStats = &fractalv1.WorkerStats{}
	if err := protoParse(stats, o.AggregateStats); err != nil {
		return r, err
	}
	var live []json.RawMessage
	if err := json.Unmarshal([]byte(alive), &live); err != nil {
		return r, err
	}
	for _, s := range live {
		var one fractalv1.WorkerStats
		if err := protoParse(string(s), &one); err != nil {
			return r, err
		}
		addStats(o.AggregateStats, &one)
	}
	if capabilities != "{}" {
		o.LastKnownCapabilities = &fractalv1.WorkerCapabilities{}
		if err := protoParse(capabilities, o.LastKnownCapabilities); err != nil {
			return r, err
		}
	}
	if ttl > 0 {
		o.RegistrationTtl = durationpb.New(time.Duration(ttl) * time.Microsecond)
	}
	o.EnrollmentTokenExpireTime, o.LastEnrollmentTime = optionalStamp(expires), optionalStamp(enrolled)
	o.CreateTime, o.UpdateTime = stamp(r.created), stamp(updated)
	o.Etag = codec.ETag(o.Id, strconv.FormatInt(r.created, 10), strconv.FormatInt(r.revision, 10))
	return r, nil
}

func errPoolNotFound(id string) error   { return apierr.NotFound("worker pool %q not found", id) }
func errWorkerNotFound(id string) error { return apierr.NotFound("worker %q not found", id) }

func readPool(ctx context.Context, q store.Querier, id string) (poolRow, error) {
	r, err := scanPool(q.QueryRowContext(ctx, "SELECT "+poolColumns+" FROM worker_pools p WHERE p.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, errPoolNotFound(id)
	}
	return r, err
}

func validatePool(p *fractalv1.WorkerPool, now time.Time) error {
	if err := checkName("workerPool.displayName", &p.DisplayName); err != nil {
		return err
	}
	if p.DisplayName == "" {
		return apierr.InvalidField("workerPool.displayName", "is required")
	}
	if p.MaxWorkers < 0 {
		return apierr.InvalidField("workerPool.maxWorkers", "must not be negative")
	}
	if ttl := p.RegistrationTtl.AsDuration(); p.RegistrationTtl != nil && ttl != 0 && (ttl < 10*time.Second || ttl > 24*time.Hour) {
		return apierr.InvalidField("workerPool.registrationTtl", "must be 10s to 24h, or unset for the setting")
	}
	if t := p.EnrollmentTokenExpireTime; t != nil && !t.AsTime().After(now) {
		return apierr.InvalidField("workerPool.enrollmentTokenExpireTime", "must be in the future")
	}
	if err := checkLabels("workerPool.defaultLabels", p.DefaultLabels); err != nil {
		return err
	}
	return checkMaxTasks("workerPool.defaultMaxConcurrentTasks", p.DefaultMaxConcurrentTasks)
}

func optionalMicros(t interface{ AsTime() time.Time }, set bool) sql.NullInt64 {
	if !set {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.AsTime().UnixMicro(), Valid: true}
}

// CreatePool adds an enabled pool. Its enrollment token is in the response and
// nowhere else.
func (w *Workers) CreatePool(ctx context.Context, id string, in *fractalv1.WorkerPool, validateOnly bool,
) (*fractalv1.WorkerPool, error) {
	if err := checkClientID(id); err != nil {
		return nil, err
	}
	p := proto.CloneOf(in)
	if p == nil {
		p = &fractalv1.WorkerPool{}
	}
	if err := validatePool(p, w.now()); err != nil {
		return nil, err
	}
	labels, err := labelsJSON(p.DefaultLabels)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	token := newToken(enrollmentPrefix)
	var out *fractalv1.WorkerPool
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		if taken, err := exists(ctx, tx, "SELECT 1 FROM worker_pools WHERE id = ? COLLATE NOCASE", id); err != nil {
			return err
		} else if taken {
			return apierr.AlreadyExists("worker pool %q already exists", id)
		}
		if validateOnly {
			out = p
			out.Id, out.Enabled = id, true
			return nil
		}
		now := w.now().UnixMicro()
		expires := optionalMicros(p.EnrollmentTokenExpireTime, p.EnrollmentTokenExpireTime != nil)
		if _, err := tx.ExecContext(ctx, `INSERT INTO worker_pools (id, display_name, enabled, token_hash, token_prefix,
			token_expire_time, max_workers, registration_ttl, default_labels, default_max_tasks, create_time, update_time)
			VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, id, p.DisplayName, tokenHash(token), token[:12], expires,
			p.MaxWorkers, p.RegistrationTtl.AsDuration().Microseconds(), labels, p.DefaultMaxConcurrentTasks, now, now); err != nil {
			return err
		}
		c.pool(id, fractalv1.Event_RESOURCE_CREATED)
		r, err := readPool(ctx, tx, id)
		out = r.out
		return err
	})
	if err != nil {
		return nil, err
	}
	if !validateOnly {
		out = proto.CloneOf(out)
		out.EnrollmentToken = token
	}
	return out, nil
}

// GetPool returns one pool.
func (w *Workers) GetPool(ctx context.Context, id string) (*fractalv1.WorkerPool, error) {
	r, err := readPool(ctx, w.db.Reader(), id)
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	return r.out, nil
}

// ListPools returns a page of pools. cond and order come from PoolListSchema.
func (w *Workers) ListPools(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.WorkerPool, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: poolColumns}, From: filter.SQL{Text: "worker_pools p"},
		Where: []filter.SQL{cond}, Order: order,
	}
	err = w.db.Read(ctx, func(tx *sql.Tx) error {
		rows, n, err := store.Page(ctx, tx, q, after, size, scanPool)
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
		return nil, nil, 0, internalUnlessAPI(err)
	}
	return out, next, total, nil
}

// UpdatePool changes a pool. change applies the request to it.
func (w *Workers) UpdatePool(ctx context.Context, id string, change func(cur *fractalv1.WorkerPool) error, validateOnly bool,
) (out *fractalv1.WorkerPool, err error) {
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		r, err := readPool(ctx, tx, id)
		if err != nil {
			return err
		}
		next := proto.CloneOf(r.out)
		if err := change(next); err != nil {
			return err
		}
		check := proto.CloneOf(next)
		// An expiry that has passed may stay as it is.
		if check.EnrollmentTokenExpireTime.AsTime().Equal(r.out.EnrollmentTokenExpireTime.AsTime()) {
			check.EnrollmentTokenExpireTime = nil
		}
		if err := validatePool(check, w.now()); err != nil {
			return err
		}
		next.DisplayName = check.DisplayName
		out = next
		if proto.Equal(r.out, next) || validateOnly {
			return nil
		}
		labels, err := labelsJSON(next.DefaultLabels)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE worker_pools SET display_name = ?, enabled = ?, token_expire_time = ?,
			max_workers = ?, registration_ttl = ?, default_labels = ?, default_max_tasks = ?, revision = revision + 1,
			update_time = ? WHERE id = ?`,
			next.DisplayName, next.Enabled, optionalMicros(next.EnrollmentTokenExpireTime, next.EnrollmentTokenExpireTime != nil),
			next.MaxWorkers, next.RegistrationTtl.AsDuration().Microseconds(), labels, next.DefaultMaxConcurrentTasks,
			w.now().UnixMicro(), id); err != nil {
			return err
		}
		c.pool(id, fractalv1.Event_RESOURCE_UPDATED)
		r, err = readPool(ctx, tx, id)
		out = r.out
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func inUse(kind, subject, description string) error {
	return apierr.FailedPrecondition(description, &errdetails.PreconditionFailure_Violation{
		Type: kind, Subject: subject, Description: description,
	})
}

// DeletePool removes a pool. With force its workers are drained.
func (w *Workers) DeletePool(ctx context.Context, id, etag string, force bool) error {
	return w.write(ctx, func(tx *sql.Tx, c *changes) error {
		r, err := readPool(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(r.out.Etag, etag); err != nil {
			return err
		}
		workers, err := column[string](ctx, tx, "SELECT id FROM workers WHERE pool_id = ?", id)
		if err != nil {
			return err
		}
		if len(workers) > 0 && !force {
			return inUse("POOL_IN_USE", id, "the pool has workers: delete with force to drain them")
		}
		for _, worker := range workers {
			if _, err := tx.ExecContext(ctx, "UPDATE workers SET draining = 1 WHERE id = ?", worker); err != nil {
				return err
			}
			if err := w.refresh(ctx, tx, worker, c); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM worker_pools WHERE id = ?", id); err != nil {
			return err
		}
		c.pool(id, fractalv1.Event_RESOURCE_DELETED)
		return nil
	})
}

func checkGrace(seconds int32) (time.Duration, error) {
	d := time.Duration(seconds) * time.Second
	if d < 0 || d > maxGrace {
		return 0, apierr.InvalidField("graceSeconds", "must be 0 to %d", int(maxGrace.Seconds()))
	}
	return d, nil
}

// RotatePoolToken gives a pool a new enrollment token. The old one enrolls for
// graceSeconds more.
func (w *Workers) RotatePoolToken(ctx context.Context, id string, graceSeconds int32) (*fractalv1.WorkerPool, error) {
	grace, err := checkGrace(graceSeconds)
	if err != nil {
		return nil, err
	}
	token := newToken(enrollmentPrefix)
	var out *fractalv1.WorkerPool
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		r, err := readPool(ctx, tx, id)
		if err != nil {
			return err
		}
		now := w.now()
		old, until := "", int64(0)
		if grace > 0 {
			old, until = r.tokenHash, now.Add(grace).UnixMicro()
		}
		// An expiry that has passed would make the new token useless.
		if _, err := tx.ExecContext(ctx, `UPDATE worker_pools SET token_hash = ?, token_prefix = ?, old_token_hash = ?,
			old_expire_time = ?, token_expire_time = CASE WHEN token_expire_time > ? THEN token_expire_time END,
			revision = revision + 1, update_time = ? WHERE id = ?`,
			tokenHash(token), token[:12], old, until, now.UnixMicro(), now.UnixMicro(), id); err != nil {
			return err
		}
		c.pool(id, fractalv1.Event_RESOURCE_UPDATED)
		r, err = readPool(ctx, tx, id)
		out = r.out
		return err
	})
	if err != nil {
		return nil, err
	}
	out = proto.CloneOf(out)
	out.EnrollmentToken = token
	return out, nil
}

// Workers.

const workerColumns = `w.id, w.display_name, w.class, w.pool_id, w.builtin, w.enabled, w.state, w.capabilities, w.labels,
	w.admin_max_tasks, w.reported_max_tasks, w.version, w.hostname, w.ip_address, w.stats, w.registered, w.register_time,
	w.last_heartbeat_time, w.revision, w.create_time, w.update_time,
	(SELECT json_group_array(t.lease_id) FROM transcode_tasks t
		WHERE t.assigned_worker_id = w.id AND t.lease_id != '' AND t.state IN (2, 3)),
	(SELECT count(*) FROM transcode_jobs j WHERE j.pinned_worker_id = w.id),
	coalesce((SELECT p.registration_ttl FROM worker_pools p WHERE p.id = w.pool_id), 0)`

func (w *Workers) scanWorker(sc store.Scanner) (*fractalv1.Worker, error) {
	var (
		o                           = &fractalv1.Worker{}
		class, state                int32
		admin, reported             int32
		capabilities, labels, stats string
		leases                      string
		registered                  bool
		registerTime, heartbeat     sql.NullInt64
		revision, created, updated  int64
		ttl                         int64
	)
	if err := sc.Scan(&o.Id, &o.DisplayName, &class, &o.PoolId, &o.IsBuiltinWorker, &o.Enabled, &state, &capabilities, &labels,
		&admin, &reported, &o.Version, &o.Hostname, &o.IpAddress, &stats, &registered, &registerTime, &heartbeat,
		&revision, &created, &updated, &leases, &o.PinnedJobCount, &ttl); err != nil {
		return nil, err
	}
	o.WorkerClass, o.State = fractalv1.Worker_Class(class), fractalv1.Worker_State(state)
	if capabilities != "{}" {
		o.Capabilities = &fractalv1.WorkerCapabilities{}
		if err := protoParse(capabilities, o.Capabilities); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal([]byte(labels), &o.Labels); err != nil {
		return nil, err
	}
	o.Stats = &fractalv1.WorkerStats{}
	if err := protoParse(stats, o.Stats); err != nil {
		return nil, err
	}
	var ids []string
	if err := json.Unmarshal([]byte(leases), &ids); err != nil {
		return nil, err
	}
	slices.Sort(ids)
	o.ActiveLeaseIds, o.ActiveTaskCount = ids, int32(len(ids))
	o.MaxConcurrentTasks = effectiveMax(admin, reported)
	o.RegisterTime, o.LastHeartbeatTime = optionalStamp(registerTime), optionalStamp(heartbeat)
	if o.WorkerClass == fractalv1.Worker_EPHEMERAL {
		o.ExpireTime = stamp(w.lastSeen(heartbeat, registerTime).Add(w.ttl(ttl)).UnixMicro())
	}
	o.CreateTime, o.UpdateTime = stamp(created), stamp(updated)
	o.Etag = codec.ETag(o.Id, strconv.FormatInt(created, 10), strconv.FormatInt(revision, 10))
	return o, nil
}

// effectiveMax is what an administrator set, else what the worker asked for.
func effectiveMax(admin, reported int32) int32 {
	switch {
	case admin > 0:
		return admin
	case reported > 0:
		return reported
	}
	return 1
}

// ttl is how long an ephemeral worker lives without a heartbeat, given its
// pool's own value in microseconds.
func (w *Workers) ttl(pool int64) time.Duration {
	if pool > 0 {
		return time.Duration(pool) * time.Microsecond
	}
	return w.jobs.settings.Current().GetWorkers().GetEphemeralRegistrationTtl().AsDuration()
}

func (w *Workers) readWorker(ctx context.Context, q store.Querier, id string) (*fractalv1.Worker, error) {
	out, err := w.scanWorker(q.QueryRowContext(ctx, "SELECT "+workerColumns+" FROM workers w WHERE w.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errWorkerNotFound(id)
	}
	return out, err
}

// lastSeen is when a worker was last heard from, as far as a server that
// started at w.started can tell: a restart does not count against it.
func (w *Workers) lastSeen(heartbeat, registered sql.NullInt64) time.Time {
	at := w.started
	for _, t := range []sql.NullInt64{heartbeat, registered} {
		if t.Valid && time.UnixMicro(t.Int64).After(at) {
			at = time.UnixMicro(t.Int64)
		}
	}
	return at
}

// session is what a worker's state follows from.
type session struct {
	enabled, registered, draining bool
	state                         fractalv1.Worker_State
	heartbeat, registerTime       sql.NullInt64
	leases                        int
}

func readSession(ctx context.Context, q store.Querier, id string) (session, error) {
	var (
		s     session
		state int32
	)
	err := q.QueryRowContext(ctx, `SELECT w.enabled, w.registered, w.draining, w.state, w.last_heartbeat_time, w.register_time,
		(SELECT count(*) FROM transcode_tasks t WHERE t.assigned_worker_id = w.id AND t.lease_id != '' AND t.state IN (2, 3))
		FROM workers w WHERE w.id = ?`, id).Scan(&s.enabled, &s.registered, &s.draining, &state, &s.heartbeat, &s.registerTime, &s.leases)
	s.state = fractalv1.Worker_State(state)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errWorkerNotFound(id)
	}
	return s, err
}

// live reports whether a session is being kept up.
func (w *Workers) live(s session) bool {
	return s.registered && w.now().Sub(w.lastSeen(s.heartbeat, s.registerTime)) <= w.missed()
}

func (w *Workers) stateOf(s session) fractalv1.Worker_State {
	switch {
	case !s.enabled:
		return fractalv1.Worker_DISABLED
	case !w.live(s):
		return fractalv1.Worker_OFFLINE
	case s.draining:
		return fractalv1.Worker_DRAINING
	case !s.heartbeat.Valid:
		return fractalv1.Worker_REGISTERING
	case s.leases > 0:
		return fractalv1.Worker_BUSY
	}
	return fractalv1.Worker_IDLE
}

// refresh stores the state a worker is in, noting a change.
func (w *Workers) refresh(ctx context.Context, tx *sql.Tx, id string, c *changes) error {
	s, err := readSession(ctx, tx, id)
	if err != nil {
		return err
	}
	state := w.stateOf(s)
	if state == s.state {
		return nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE workers SET state = ?, update_time = ? WHERE id = ?",
		int32(state), w.now().UnixMicro(), id); err != nil {
		return err
	}
	c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
	return nil
}

// CreateWorker adds a persistent worker and returns its registration token.
func (w *Workers) CreateWorker(ctx context.Context, id string, in *fractalv1.Worker, validateOnly bool,
) (*fractalv1.CreatePersistentWorkerResponse, error) {
	if err := checkClientID(id); err != nil {
		return nil, err
	}
	if strings.EqualFold(id, BuiltinWorkerID) {
		return nil, apierr.InvalidField("id", "%q is the built-in worker", BuiltinWorkerID)
	}
	name, admin := in.GetDisplayName(), in.GetMaxConcurrentTasks()
	if in.GetWorkerClass() == fractalv1.Worker_EPHEMERAL {
		return nil, apierr.InvalidField("worker.workerClass", "only persistent workers are created: ephemeral ones enroll in a pool")
	}
	if err := checkName("worker.displayName", &name); err != nil {
		return nil, err
	}
	if err := checkLabels("worker.labels", in.GetLabels()); err != nil {
		return nil, err
	}
	if err := checkMaxTasks("worker.maxConcurrentTasks", admin); err != nil {
		return nil, err
	}
	if name == "" {
		name = id
	}
	labels, err := labelsJSON(in.GetLabels())
	if err != nil {
		return nil, apierr.Internal(err)
	}
	token := newToken(registrationPrefix)
	out := &fractalv1.CreatePersistentWorkerResponse{}
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		if taken, err := exists(ctx, tx, "SELECT 1 FROM workers WHERE id = ? COLLATE NOCASE", id); err != nil {
			return err
		} else if taken {
			return apierr.AlreadyExists("worker %q already exists", id)
		}
		if validateOnly {
			out.Worker = &fractalv1.Worker{
				Id: id, DisplayName: name, Enabled: true, Labels: in.GetLabels(),
				WorkerClass: fractalv1.Worker_PERSISTENT, State: fractalv1.Worker_OFFLINE,
			}
			return nil
		}
		now := w.now().UnixMicro()
		if _, err := tx.ExecContext(ctx, `INSERT INTO workers (id, display_name, class, registration_hash, state, labels,
			admin_max_tasks, create_time, update_time) VALUES (?, ?, 1, ?, ?, ?, ?, ?, ?)`,
			id, name, tokenHash(token), int32(fractalv1.Worker_OFFLINE), labels, admin, now, now); err != nil {
			return err
		}
		c.worker(id, fractalv1.Event_RESOURCE_CREATED)
		out.RegistrationToken = token
		var err error
		out.Worker, err = w.readWorker(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetWorker returns one worker.
func (w *Workers) GetWorker(ctx context.Context, id string) (*fractalv1.Worker, error) {
	out, err := w.readWorker(ctx, w.db.Reader(), id)
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	return out, nil
}

// ListWorkers returns a page of workers. cond and order come from
// WorkerListSchema.
func (w *Workers) ListWorkers(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) (
	out []*fractalv1.Worker, next *filter.Cursor, total int, err error,
) {
	q := store.Query{
		Select: filter.SQL{Text: workerColumns}, From: filter.SQL{Text: "workers w"},
		Where: []filter.SQL{cond}, Order: order,
	}
	err = w.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if out, next, err = store.Page(ctx, tx, q, after, size, w.scanWorker); err != nil {
			return err
		}
		total, err = store.Count(ctx, tx, q)
		return err
	})
	if err != nil {
		return nil, nil, 0, internalUnlessAPI(err)
	}
	return out, next, total, nil
}

// UpdateWorker changes a worker. change applies the request to it; only the
// name, labels, enabled and the task limit are kept.
func (w *Workers) UpdateWorker(ctx context.Context, id string, change func(cur *fractalv1.Worker) error, validateOnly bool,
) (out *fractalv1.Worker, err error) {
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, err := w.readWorker(ctx, tx, id)
		if err != nil {
			return err
		}
		next := proto.CloneOf(cur)
		if err := change(next); err != nil {
			return err
		}
		if err := checkName("worker.displayName", &next.DisplayName); err != nil {
			return err
		}
		if next.DisplayName == "" {
			next.DisplayName = id
		}
		if err := checkLabels("worker.labels", next.Labels); err != nil {
			return err
		}
		if err := checkMaxTasks("worker.maxConcurrentTasks", next.MaxConcurrentTasks); err != nil {
			return err
		}
		out = next
		limitChanged := next.MaxConcurrentTasks != cur.MaxConcurrentTasks
		if validateOnly || (next.DisplayName == cur.DisplayName && next.Enabled == cur.Enabled && !limitChanged &&
			maps.Equal(next.Labels, cur.Labels)) {
			return nil
		}
		labels, err := labelsJSON(next.Labels)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workers SET display_name = ?, enabled = ?, labels = ?,
			admin_max_tasks = CASE WHEN ? THEN ? ELSE admin_max_tasks END, revision = revision + 1, update_time = ? WHERE id = ?`,
			next.DisplayName, next.Enabled, labels, limitChanged, next.MaxConcurrentTasks, w.now().UnixMicro(), id); err != nil {
			return err
		}
		if err := w.refresh(ctx, tx, id, c); err != nil {
			return err
		}
		c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
		out, err = w.readWorker(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// unpin takes the pins of a worker that is gone off its jobs (spec 9.6.3).
func (w *Workers) unpin(ctx context.Context, tx *sql.Tx, id string, c *changes) error {
	jobs, err := column[string](ctx, tx, "SELECT id FROM transcode_jobs WHERE pinned_worker_id = ?", id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE transcode_jobs SET pinned_worker_id = '' WHERE pinned_worker_id = ?", id); err != nil {
		return err
	}
	for _, job := range jobs {
		c.job(job, fractalv1.Event_RESOURCE_UPDATED)
	}
	return nil
}

// remove deletes a worker: its leases go back in the queue, its pins are
// cleared, and what an ephemeral one did is kept by its pool.
func (w *Workers) remove(ctx context.Context, tx *sql.Tx, id string, countAttempt bool, c *changes) error {
	worker, err := w.readWorker(ctx, tx, id)
	if err != nil {
		return err
	}
	if err := w.jobs.requeueLeases(ctx, tx, id, countAttempt, c); err != nil {
		return err
	}
	if err := w.unpin(ctx, tx, id, c); err != nil {
		return err
	}
	if worker.PoolId != "" {
		pool, err := readPool(ctx, tx, worker.PoolId)
		var gone *apierr.Error
		switch {
		case errors.As(err, &gone):
		case err != nil:
			return err
		default:
			var stored string
			if err := tx.QueryRowContext(ctx, "SELECT stats FROM worker_pools WHERE id = ?", pool.out.Id).Scan(&stored); err != nil {
				return err
			}
			total := &fractalv1.WorkerStats{}
			if err := protoParse(stored, total); err != nil {
				return err
			}
			addStats(total, worker.Stats)
			encoded, err := protoString(total)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE worker_pools SET stats = ?, last_seen_time = ? WHERE id = ?",
				encoded, w.now().UnixMicro(), pool.out.Id); err != nil {
				return err
			}
			c.pool(pool.out.Id, fractalv1.Event_RESOURCE_UPDATED)
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM workers WHERE id = ?", id); err != nil {
		return err
	}
	c.worker(id, fractalv1.Event_RESOURCE_DELETED)
	return nil
}

// DeleteWorker removes a worker. One that is connected needs force, unless it
// has drained.
func (w *Workers) DeleteWorker(ctx context.Context, id, etag string, force bool) error {
	return w.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, err := w.readWorker(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := codec.CheckETag(cur.Etag, etag); err != nil {
			return err
		}
		if cur.IsBuiltinWorker {
			return inUse("BUILTIN_WORKER", id, "the built-in worker is turned off in the settings")
		}
		s, err := readSession(ctx, tx, id)
		if err != nil {
			return err
		}
		if !force && w.live(s) && (!s.draining || s.leases > 0) {
			return inUse("WORKER_ACTIVE", id, "drain the worker first, or delete with force")
		}
		return w.remove(ctx, tx, id, false, c)
	})
}

// RotateRegistrationToken gives a persistent worker a new registration token.
// The old one registers for graceSeconds more.
func (w *Workers) RotateRegistrationToken(ctx context.Context, id string, graceSeconds int32,
) (*fractalv1.RotateWorkerTokenResponse, error) {
	grace, err := checkGrace(graceSeconds)
	if err != nil {
		return nil, err
	}
	token := newToken(registrationPrefix)
	out := &fractalv1.RotateWorkerTokenResponse{RegistrationToken: token}
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		cur, err := w.readWorker(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.WorkerClass != fractalv1.Worker_PERSISTENT || cur.IsBuiltinWorker {
			return inUse("WORKER_CLASS", id, "only a persistent worker has a registration token")
		}
		now := w.now()
		var until int64
		if grace > 0 {
			until = now.Add(grace).UnixMicro()
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workers SET
			old_registration_hash = CASE WHEN ? > 0 THEN registration_hash ELSE '' END, old_expire_time = ?,
			registration_hash = ?, revision = revision + 1, update_time = ? WHERE id = ?`,
			until, until, tokenHash(token), now.UnixMicro(), id); err != nil {
			return err
		}
		c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
		out.Worker, err = w.readWorker(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Drain stops a worker being given work; what it holds it finishes.
func (w *Workers) Drain(ctx context.Context, id string) (*fractalv1.Worker, error) {
	return w.setDraining(ctx, id, "UPDATE workers SET draining = 1, revision = revision + 1 WHERE id = ?")
}

// Resume gives a draining or disabled worker work again.
func (w *Workers) Resume(ctx context.Context, id string) (*fractalv1.Worker, error) {
	return w.setDraining(ctx, id, "UPDATE workers SET draining = 0, enabled = 1, revision = revision + 1 WHERE id = ?")
}

func (w *Workers) setDraining(ctx context.Context, id, query string) (out *fractalv1.Worker, err error) {
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		if _, err := w.readWorker(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
		if err := w.refresh(ctx, tx, id, c); err != nil {
			return fmt.Errorf("draining %s: %w", id, err)
		}
		c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
		out, err = w.readWorker(ctx, tx, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
