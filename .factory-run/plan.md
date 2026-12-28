# Task 10 plan: Operations

GitHub issue #6. Phase 2, task 10 of `plan.md`. "Spec" = `docs/media-server-api-design.md`.

The prerequisite, task 06, is merged: `auth.Service`, `api.Authenticated`, `auth.Principal.Has`, the router, `Unary`, paging helpers and `store.Page` are all present. Tasks 08 and 09 are not merged, so there is no `Settings` row to read a limit from. This task does not need one.

## 1. Scope

**Build**

| # | Method | HTTP |
|---|---|---|
| 207 | `GetOperation` | `GET /v1/operations/{operation}` |
| 208 | `ListOperations` | `GET /v1/operations` |
| 209 | `CancelOperation` | `POST /v1/operations/{operation}:cancel` |
| 210 | `DeleteOperation` | `DELETE /v1/operations/{operation}` |

Plus:
- A new package `internal/operation`. It holds the persisted store (an `operations` table, migration `0004_operations.sql`) and the `Runner`: a background executor with typed metadata, progress updates and a typed response, cancellation, a concurrency limit, retention, and a restart sweep.
- Wiring in `cmd/fractal/serve.go`: the restart sweep runs after migration, and running operations are stopped on shutdown.
- Spec edits in §2.4 and §2.15 that record the behaviour decided below, plus one JSON example of an interrupted operation.
- A `CLAUDE.md` layout line for `internal/operation`.

**Left to later tasks (do not build)**
- Real operation kinds: library scans (task 12), metadata refresh (14), image cache warming (15), subtitle extraction and alignment (30, 33), batch mark played above 5000 items (24), export and import (38). Each of those tasks calls `operation.Start`. This task has only test operations.
- Events: §11.4 has no operation topic, and task 11 does not exist yet. A scan's `SCAN_PROGRESS` event is task 12's job.
- A setting for the concurrency limit. The spec has none (§7). The limit is a `Runner` option with a fixed default.
- Web UI: none for operations.

## 2. Acceptance criteria

- [ ] **Done when (a), followed:** a test operation started with `operation.Start` reports updated typed metadata through `GET /v1/operations/{id}` while it runs. When it finishes, `done` is true and `response` is the typed response (an `Any` whose `@type` is the response message).
- [ ] **Done when (b), cancelled:** `POST /v1/operations/{id}:cancel` on a running operation cancels its context. The operation ends `done: true` with `error.code` = 1 (`CANCELLED`). Cancelling a queued operation ends it without its function ever running.
- [ ] **Done when (c), listed:** `GET /v1/operations` lists the caller's operations newest first, with paging, `totalSize` and `filter=done = false|true`.
- [ ] **Done when (d), restart:** an operation that was unfinished when the server stopped, whether gracefully or by a crash, shows after a restart as `done: true` with `error.code` = 10 (`ABORTED`) and the message `The server restarted before the operation finished. Start it again.` Its function is never resumed. This is proved through the real `serve` start-up path.
- [ ] A caller sees, cancels and deletes only operations they started. Another user's operation, and one started by the server itself (no owner), is `NOT_FOUND` for them and is left unchanged. A caller with `SERVER_MANAGE` sees and acts on all of them. An API key acts as its user.
- [ ] No more than `MaxConcurrent` operations (default 4) run at once. The others wait, in start order, with `done: false`.
- [ ] `DeleteOperation` removes a finished operation. On one that is not done it is `FAILED_PRECONDITION` and removes nothing. `CancelOperation` on a finished operation succeeds and changes nothing.
- [ ] A function's error is recorded as a `google.rpc.Status`: an `*apierr.Error` keeps its code, message and details. Any other error, or a panic, becomes `INTERNAL` / `internal error`, and the cause is logged.
- [ ] Metadata updates are written at most once per `ProgressInterval` (default 1s). The newest value is always written within one interval, and always when the operation finishes.
- [ ] Finished operations are deleted 7 days after they finish.
- [ ] Every endpoint has tests for success, missing permission, not found and invalid input (plan.md rule 4).
- [ ] The spec's §2.4 and §2.15 describe the decisions in §6. The new JSON example in §2.15 is in `contract_test.go`'s table and round-trips.
- [ ] `make check` passes.

## 3. Design

