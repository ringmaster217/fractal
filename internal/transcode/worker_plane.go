package transcode

// What workers themselves call (spec section 9.5), and noticing that they have
// stopped calling.

import (
	"context"
	"database/sql"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

func errBadToken() error { return apierr.Unauthenticated("the token is not valid") }

// Authenticate is the auth.Verifier of worker tokens.
func (w *Workers) Authenticate(ctx context.Context, token string) (*auth.Principal, error) {
	hash, now := tokenHash(token), w.now().UnixMicro()
	var id string
	err := w.db.Reader().QueryRowContext(ctx, `SELECT id FROM workers WHERE (token_hash = ? AND token_expire_time > ?)
		OR (previous_token_hash = ? AND previous_expire_time > ?)`, hash, now, hash, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errBadToken()
	}
	if err != nil {
		return nil, apierr.Internal(err)
	}
	return &auth.Principal{Plane: auth.PlaneWorker, WorkerID: id}, nil
}

// checkCapabilities bounds what a worker reports and tidies it.
func checkCapabilities(c *fractalv1.WorkerCapabilities) error {
	const field = "capabilities"
	short := func(values ...string) bool {
		return !slices.ContainsFunc(values, func(s string) bool { return len(s) > 200 })
	}
	lists := [][]string{c.GetVideoEncoders(), c.GetAudioEncoders(), c.GetWhisperModels(),
		c.GetDownloadableWhisperModels()}
	if len(c.GetAccelerators()) > 32 || !short(c.GetPlatform(), c.GetFfmpegVersion(), c.GetWorkerVersion()) {
		return apierr.InvalidField(field, "is too large")
	}
	for _, a := range c.GetAccelerators() {
		if _, ok := fractalv1.HardwareAccelerationSettings_Backend_name[int32(a.Backend)]; !ok {
			return apierr.InvalidField(field+".accelerators", "has an unknown backend")
		}
		lists = append(lists, a.EncodeCodecs, a.DecodeCodecs, []string{a.Name, a.Device})
	}
	for _, list := range lists {
		if len(list) > 300 || !short(list...) {
			return apierr.InvalidField(field, "is too large")
		}
	}
	return nil
}

// Client is where a worker's call came from.
type Client struct{ IP netip.Addr }

func (w *Workers) intervals() (heartbeat, lease, poll, lifetime time.Duration) {
	st := w.jobs.settings.Current()
	return st.GetWorkers().GetHeartbeatInterval().AsDuration(), st.GetWorkers().GetLeaseDuration().AsDuration(),
		st.GetWorkers().GetLeasePollTimeout().AsDuration(), st.GetAuth().GetWorkerTokenLifetime().AsDuration()
}

// Register starts a worker's session (spec section 9.5).
func (w *Workers) Register(ctx context.Context, client Client, req *fractalv1.RegisterWorkerRequest,
) (*fractalv1.RegisterWorkerResponse, error) {
	name, hostname := req.DisplayName, req.Hostname
	capabilities := req.Capabilities
	if capabilities == nil {
		capabilities = &fractalv1.WorkerCapabilities{}
	}
	if err := checkName("displayName", &name); err != nil {
		return nil, err
	}
	if err := checkName("hostname", &hostname); err != nil {
		return nil, err
	}
	if err := checkCapabilities(capabilities); err != nil {
		return nil, err
	}
	if err := checkMaxTasks("maxConcurrentTasks", req.MaxConcurrentTasks); err != nil {
		return nil, err
	}
	encoded, err := protoString(capabilities)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	heartbeat, lease, poll, lifetime := w.intervals()
	token := newToken(WorkerTokenPrefix)
	out := &fractalv1.RegisterWorkerResponse{
		WorkerToken: token, WorkerTokenExpiresIn: durationpb.New(lifetime), HeartbeatInterval: durationpb.New(heartbeat),
		LeaseDuration: durationpb.New(lease), LeasePollTimeout: durationpb.New(poll),
	}
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		var (
			id  string
			err error
		)
		switch {
		case strings.HasPrefix(req.Token, enrollmentPrefix):
			if req.WorkerClass == fractalv1.Worker_PERSISTENT {
				return apierr.InvalidField("workerClass", "an enrollment token registers an ephemeral worker")
			}
			id, err = w.enroll(ctx, tx, c, req, name, hostname)
		case strings.HasPrefix(req.Token, registrationPrefix):
			if req.WorkerClass == fractalv1.Worker_EPHEMERAL {
				return apierr.InvalidField("workerClass", "a registration token registers a persistent worker")
			}
			id, err = w.takeSession(ctx, tx, c, req)
		default:
			return errBadToken()
		}
		if err != nil {
			return err
		}
		out.Worker, err = w.startSession(ctx, tx, c, id, sessionStart{
			token: token, lifetime: lifetime, capabilities: encoded, req: req, hostname: hostname, ip: client.IP,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// sessionStart is what a registration says about the session it opens.
type sessionStart struct {
	token        string
	lifetime     time.Duration
	capabilities string // encoded
	req          *fractalv1.RegisterWorkerRequest
	hostname     string
	ip           netip.Addr
}

func (w *Workers) startSession(ctx context.Context, tx *sql.Tx, c *changes, id string, st sessionStart) (*fractalv1.Worker, error) {
	now := w.now()
	ip := ""
	if st.ip.IsValid() {
		ip = st.ip.String()
	}
	hash, expires := "", int64(0)
	if st.token != "" {
		hash, expires = tokenHash(st.token), now.Add(st.lifetime).UnixMicro()
	}
	if _, err := tx.ExecContext(ctx, `UPDATE workers SET registered = 1, draining = 0, token_hash = ?, token_expire_time = ?,
		previous_token_hash = '', previous_expire_time = 0, capabilities = ?, reported_max_tasks = ?, version = ?,
		hostname = ?, ip_address = ?, register_time = ?, last_heartbeat_time = NULL, update_time = ? WHERE id = ?`,
		hash, expires, st.capabilities, st.req.MaxConcurrentTasks, st.req.Capabilities.GetWorkerVersion(),
		st.hostname, ip, now.UnixMicro(), now.UnixMicro(), id); err != nil {
		return nil, err
	}
	if err := w.refresh(ctx, tx, id, c); err != nil {
		return nil, err
	}
	c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
	return w.readWorker(ctx, tx, id)
}

// BuiltinWorkerID is the server's own worker.
const BuiltinWorkerID = "w_builtin"

// RegisterBuiltin starts a session of the built-in worker, which runs in the
// server process and needs no token.
func (w *Workers) RegisterBuiltin(ctx context.Context, req *fractalv1.RegisterWorkerRequest,
) (*fractalv1.RegisterWorkerResponse, error) {
	capabilities := orEmpty(req.Capabilities)
	if err := checkCapabilities(capabilities); err != nil {
		return nil, err
	}
	encoded, err := protoString(capabilities)
	if err != nil {
		return nil, apierr.Internal(err)
	}
	heartbeat, lease, poll, _ := w.intervals()
	out := &fractalv1.RegisterWorkerResponse{
		HeartbeatInterval: durationpb.New(heartbeat), LeaseDuration: durationpb.New(lease), LeasePollTimeout: durationpb.New(poll),
	}
	err = w.write(ctx, func(tx *sql.Tx, c *changes) error {
		now := w.now().UnixMicro()
		res, err := tx.ExecContext(ctx, `INSERT INTO workers (id, display_name, class, builtin, state, create_time, update_time)
			VALUES (?, 'Built-in worker', 1, 1, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			BuiltinWorkerID, int32(fractalv1.Worker_OFFLINE), now, now)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n > 0 {
			c.worker(BuiltinWorkerID, fractalv1.Event_RESOURCE_CREATED)
		}
		// What a session before this one held was lost with it.
		if err := w.jobs.requeueLeases(ctx, tx, BuiltinWorkerID, true, c); err != nil {
			return err
		}
		out.Worker, err = w.startSession(ctx, tx, c, BuiltinWorkerID, sessionStart{
			capabilities: encoded, req: req, hostname: req.Hostname,
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// enroll adds an ephemeral worker to the pool the token belongs to.
func (w *Workers) enroll(ctx context.Context, tx *sql.Tx, c *changes, req *fractalv1.RegisterWorkerRequest,
	name, hostname string,
) (string, error) {
	hash, now := tokenHash(req.Token), w.now().UnixMicro()
	r, err := scanPool(tx.QueryRowContext(ctx, "SELECT "+poolColumns+` FROM worker_pools p
		WHERE (p.token_hash = ? AND (p.token_expire_time IS NULL OR p.token_expire_time > ?))
		OR (p.old_token_hash = ? AND p.old_expire_time > ?)`, hash, now, hash, now))
	if errors.Is(err, sql.ErrNoRows) {
		return "", errBadToken()
	}
	if err != nil {
		return "", err
	}
	pool := r.out
	if !pool.Enabled {
		return "", inUse("POOL_DISABLED", pool.Id, "the worker pool is disabled")
	}
	// Those that have gone quiet do not hold places.
	expired, err := w.expired(ctx, tx, pool.Id)
	if err != nil {
		return "", err
	}
	for _, id := range expired {
		if err := w.remove(ctx, tx, id, true, c); err != nil {
			return "", err
		}
	}
	var count int32
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM workers WHERE pool_id = ?", pool.Id).Scan(&count); err != nil {
		return "", err
	}
	if pool.MaxWorkers > 0 && count >= pool.MaxWorkers {
		return "", apierr.ResourceExhausted("the worker pool is full")
	}
	labels, err := labelsJSON(pool.DefaultLabels)
	if err != nil {
		return "", err
	}
	id := store.NewID(store.PrefixWorker)
	if name == "" {
		name = hostname
	}
	if name == "" {
		name = id
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO workers (id, display_name, class, pool_id, state, labels, admin_max_tasks,
		create_time, update_time) VALUES (?, ?, 2, ?, ?, ?, 0, ?, ?)`,
		id, name, pool.Id, int32(fractalv1.Worker_REGISTERING), labels, now, now); err != nil {
		return "", err
	}
	if req.MaxConcurrentTasks == 0 {
		req.MaxConcurrentTasks = pool.DefaultMaxConcurrentTasks
	}
	capabilities, err := protoString(orEmpty(req.Capabilities))
	if err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE worker_pools SET lifetime_workers = lifetime_workers + 1, capabilities = ?,
		last_enrollment_time = ?, last_seen_time = ? WHERE id = ?`, capabilities, now, now, pool.Id); err != nil {
		return "", err
	}
	c.worker(id, fractalv1.Event_RESOURCE_CREATED)
	c.pool(pool.Id, fractalv1.Event_RESOURCE_UPDATED)
	return id, nil
}

func orEmpty(c *fractalv1.WorkerCapabilities) *fractalv1.WorkerCapabilities {
	if c == nil {
		return &fractalv1.WorkerCapabilities{}
	}
	return c
}

// takeSession finds the persistent worker of a registration token and ends the
// session it had.
func (w *Workers) takeSession(ctx context.Context, tx *sql.Tx, c *changes, req *fractalv1.RegisterWorkerRequest) (string, error) {
	hash, now := tokenHash(req.Token), w.now().UnixMicro()
	var id string
	err := tx.QueryRowContext(ctx, `SELECT id FROM workers WHERE class = 1 AND (registration_hash = ?
		OR (old_registration_hash = ? AND old_expire_time > ?))`, hash, hash, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errBadToken()
	}
	if err != nil {
		return "", err
	}
	s, err := readSession(ctx, tx, id)
	if err != nil {
		return "", err
	}
	if w.live(s) && !req.Takeover {
		return "", apierr.AlreadyExists("worker %q is already connected; set takeover to replace it", id)
	}
	if s.registered {
		if w.live(s) {
			w.jobs.log.Warn("a new registration took over a live worker", "worker_id", id)
		}
		if err := w.jobs.requeueLeases(ctx, tx, id, true, c); err != nil {
			return "", err
		}
	}
	return id, nil
}

// Heartbeat records that a worker is alive and tells it what it should know.
func (w *Workers) Heartbeat(ctx context.Context, client Client, id string, req *fractalv1.HeartbeatRequest,
) (*fractalv1.HeartbeatResponse, error) {
	var encoded string
	if req.Capabilities != nil {
		if err := checkCapabilities(req.Capabilities); err != nil {
			return nil, err
		}
		var err error
		if encoded, err = protoString(req.Capabilities); err != nil {
			return nil, apierr.Internal(err)
		}
	}
	heartbeat, lease, poll, lifetime := w.intervals()
	out := &fractalv1.HeartbeatResponse{
		HeartbeatInterval: durationpb.New(heartbeat), LeaseDuration: durationpb.New(lease), LeasePollTimeout: durationpb.New(poll),
	}
	err := w.write(ctx, func(tx *sql.Tx, c *changes) error {
		var (
			draining, registered bool
			expires              int64
			pool, capabilities   string
		)
		err := tx.QueryRowContext(ctx, "SELECT draining, registered, token_expire_time, pool_id, capabilities FROM workers WHERE id = ?", id).
			Scan(&draining, &registered, &expires, &pool, &capabilities)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && !registered) {
			return errBadToken()
		}
		if err != nil {
			return err
		}
		now := w.now()
		out.DrainRequested = draining
		if id == BuiltinWorkerID {
			// Its limit is a setting, which may have changed.
			if _, err := tx.ExecContext(ctx, "UPDATE workers SET reported_max_tasks = ? WHERE id = ?",
				w.jobs.settings.Current().GetWorkers().GetBuiltinWorkerMaxTasks(), id); err != nil {
				return err
			}
		}
		ip := ""
		if client.IP.IsValid() {
			ip = client.IP.String()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE workers SET last_heartbeat_time = ?, ip_address = ? WHERE id = ?",
			now.UnixMicro(), ip, id); err != nil {
			return err
		}
		// A token is replaced when less than half of it is left. The old one
		// stays good until it would have expired, in case the answer is lost.
		if time.UnixMicro(expires).Sub(now) < lifetime/2 {
			token := newToken(WorkerTokenPrefix)
			if _, err := tx.ExecContext(ctx, `UPDATE workers SET previous_token_hash = token_hash,
				previous_expire_time = token_expire_time, token_hash = ?, token_expire_time = ? WHERE id = ?`,
				tokenHash(token), now.Add(lifetime).UnixMicro(), id); err != nil {
				return err
			}
			out.WorkerToken, out.WorkerTokenExpiresIn = token, durationpb.New(lifetime)
		}
		if encoded != "" {
			var before fractalv1.WorkerCapabilities
			if err := protoParse(capabilities, &before); err != nil {
				return err
			}
			if !proto.Equal(&before, req.Capabilities) {
				if _, err := tx.ExecContext(ctx, "UPDATE workers SET capabilities = ?, version = ? WHERE id = ?",
					encoded, req.Capabilities.WorkerVersion, id); err != nil {
					return err
				}
				c.worker(id, fractalv1.Event_RESOURCE_UPDATED)
				capabilities = encoded
			}
		}
		if pool != "" {
			if _, err := tx.ExecContext(ctx, "UPDATE worker_pools SET last_seen_time = ?, capabilities = ? WHERE id = ?",
				now.UnixMicro(), capabilities, pool); err != nil {
				return err
			}
		}
		return w.refresh(ctx, tx, id, c)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Deregister ends a worker's session: an ephemeral worker is gone, a
// persistent one is offline. What it still held goes back without using an
// attempt.
func (w *Workers) Deregister(ctx context.Context, id string) error {
	return w.write(ctx, func(tx *sql.Tx, c *changes) error {
		var class fractalv1.Worker_Class
		err := tx.QueryRowContext(ctx, "SELECT class FROM workers WHERE id = ?", id).Scan((*int32)(&class))
		if errors.Is(err, sql.ErrNoRows) {
			return errWorkerNotFound(id)
		}
		if err != nil {
			return err
		}
		if class == fractalv1.Worker_EPHEMERAL {
			return w.remove(ctx, tx, id, false, c)
		}
		if err := w.jobs.requeueLeases(ctx, tx, id, false, c); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE workers SET registered = 0, draining = 0, token_hash = '', token_expire_time = 0,
			previous_token_hash = '', previous_expire_time = 0 WHERE id = ?`, id); err != nil {
			return err
		}
		return w.refresh(ctx, tx, id, c)
	})
}

// expired returns the ephemeral workers, of a pool or of all, that have been
// quiet longer than they may.
func (w *Workers) expired(ctx context.Context, tx *sql.Tx, poolID string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.id, w.last_heartbeat_time, w.register_time,
		coalesce((SELECT p.registration_ttl FROM worker_pools p WHERE p.id = w.pool_id), 0)
		FROM workers w WHERE w.class = 2 AND (? = '' OR w.pool_id = ?)`, poolID, poolID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var (
			id                  string
			heartbeat, register sql.NullInt64
			ttl                 int64
		)
		if err := rows.Scan(&id, &heartbeat, &register, &ttl); err != nil {
			return nil, err
		}
		if w.now().Sub(w.lastSeen(heartbeat, register)) > w.ttl(ttl) {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// Sweep notices the workers that have gone quiet: ephemeral ones are deleted
// after their TTL, persistent ones are shown offline.
func (w *Workers) Sweep(ctx context.Context) error {
	return w.write(ctx, func(tx *sql.Tx, c *changes) error {
		expired, err := w.expired(ctx, tx, "")
		if err != nil {
			return err
		}
		for _, id := range expired {
			if err := w.remove(ctx, tx, id, true, c); err != nil {
				return err
			}
		}
		if err := w.expireLeases(ctx, tx, c); err != nil {
			return err
		}
		ids, err := column[string](ctx, tx, "SELECT id FROM workers")
		if err != nil {
			return err
		}
		for _, id := range ids {
			if err := w.refresh(ctx, tx, id, c); err != nil {
				return err
			}
		}
		return nil
	})
}

// sweepInterval is how often Run sweeps.
const sweepInterval = 5 * time.Second

// Run sweeps until ctx ends. Call it once the database is migrated.
func (w *Workers) Run(ctx context.Context) {
	if err := w.resumeLeases(ctx); err != nil && ctx.Err() == nil {
		w.jobs.log.Error("resuming leases", "error", err)
	}
	// Apart, since a disk that does not answer must not keep leases from
	// running out.
	go func() {
		for {
			if err := w.Clean(ctx); err != nil && ctx.Err() == nil {
				w.jobs.log.Warn("clearing abandoned task files", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(cleanInterval):
			}
		}
	}()
	tick := time.NewTicker(sweepInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := w.Sweep(ctx); err != nil && ctx.Err() == nil {
				w.jobs.log.Error("checking on workers", "error", err)
			}
		}
	}
}