### 3.1 Schema: `internal/store/migrations/0004_operations.sql`

```sql
-- +goose Up
-- A long-running operation (spec 2.15). metadata, error and response are binary
-- protobuf: a google.protobuf.Any, a google.rpc.Status and an Any.
CREATE TABLE operations (
    id          TEXT PRIMARY KEY,                                -- op_
    user_id     TEXT REFERENCES users (id) ON DELETE SET NULL,   -- who started it; NULL = the server
    metadata    BLOB NOT NULL,
    done        INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    error       BLOB,
    response    BLOB,
    create_time INTEGER NOT NULL,
    update_time INTEGER NOT NULL,
    end_time    INTEGER,                                         -- set with done
    CHECK ((done = 0 AND error IS NULL AND response IS NULL AND end_time IS NULL)
        OR (done = 1 AND end_time IS NOT NULL AND ((error IS NULL) <> (response IS NULL))))
) STRICT;
CREATE INDEX operations_created ON operations (create_time DESC, id);
CREATE INDEX operations_user ON operations (user_id, create_time DESC, id);
CREATE INDEX operations_done ON operations (done, end_time);
```

- `user_id` is a nullable foreign key. That is a deliberate exception to the "TEXT NOT NULL DEFAULT ''" convention: it is not a proto field, and NULL is how a server-started operation (a scheduled scan in task 37, auto-align in task 33) or a deleted user's operation is told apart. `ON DELETE SET NULL` keeps a deleted user's running operation writable. It then becomes visible only to `SERVER_MANAGE`.
- Binary protobuf rather than JSON, because nothing filters on these columns, and binary survives JSON name changes.
- The sort index follows the store convention, `(create_time DESC, id)`.

### 3.2 Package `internal/operation`

Package doc: what an operation is (§2.15), how a later task starts one (example below), and that the function must watch `ctx`.

```go
// Options configures a Runner.
type Options struct {
	Log           *slog.Logger     // nil discards
	Now           func() time.Time // nil = time.Now; tests inject a clock
	MaxConcurrent int              // operations running at once; 0 = DefaultMaxConcurrent
	// ProgressInterval is the least time between two writes of an operation's
	// metadata while it runs. 0 = DefaultProgressInterval; negative writes every
	// update (tests).
	ProgressInterval time.Duration
	Retention        time.Duration // how long a finished operation is kept; 0 = DefaultRetention
}

const (
	DefaultMaxConcurrent    = 4
	DefaultProgressInterval = time.Second
	DefaultRetention        = 7 * 24 * time.Hour
)

type Runner struct { /* db, opts, mu, active map[string]*run, sem chan struct{}, base ctx+cancel, wg, state (new/open/closed), janitor stop */ }

func New(db *store.DB, opts Options) *Runner

// Open is called once the database is migrated. It ends every unfinished
// operation as interrupted (errInterrupted), deletes expired ones, and starts the
// hourly retention sweep. Start is UNAVAILABLE ("the server is starting") until
// Open returns, so the sweep cannot catch an operation of this process.
func (r *Runner) Open(ctx context.Context) error

// Close refuses new operations (UNAVAILABLE "the server is shutting down"),
// cancels the running and queued ones with cause errShutdown, waits for them
// until ctx ends, then ends any that are still unfinished as interrupted. It is
// safe to call without Open, and twice.
func (r *Runner) Close(ctx context.Context) error

// Func is the work of an operation. It must return soon after ctx is done.
type Func[M, R proto.Message] func(ctx context.Context, op *Op[M]) (R, error)

// Start inserts the operation with its initial metadata and runs fn in the
// background once a slot is free. owner is the starting user's ID, or "" for
// the server. ctx is used only for the insert: the operation outlives the
// request, and fn's ctx carries none of the request's values. Start returns the
// operation as stored, for the starting endpoint to return.
func Start[M, R proto.Message](ctx context.Context, r *Runner, owner string, metadata M, fn Func[M, R]) (*fractalv1.Operation, error)

// Op is a running operation, as fn sees it.
type Op[M proto.Message] struct { /* id, run, metadata M guarded by mu */ }
func (o *Op[M]) ID() string
// Update changes the metadata under a lock and schedules a write (throttled).
func (o *Op[M]) Update(change func(m M))
// Metadata returns a copy of the current metadata.
func (o *Op[M]) Metadata() M

// Scope says which operations a caller may see: all of them, or those UserID started.
type Scope struct {
	UserID string
	All    bool
}

func (r *Runner) Get(ctx context.Context, s Scope, id string) (*fractalv1.Operation, error)
func (r *Runner) List(ctx context.Context, s Scope, filterExpr string, after filter.Cursor, size int) ([]*fractalv1.Operation, *filter.Cursor, int, error)
func (r *Runner) Cancel(ctx context.Context, s Scope, id string) error
func (r *Runner) Delete(ctx context.Context, s Scope, id string) error
// Wait blocks until the operation is no longer running in this process, or ctx ends.
func (r *Runner) Wait(ctx context.Context, id string) error
```

`Scope` keeps `operation` free of `auth`. The API layer builds it as `Scope{UserID: p.UserID, All: p.Has(SERVER_MANAGE)}`.

**Lifecycle of one operation.** `Start` holds `r.mu`: it checks state (open, else UNAVAILABLE), inserts the row (`done = 0`, metadata = `anypb.New(metadata)`, times = now), and registers a `run`: `ctx, cancel := context.WithCancelCause(r.base)`, a `finished` channel and a metadata writer. Then it releases `r.mu`, starts a goroutine (tracked by `r.wg`) and returns the `Operation` it built.

The goroutine:
1. Waits on `select { case r.sem <- struct{}{}: case <-ctx.Done(): }`. Blocked channel senders are served in FIFO order, which gives start order. If ctx ends first, fn never runs.
2. Runs fn with panic recovery. A panic gives `INTERNAL` and the stack is logged.
3. Releases the slot and decides the result. In order:
   - `context.Cause(ctx) == errCancelled` and fn returned an error, or never ran: `Status{Code: CANCELLED, Message: "The operation was cancelled."}`.
   - Cause is `errShutdown` and fn returned an error, or never ran: the interrupted status.
   - fn returned nil error: `response = anypb.New(resp)`. A nil or invalid `resp` becomes `emptypb.Empty`. A function that finishes despite a cancel keeps its result (best-effort cancel, AIP-151).
   - Otherwise: `statusFrom(err)`.
4. Writes the result once: `UPDATE operations SET done = 1, metadata = ?, error = ?, response = ?, update_time = ?, end_time = ? WHERE id = ? AND done = 0`. The `done = 0` guard makes every later finisher a no-op: a direct cancel, `Close`'s sweep, a user's deletion. The write uses `context.WithoutCancel(ctx)` with a 10s timeout, so a cancel cannot stop the result being recorded.
5. Removes the run from `active` and closes `finished`.

**Errors.** `statusFrom(err)` uses `apierr.From(err)`. An `INTERNAL` result is logged with its cause and recorded as `internal error`. Otherwise `Code: int32(e.Code), Message: e.Message, Details: each detail wrapped with anypb.New`. The interrupted status is one package-level constructor, `Status{Code: ABORTED, Message: "The server restarted before the operation finished. Start it again."}`, used by `Open`, `Close` and step 3.

**Metadata writes.** `Op.Update` applies the change to the run's copy under a lock. If at least `ProgressInterval` has passed since the last write, it writes now (`UPDATE … SET metadata = ?, update_time = ? WHERE id = ? AND done = 0`). Otherwise it arms one `time.AfterFunc` for the rest of the interval, if none is armed; when it fires, it writes the newest copy. Step 4 stops the timer and writes the final metadata itself. A failed progress write is logged at warn level and does not fail the operation. The writes run outside `r.mu`.

**Cancel(s, id).** Load the row under scope (NOT_FOUND if absent or not visible). If done: return nil. If active: `cancel(errCancelled)` and return nil, leaving the goroutine to record the result. If neither, which should not happen after `Open`: mark it CANCELLED directly with the `done = 0` guard.

**Delete(s, id).** Load under scope (NOT_FOUND). If not done: `FAILED_PRECONDITION("The operation has not finished; cancel it and delete it once it is done.")`, with a `PreconditionFailure` violation of type `OPERATION_NOT_DONE` and subject = id. Otherwise `DELETE … WHERE id = ? AND done = 1`. 0 rows means a concurrent delete: NOT_FOUND.

**Get / List.** Visibility is a `Where` condition: none when `All`, otherwise `user_id = ?`. Without `All`, server-started operations (NULL owner) are therefore never visible. List uses two schemas, so that a field that is not part of the JSON cannot be filtered on:
- `filterSchema`: `{"done": {Column: "o.done", Type: filter.Bool}}`. Key `o.id`.
- `orderSchema`: `{"createTime": {Column: "o.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true}}`. Key `o.id`, DefaultOrder `createTime desc`.

Paging uses `store.Page` and `store.Count` inside one `db.Read`, as `auth.ListSessions` does. A row becomes `fractalv1.Operation` by unmarshalling the three blobs. A bad blob is `apierr.Internal`.

**Retention.** The janitor runs at `Open` and then hourly: `DELETE FROM operations WHERE done = 1 AND end_time < ?` (now − Retention). Its goroutine stops on `Close`.

**Logging.** Info when an operation finishes (id, metadata type, duration, result code). Debug when one starts.

### 3.3 Endpoints: `internal/api/operations.go`

`registerOperations(rt, opts)` is called by `NewHandler` when `opts.Auth != nil && opts.Operations != nil`. Add `Operations *operation.Runner` to `api.Options`, documented: "Operations serves /v1/operations. Nil: no operation routes."

All four use `authed := Authenticated(opts.Auth)`, so any user-plane caller may call them: access tokens and API keys, never worker or delivery tokens. `scope(p)` builds the `operation.Scope`.

| Method | Registration | Notes |
|---|---|---|
| Get | `GET /v1/operations/{operation}`, `Unary(NoBody, …*GetOperationRequest → *Operation)` | `Runner.Get` |
| List | `GET /v1/operations`, `Unary(NoBody, …*ListOperationsRequest → *ListOperationsResponse)` | `pageRequest` → `Runner.List(scope, req.Filter, after, size)` → `TotalSize` always set, `nextPageToken` from `nextPageToken`. An unknown query parameter such as `orderBy` is already `INVALID_ARGUMENT` through `BindQuery` |
| Cancel | `POST /v1/operations/{operation}:cancel`, `Unary(WholeBody, …*CancelOperationRequest → *emptypb.Empty)` | Empty body or `{}`. The path ID wins over a body `id` |
| Delete | `DELETE /v1/operations/{operation}`, `Unary(NoBody, …*DeleteOperationRequest → *emptypb.Empty)` | |

Errors: 401 without a valid token; 403 with a worker or delivery token (done by the middleware); 404 for an unknown or invisible ID; 400 for a bad `filter`, a negative `pageSize`, a foreign `pageToken`, an unknown query or body field, or deleting an operation that is not done.

### 3.4 Wiring: `cmd/fractal/serve.go`

- `ops := operation.New(db, operation.Options{Log: log})`, passed as `api.Options.Operations`.
- In the migrate goroutine, after `db.Migrate` succeeds: `if err := ops.Open(ctx); err != nil && ctx.Err() == nil { migrateErr = fmt.Errorf("recovering operations: %w", err); cancel() }`.
- After `serveUntil` and `wg.Wait()`, and before the deferred `db.Close`: `closeCtx, c := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)`, then `ops.Close(closeCtx)`, logging an error at warn level. The deferred `db.Close` is registered earlier, so it runs after this.

The API gate opens when migration is done, which is just before `Open` returns. A `Start` in that window gets UNAVAILABLE, and in this task nothing calls `Start` from a request anyway. Get and List work throughout.

### 3.5 Spec edits

- **§2.4**, the table of methods without a permission column: add the row "Get, list, cancel and delete of operations (§2.15) | Any signed-in user, for operations they started; `SERVER_MANAGE` for all, including those the server started itself. Another's operation is `NOT_FOUND`."
- **§2.15**, after the dividing-line paragraph, a short "Operation methods and lifecycle" block:
  - Visibility: as in §2.4. An API key acts as its user. A deleted user's operations remain, visible to `SERVER_MANAGE`.
  - `ListOperations` returns newest first and sets `totalSize`. Its only filterable field is `done`. It has no `orderBy`. Write this in prose, **not** as a `filter=` code span: `filtertest` would otherwise collect it as a spec example.
  - Running: at most 4 operations run at once and the rest wait in start order, with `done: false` and their initial metadata. Metadata is updated at most once a second while running.
  - `CancelOperation` is best effort. An operation that stops ends with `error.code` 1 (`CANCELLED`). One that finishes first keeps its result. Cancelling a finished operation does nothing.
  - `DeleteOperation` removes a finished operation. On an unfinished one it is `FAILED_PRECONDITION`: cancel it first. It never cancels.
  - Restarts: operations are not resumed. Any that is unfinished when the server stops, gracefully or not, ends with `error.code` 10 (`ABORTED`) and a message saying to start it again.
  - Retention: finished operations are deleted 7 days after they finish. An ID that was kept elsewhere, such as `Library.last_scan_operation_id`, may then be `NOT_FOUND`.
  - One JSON example of an interrupted scan:

```json
{
  "id": "op_4hx2p9",
  "metadata": {
    "@type": "type.googleapis.com/fractal.v1.ScanLibraryMetadata",
    "libraryId": "movies",
    "filesDiscovered": 1204,
    "filesProcessed": 377
  },
  "done": true,
  "error": {
    "code": 10,
    "message": "The server restarted before the operation finished. Start it again."
  }
}
```

  Library IDs are client-assigned (§1.3), so `"movies"` is a valid example value.
- `internal/api/contract_test.go`: add `"### 2.15 Long-running operations (AIP-151)": {of[fractalv1.Operation]()}`.

## 4. Steps

1. Migration `0004_operations.sql` (§3.1). Run `go test ./internal/store/...` to confirm it applies and passes the foreign key check.
2. `internal/operation`: `operation.go` (Options, Runner, New, Open, Close, janitor), `run.go` (Start, Op, the goroutine, result and status conversion, throttled writes), `query.go` (Get, List, Cancel, Delete, Wait, scan, schemas), and the package doc.
3. Unit tests in `internal/operation` (§5).
4. `api.Options.Operations`, `internal/api/operations.go`, and registration in `NewHandler`.
5. Test env: in `newAuthEnv` (`internal/api/auth_test.go`), create `operation.New(db, operation.Options{Now: clock.Now, ProgressInterval: -1})`, `Open` it, `Close` it in `t.Cleanup` (registered after `storetest.Open`, so it runs before the DB closes), register the routes, and keep it as `e.ops`.
6. API tests (`internal/api/operations_test.go`).
7. `serve.go` wiring and the restart test in `cmd/fractal/serve_test.go`.
8. Spec edits, the contract table entry, and `CLAUDE.md` (add `operation` to the `internal/` list, with one line: "`internal/operation`: persisted long-running operations (§2.15); later tasks start them with `operation.Start` and a typed metadata message").
9. `make check`.

## 5. Tests

Test operations use real generated messages: metadata `WarmImageCacheMetadata` and response `WarmImageCacheResponse`. The function is a closure driven by channels: `started`, `proceed` and a result to return. No sleeps-as-synchronisation. Where waiting is needed, use `Runner.Wait` or poll with a deadline.

**`internal/operation` (unit, `storetest.Open`)**

| Test | Proves |
|---|---|
| `TestFollow` | `Start` returns `done: false` with the initial metadata. After `Update(total=3, cached=1)`, `Get` shows it (interval −1). After the function returns, `Get` gives `done: true`, and the `response` Any unmarshals to the returned `WarmImageCacheResponse`. Metadata keeps the last update. (Done when a) |
| `TestCancelRunning` | Cancel while blocked on `ctx`: the result is `CANCELLED`, and fn saw `ctx.Err() != nil`. (Done when b) |
| `TestCancelQueued` | `MaxConcurrent: 1`, a blocking op A, then op B. Cancel B: B is done with `CANCELLED` and its fn counter stays 0. A is unaffected. (Done when b) |
| `TestCancelFinishWins` | fn ignores ctx and returns success after a cancel: the response is kept. |
| `TestCancelDone` | Cancel on a finished op returns nil and changes neither the row nor `update_time`. |
| `TestConcurrencyLimit` | `MaxConcurrent: 2`, three blocking ops: exactly two report `started`, and the third stays `done: false` with its fn not called. Release one, and the third starts. Start order is kept with `MaxConcurrent: 1` and ops A, B, C. |
| `TestErrors` | `apierr.FailedPrecondition(…, violation)` is recorded with code 9, its message and the `PreconditionFailure` detail. `errors.New("x")` gives code 13 and `internal error`, and the cause is not stored. A panic gives code 13, and the runner survives to run another op. |
| `TestNilResponse` | A nil response gives `response` = `google.protobuf.Empty`. |
| `TestProgressThrottle` | Interval 1h: the first `Update` is written, the second is not yet, and finishing writes the newest. Interval 20ms: the second update shows up through polling `Get` within 1s without finishing (trailing write). |
| `TestRestartCrash` | Runner 1 starts a blocking op and is abandoned (not closed, its fn left blocked until cleanup). Runner 2 on the same DB: `Start` before `Open` is UNAVAILABLE. `Open` marks the op done with code 10 and the exact interrupted message. Runner 1's later finish leaves the row unchanged (the `done = 0` guard). (Done when d, unit) |
| `TestCloseInterrupts` | `Close` with a running op that honours ctx, and a queued one: both end with code 10. An op that ignores ctx past `Close`'s deadline is marked code 10 by the sweep, and its late result does not overwrite it. `Start` after `Close` is UNAVAILABLE. A second `Close` is fine. |
| `TestScope` | Get, List, Cancel and Delete with `Scope{UserID: B}` on A's op: NOT_FOUND and nothing changes. On an owner-less op: NOT_FOUND. With `All`: everything visible. |
| `TestList` | Newest first by `create_time` (clock advanced between starts). Ties by ID with an equal clock. `done = true` / `done = false` filters. `createTime > "…"` is INVALID_ARGUMENT (not filterable). Paging with size 1 covers all rows with no repeats, including while a new op is inserted mid-paging. Total is correct. |
| `TestDelete` | A finished op is deleted and Get gives NOT_FOUND. An unfinished one is FAILED_PRECONDITION with the `OPERATION_NOT_DONE` violation, and the row is still there. |
| `TestRetention` | Ops finished 8 days ago are deleted by `Open`'s sweep. Those finished 6 days ago, and unfinished ones, remain. |
| `TestUserDeleted` | Deleting the owning user (raw `DELETE FROM users`) leaves the op with a NULL owner. A running op still finishes and is recorded. |

**`internal/api/operations_test.go` (through the router, `newAuthEnv` + `world()`)**

| Test | Proves |
|---|---|
| `TestOperationsDoneWhen` | One flow through HTTP. The member starts an op with `operation.Start(…, w.memberUser.Id, …)`. GET shows progress, then the result. A second op is cancelled by `POST …:cancel` (body `{}`), and GET after `e.ops.Wait` shows `error.code` 1. `GET /v1/operations` lists both, newest first, with `totalSize` 2, and `?filter=done = false` lists none once both are done. JSON shape: the `metadata["@type"]` string is `type.googleapis.com/fractal.v1.WarmImageCacheMetadata`. (Done when a–c) |
| `TestOperationsVisibility` | The admin's op, and an owner-less op, are 404 for the member on GET, cancel and delete, and absent from the member's list. A key the member owns sees the member's ops. The owner (SERVER_MANAGE) sees every op in the list and can cancel and delete the admin's op. An admin-created key restricted to `LIBRARY_READ` sees only that admin's own ops. (Missing permission) |
| `TestOperationsNotFound` | GET, cancel and delete of `op_nobody` → 404 `NOT_FOUND`. |
| `TestOperationsInvalid` | `?filter=done =` and `?filter=bogus = 1` → 400. `?pageSize=-1` → 400. `?orderBy=done` → 400 (unknown parameter). A list page token on a different filter → 400. Cancel with body `{"bogus":1}` → 400. Delete of a running op → 400 `FAILED_PRECONDITION`. |
| `TestOperationsUnauthenticated` | No token → 401 on all four. |

**`cmd/fractal/serve_test.go`**

| Test | Proves |
|---|---|
| `TestServeFailsInterruptedOperations` | Run 1 of `serve` on a temp data dir: `POST /v1/auth:setup` (body as in `authEnv.setup`) gives an access token and user ID, then stop. With the server stopped, `store.Open` the same file and insert an op row (`done = 0`, metadata = a marshalled `Any` of `ScanLibraryMetadata`, owner = that user). Run 2: wait for ready, then `GET /v1/operations/{id}` with the run-1 token gives `done: true`, `error.code` 10 and the interrupted message. (Done when d, end to end) |

**Spec / contract:** `go test ./internal/api -run TestContract` covers the new example. `filtertest` is unaffected, because no `filter=` code span is added.

## 6. Decisions and assumptions

The spec says nothing on these points. Each is settled here and written into §2.4 / §2.15 (step 8).

1. **Visibility is by owner, with `NOT_FOUND` for others.** The task says "callers see their own; `SERVER_MANAGE` sees all". An opaque operation ID reveals what someone else is doing (an import, a scan), so 404 rather than 403, as §2.4 does for hidden libraries. No permission beyond signing in is needed, because the permission that started an operation was checked when it started. Server-started operations have no owner and only `SERVER_MANAGE` sees them.
2. **Interrupted = `ABORTED` (10), with the message "The server restarted before the operation finished. Start it again."** `UNAVAILABLE` suggests the same call will work later, and `INTERNAL` suggests a bug. `ABORTED` says that the work stopped part-way. The same status is used for a graceful shutdown and a crash, so clients have one case to handle. Operations are never resumed: none of the §2.15 kinds is worth resuming, and re-running is safe for all of them.
3. **Cancel is best effort, as in AIP-151.** The result is `CANCELLED` (1). A function that completes anyway keeps its result. Cancelling a finished operation is a no-op success, which makes retries safe.
4. **Delete requires `done`.** `google.longrunning` says delete never cancels. Deleting a running record would leave a goroutine writing to nothing, and would lose the only handle for cancelling it. `FAILED_PRECONDITION` with a clear message is simpler than cancel-and-delete.
5. **Concurrency limit is 4, fixed.** The spec has no setting, and §7 is owned by task 08 (not merged). `Options.MaxConcurrent` is the hook if a setting is ever added. A single shared pool is enough for v1. If a long scan ever starves a seconds-long alignment, a per-kind limit can come later.
6. **Retention is 7 days**, matching export archives (§7.10). Without it, every scan adds a row forever.
7. **Progress is throttled to 1 write a second.** SQLite has one writer, and scans update per file. `GET` reads the row, so it is at most about a second stale. An in-memory overlay is not worth the complexity.
8. **`ListOperations` filters only on `done`, has no `orderBy`, and sorts newest first.** `Operation` has no other scalar field. The proto has no `order_by`, so `orderBy` is rejected as an unknown parameter. Sorting by a hidden `create_time` uses a separate order schema, so that `createTime` is not accepted in `filter`.
9. **The operation's ctx does not come from the request.** It derives from the runner's base context. Values such as the principal are not carried: a function that needs the caller captures what it needs when it is started.
10. **Storage is binary protobuf**, not JSON (§3.1).
11. **No operation event topic.** §11.4 has none, and task 11 does not exist.
12. **Test operations use `WarmImageCacheMetadata` / `WarmImageCacheResponse`.** They are real generated types, so `Any` resolves through the global registry and JSON output works exactly as it will for real kinds. No test-only proto is added.

## 7. Risks

- **The ordering of finish, cancel and close.** Three paths can end an operation: the goroutine, a direct cancel and `Close`'s sweep. The `WHERE done = 0` guard on every finishing write is what keeps the first result. Every path must use it, and `TestRestartCrash` and `TestCloseInterrupts` check the late writer. Run the package tests with `-race` (`make test` already does).
- **Goroutines writing after `db.Close`.** An operation that ignores ctx past `Close`'s deadline may write to a closed DB. That write must fail quietly (logged at debug level), not panic. Tests must not leak blocked functions past their cleanup: unblock them in `t.Cleanup`, registered before the runner's `Close`.
- **The gate opening before `Open` returns.** This is documented in §3.4 and harmless now. Later tasks that call `Start` from a request will see a rare UNAVAILABLE during start-up, which is the correct answer.
- **`Any` with a type that is not registered.** Reading back a stored `Any` whose message was later removed would make protojson fail with INTERNAL. Nothing is released, and retention limits exposure. No mitigation now.
- **The `done` CHECK constraint.** A bug in the result writer shows up as a constraint error rather than a bad row. That is intended, but make sure the error is logged with the operation ID.
- **The spec example and contract test.** The example must decode into `fractalv1.Operation` with the global registry. Run `TestContract` after editing, and keep the example's fields to those of `ScanLibraryMetadata`.
