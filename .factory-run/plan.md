# Task 09: filesystem inspection and storage locations

Methods 34–38 (storage locations) and 44–47 (filesystem). Spec §7.2.2, §7.8, §7.9 (all of §7.9.1), §7.11. Task 08 is merged: settings, `Profiles` and the `Check` hook exist.

Revised after two plan reviews; §8 says where each finding is addressed.

## 1. Scope

**Build:**
- `internal/fsaccess`: confined path resolution, browse, complete, validate, list roots, bounded disk calls.
- `internal/storage`: storage location CRUD, one default at a time, health monitor, marker file, `/readyz` checks.
- The nine endpoints, a rate limiter for the filesystem ones, migration `0006`, wiring in `serve`.
- Existence check for `settings.transcoding.defaultStorageLocationId` (task 08 left it for this task).
- Spec, `CLAUDE.md` and `plan.md` updates (§3.9).

**Leave to later tasks** (no tables, no stubs beyond the two hooks):
- Libraries (task 12). There is no libraries table, so the library side of the overlap checks reads an injected `LibraryDirectories` func, nil in production until task 12.
- Placement and pending bytes (task 16). Rendition records, and so the rendition count and bytes that drive delete refusal (task 21). Both come through one injected `Usage` func, nil in production (all zero).
- Events (task 11), `/v1/health` and the image cache readiness check (task 39), web UI.
- Worker write failures marking a location `DEGRADED` (task 19).

No `.proto` change is needed: `filesystem.proto` and `storage_location.proto` already define everything. Do not edit `internal/gen`.

## 2. Acceptance criteria

Done-when:
- [ ] `..` cannot leave a root (`browse`, `complete`, `validate`).
- [ ] A symlink leaving a root is listed with `readable: false` and cannot be descended (403).
- [ ] A root that is itself a symlink works through both its configured and its real path.
- [ ] A path outside the roots gives a byte-identical 403 whether or not it exists.
- [ ] Filesystem methods are rate limited (429), separately from other endpoints.

§7.9.1 and the build list:
- [ ] All four filesystem methods and all five storage methods need `SERVER_MANAGE` (401 without a token, 403 for a member or another token plane).
- [ ] No response holds file contents. With no roots configured every path is 403 and `listRoots` is empty.
- [ ] Large directories paginate; `childDirectoryCount` is `-1` past its cap; directories (including links to them) sort first, then case-insensitively.
- [ ] One bad symlink (loop, over-long or non-UTF-8 target) never fails a listing.
- [ ] Storage CRUD supports `validateOnly`, `updateMask`, `etag`, filter, `orderBy` and paging.
- [ ] At most one location is default, enforced in the database.
- [ ] The monitor reports `state`, capacity and free space; an unmounted drive (marker gone) is `UNREACHABLE`, and stays so through any update except an explicit re-adopt.
- [ ] No marker operation follows a symlink, blocks on a FIFO, or changes a file other than `.fractal-storage` and its own temp files.
- [ ] A hung mount does not hang requests or `/readyz`, does not stop other roots and locations from being browsed, validated, created or deleted, and does not pile up stuck calls.
- [ ] A path under a hung root is 503, not 403, even when it is the only root.
- [ ] The response to create or re-adopt reflects a probe started after the marker was written.
- [ ] A `validateOnly` delete changes nothing: row, settings, marker and state stay.
- [ ] A storage path inside or containing a library is refused (`NESTED_UNDER_LIBRARY`, `CONTAINS_LIBRARY`), and `validate?purpose=LIBRARY` reports the reverse.
- [ ] A location that holds renditions cannot be deleted.
- [ ] `/readyz` has a `storage:{id}` entry per enabled location and discloses no path or error text.
- [ ] `make check` passes; spec, `CLAUDE.md` and `plan.md` updated.

## 3. Design

### 3.1 Confined resolution (`internal/fsaccess/resolve.go`)

This is the security core. Do not use `filepath.Clean`, `filepath.Abs` or `filepath.EvalSymlinks` on client input: lexical `..` removal is wrong after a symlink.

```go
type FS struct{ /* configured roots, hooks, guards */ }
type Options struct {
    Roots              []string // cfg.BrowseRoots, absolute and cleaned
    LibraryDirectories func(ctx context.Context) ([]string, error)          // nil = none
    StorageLocations   func(ctx context.Context) ([]StoragePath, error)     // nil = none
    Timeouts           Timeouts          // zero = the defaults of §3.2
    BeforeIO           func(path string) // tests only: called inside each bounded call
}
type StoragePath struct{ ID, Path string; Unreachable bool }

type resolved struct {
    path   string      // canonical
    root   string      // real root containing it (longest match)
    info   fs.FileInfo // nil if it does not exist or cannot be statted
    denied bool        // a component inside the roots could not be searched
}
func (f *FS) resolve(roots rootSet, p string) (resolved, error) // apierr 400, or the one 403
```

**Per request, resolve the configured roots** into a `rootSet` (trusted, unrestricted walk; a missing part stays lexical, so an unmounted root still works as a name). Each root is its own bounded call (§3.2). Collect the *real roots*, the *waypoints* (every prefix visited while resolving each root, including symlinks along the way and their targets) and the *hung roots*.

A hung root resolves to nothing, so it needs its own entries, or a path under an only root `/mnt/nas` is refused at `/mnt` with the 403. `FS` remembers each root's last successful resolution (behind a small lock). For a root that did not answer, the hung set is its configured path plus the remembered real path, and **every lexical prefix of both is added to the waypoints**. A root configured as a symlink that has never answered is known only by its configured path.

**Walk the client path** component by component from `/`, keeping `cur` (already physical) and a queue of remaining components:
- `""` and `.`: skip.
- `..`: `cur = Dir(cur)`. If `cur` was missing or not a directory, the path as written does not exist.
- Otherwise `next = Join(cur, name)`. **Before touching the disk**: if `next` is a hung root or lexically inside one, return `UNAVAILABLE`; else require that `next` is inside a real root or is a waypoint, or return 403 at once.
- `Lstat(next)`. For a symlink, `Readlink`, put the target's components at the front of the queue (reset `cur` to `/` if absolute), and count hops: more than 40 is `INVALID_ARGUMENT`.
- `ENOENT`/`ENOTDIR`/`EACCES`/`ENAMETOOLONG`: keep walking lexically; remember how many trailing components are missing, so `..` pops them before real resolution resumes. The allow check above still applies.

At the end, `cur` must be inside a real root (a waypoint is not enough), else the same 403.

Because nothing outside the roots and their waypoints is ever statted, the 403 cannot depend on what exists there, in message or timing. It is one constant error: `PERMISSION_DENIED`, "the path is outside the server's browse roots (--browse-roots)". Never put a path in it.

"Inside" compares path components (`filepath.Rel`), never string prefixes: `/mnt/media2` is not in `/mnt/media`.

Client input that is empty (where required), relative, over 4096 bytes, holds NUL or is not UTF-8 is `INVALID_ARGUMENT`. So is a canonical result that is not UTF-8 (it cannot be returned). These input rules do not apply to link targets met during the walk.

**After resolving, use `os.Root`** (`os.OpenRoot(resolved.root)`, then the relative path) to open and stat, so a symlink swapped in afterwards cannot escape. Open only after `Lstat` says directory, with `O_NONBLOCK`, so a FIFO cannot block.

### 3.2 Bounded disk calls (`guard.go`)

A call on a dead network mount can block for ever and cannot be cancelled. Every disk access made for a request or by the monitor goes through one helper:

```go
// Do runs fn in its own goroutine and waits at most timeout. Calls with the
// same key join the one already running, so a key never has two goroutines.
// Once that one has outlived its timeout, Do returns ErrHung at once until it
// ends. With maxHung stuck calls (0 = no limit) new calls get ErrHung too.
func Do[T any](ctx context.Context, g *Guard, key, path string, timeout time.Duration,
    fn func(ctx context.Context) (T, error)) (T, error)
```

`fn`'s context carries the deadline but not the caller's cancellation (others may have joined); loops in `fn` check it. Shared results are read-only. The key names the operation and all its arguments.

| Call | Key | Timeout | On `ErrHung` |
|---|---|---|---|
| the work of one client request (filesystem methods, storage path checks) | method and parameters | 15s | `UNAVAILABLE`, "the filesystem did not answer in time" |
| one configured root | root | 2s | a hung root (§3.1) |
| one symlink met while listing | link path | 2s | listed as dangling |
| `stat`/`access` of one entry on the page | entry path | 2s | listed with its `readdir` type, unreadable, size 0 |
| child count of one entry | entry path | 2s | `-1` |
| canonicalise and stat one other location or library | its path | 2s | lexical comparison only |
| monitor probe | location, path and generation (§3.7) | 5s | `UNREACHABLE` |
| marker write; marker removal | operation, location and path | 5s | `UNAVAILABLE`; give up |

The first two client-driven groups (requests; symlinks, entries and counts) each use a guard with `maxHung` 64, because a client can name ever more paths under one dead mount. Roots, overlap, probes and markers use an unlimited guard: their keys come from configuration and rows. (A generation in the probe key cannot pile up goroutines on a dead mount: only a create, path change or re-adopt makes a new one, and each must first pass the path checks and marker write, which fail there.) `storage` uses the `FS` guards, so one `BeforeIO` hook injects a hang anywhere.

### 3.3 Filesystem methods (`browse.go`, `complete.go`, `validate.go`, `roots.go`)

All `GET`, permission `SERVER_MANAGE`, rate limited.

**Waiting budget.** Per-entry calls (symlinks, entry stats, child counts) run one after another, so a few links into a dead submount of a healthy root could use up the request's 15s and turn the whole listing into a 503. Each browse or complete request therefore adds up the time it has waited on calls that ended in `ErrHung`; at 6s it makes no more per-entry calls. What is left is listed as in the `ErrHung` column above (dangling, `readdir` type, count `-1`) and the request returns 200. Healthy calls do not count against the budget, however slow the directory.

**Browse** (`/v1/filesystem:browse`)
- `path` required. 403 outside; `NOT_FOUND` if missing; `INVALID_ARGUMENT` if not a directory; `FAILED_PRECONDITION` if the server cannot read it.
- `response.path` is canonical. `parentPath` is `Dir(path)` if that is inside a real root, else `""`.
- Entry `path` is `canonicalDir/name`. `includeHidden=false` drops names starting with `.`. Skip names that are not UTF-8.
- **Listing has two phases.**
  1. *Classify every entry*, since order, `includeFiles=false` and `totalSize` depend on it. Read names in batches; more than 100,000 entries is `FAILED_PRECONDITION`. Non-links take the type `readdir` gives, with no stat. **Every symlink** is resolved with `resolve`, under the same entry cap and `ctx`:
     - Leaves the roots (the 403): `type: OTHER`, `isSymlink`, `readable`/`writable` false, size 0, the link's own `modifyTime`, count `-1`. Report nothing about the target. Listed even with `includeFiles=false`, since its type is unknown.
     - **Any other resolve error** (loop, over-long, non-UTF-8, hung) and a target that does not exist: dangling, `type: OTHER`, `readable: false`, listed only with `includeFiles`. No per-entry error fails the listing.
     - Otherwise the target's type.
  2. *Filter, sort, cut the page*, then stat and access-check **only the page's entries** (size, time, `readable`, `writable`, child count).
- `includeFiles=false` otherwise returns directories only.
- Order: directories, then everything else; within each, `(filter.Fold(name), name)`. The page cursor is that key (`api.EncodePageToken`/`DecodePageToken`, `PageSize`). `totalSize` is the number of entries after filtering.
- `childDirectoryCount`: for readable directories on the page, real directories plus symlinks resolving to directories inside the roots (hidden ones only with `includeHidden`). `-1` if the directory has more than 1,000 entries, is unreadable, is not a directory, or the request has already examined 20,000 child entries.
- `readable`/`writable` use `access(2)` (plus search permission for directories).

**Complete** (`/v1/filesystem:complete`)
- `prefix` required and absolute. Split after the last `/` into `dir` and `base`; `base` is only a name prefix, even when it is `.` or `..`.
- Resolve `dir` (403 outside). A missing, non-directory or unreadable `dir` gives no candidates and 200.
- Match names by case-sensitive prefix; hidden names only if `base` starts with `.`. Classify **every matching entry** as in browse phase 1 (links leaving the roots and dangling links are candidates of type `OTHER`). Files and directories, in browse order.
- `limit`: 0 means 20, maximum 100, negative `INVALID_ARGUMENT`.
- Candidate `path` is the client's `dir` text plus the name, so it extends what was typed. `commonPrefix` is computed over **all** matches, not just the returned ones, cut at a rune boundary; a single directory match gets a trailing `/`; no match returns `prefix`.

**ListRoots** (`/v1/filesystem:listRoots`)
- One entry per configured root, in order, with the configured `path`; `isSymlink` and the target's type as usual. A missing or hung root is listed with `type: OTHER`, `readable: false`.

**Validate** (`/v1/filesystem:validate`)
- `path` and `purpose` required. 403 outside; a missing path is a 200 with `exists: false`.
- Fields: `exists`, `isDirectory`, `readable`, `writable`, `totalBytes`/`availableBytes` (statfs, 0 if missing). No writes: these are `access(2)` checks.
- `suitability` is the worst issue severity, `OK` if there are none.

| Code | Severity | When |
|---|---|---|
| `NOT_FOUND` | ERROR | does not exist |
| `NOT_A_DIRECTORY` | ERROR | |
| `NOT_READABLE` | ERROR | |
| `NOT_WRITABLE` | ERROR | `STORAGE_LOCATION`, `IMAGE_CACHE` |
| `NESTED_UNDER_LIBRARY` | ERROR | `STORAGE_LOCATION`, `IMAGE_CACHE`: path is a library directory or inside one |
| `CONTAINS_LIBRARY` | ERROR | same purposes: a library directory is inside the path |
| `NESTED_UNDER_STORAGE_LOCATION` | ERROR | `LIBRARY`: path is a location or inside one |
| `CONTAINS_STORAGE_LOCATION` | ERROR | `LIBRARY`: a location is inside the path |
| `ALREADY_STORAGE_LOCATION` | WARNING | `STORAGE_LOCATION`: same directory as a location (an edit form validates its own path) |
| `OVERLAPS_STORAGE_LOCATION` | ERROR for `STORAGE_LOCATION`, WARNING for `IMAGE_CACHE` | inside or containing a location |

**Overlap** (`overlap.go`): canonicalise each stored or library path (unrestricted walk), compare by components, and also compare ancestors with `os.SameFile` to catch bind mounts and case-insensitive filesystems. Each other path is one bounded call, all run in parallel. For a location the monitor has as `UNREACHABLE`, and for any call that gets `ErrHung`, skip the disk and compare the stored strings by components. Run the check even when the candidate does not exist yet.

Export for `storage` and task 12: `Validate(ctx, path, purpose) (*fractalv1.ValidateFilesystemPathResponse, error)`, a variant that skips one location ID, and `Canonical(ctx, path) (string, error)` (403 outside roots).

`diskusage_{linux,bsd,other}.go`: `DiskUsage(path) (total, available int64, err error)` using `Bavail` (on Linux times `Frsize`, falling back to `Bsize`), clamped to int64. `other` returns an error so the module still compiles. Keep `access(2)` and the `O_NOFOLLOW`/`O_NONBLOCK` open in `_unix.go` files with `_other.go` fallbacks (the fallback open: `Lstat`, open, `os.SameFile`).

### 3.4 Rate limit (`internal/api/ratelimit.go`)

A small token bucket per user ID (API keys share their user's), no new dependency:

```go
func NewRateLimiter(burst int, perSecond float64, now func() time.Time) *RateLimiter
func RateLimit(l *RateLimiter) Middleware // after Require
```

One limiter for the four filesystem routes: burst 60, 10 per second. Refused: `RESOURCE_EXHAUSTED` (429) with `Retry-After`. Denied-path requests consume tokens. Requests rejected by auth do not. `api.Options.FilesystemLimiter` (nil = default) lets tests inject a clock.

### 3.5 Schema (`internal/store/migrations/0006_storage_locations.sql`)

```sql
CREATE TABLE storage_locations (
    id             TEXT PRIMARY KEY,
    display_name   TEXT NOT NULL DEFAULT '',
    path           TEXT NOT NULL UNIQUE,   -- canonical
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    is_default     INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    reserved_bytes INTEGER NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
    revision       INTEGER NOT NULL DEFAULT 1,
    create_time    INTEGER NOT NULL,
    update_time    INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX storage_locations_one_default ON storage_locations (is_default) WHERE is_default = 1;
```

Health and space live in memory only. Add `store.PrefixStorageLocation = "sl_"`.

### 3.6 Storage service (`internal/storage`)

Follow `transcode.Profiles` for CRUD shape, etag (`id`, `create_time`, `revision`), `ListSchema` and errors.

```go
type Options struct {
    Settings *settings.Service
    FS       *fsaccess.FS
    Usage    func(ctx context.Context, q store.Querier) (map[string]Usage, error) // nil = none
    Log      *slog.Logger
    Now      func() time.Time
    Interval time.Duration // 30s
    Probe    ProbeFunc     // tests; nil = real
}
type Usage struct{ Renditions int32; UsedBytes, PendingBytes int64 }
// Create, Get, List, Update, Delete; Open(ctx), Close(); Checks(ctx) []*fractalv1.HealthCheck
// CheckDefaultLocation: a settings.Options.Check
// Paths(ctx) ([]fsaccess.StoragePath, error), with Unreachable from the monitor
```

`fsaccess` must not import `storage`; `serve` passes `Paths` in as a closure.

**Endpoints**, all `SERVER_MANAGE`:

| Method | Route | Notes |
|---|---|---|
| Create (34) | `POST /v1/storageLocations?id=` | `id` optional, else `sl_…`; `store.ValidID`; taken is `ALREADY_EXISTS` |
| Get (35) | `GET /v1/storageLocations/{storageLocation}` | `NOT_FOUND` |
| List (36) | `GET /v1/storageLocations` | filter/sort: `id`, `displayName`, `path`, `enabled`, `isDefault`, `reservedBytes`, `createTime`, `updateTime`; default `id` |
| Update (37) | `PATCH …` | `updateMask` required; stale `etag` is `ABORTED`; unchanged keeps the etag |
| Delete (38) | `DELETE …?etag=&validateOnly=` | |

Fields: blank `displayName` becomes the ID; `enabled` and `isDefault` as sent; `reservedBytes >= 0`.

**Path rules** (`validateOnly` runs them all):

| Condition | Error |
|---|---|
| empty, relative or malformed | `INVALID_ARGUMENT` on `storageLocation.path` |
| outside browse roots | the constant 403 |
| missing or not a directory | `INVALID_ARGUMENT` on `storageLocation.path` |
| not readable or writable (also writes and removes a temp file, except with `validateOnly`) | `FAILED_PRECONDITION` |
| nested in or containing a library | `FAILED_PRECONDITION`, violation type = the issue code |
| same directory as another location | `ALREADY_EXISTS` |
| nested in or containing another location | `FAILED_PRECONDITION`, `OVERLAPS_STORAGE_LOCATION` |

**When they run, and when the marker is written:**
- Create: always.
- Update, **re-adopt**: the request's `updateMask` is exactly `path` (one entry). Rules and marker apply even if the path is unchanged.
- Update, **path change**: the mask names `path` among others, and the new value's canonical form differs from the stored path. Rules and marker apply.
- Update, anything else: **the path is neither checked nor its marker written.** If the sent string equals the stored one, do not touch the disk at all; if it differs only in spelling (canonical form equal), resolve it and stop there. So `updateMask=path,displayName,enabled` can disable a dead drive and leaves it `UNREACHABLE`.

The canonical path is what is stored and returned.

**Order for create, re-adopt and path change:**
1. Path rules (disk checks), outside the service mutex, as one bounded call.
2. Take the mutex and re-read the rows. For an update, `NOT_FOUND`, the `etag` check and the mask are applied **to the row read here**, so a concurrent change (such as losing `isDefault`) is not overwritten; this holds for every update, path or not. If that row now needs a path change that step 1 did not check, return `ABORTED`. For a create, check the ID is free. Repeat the lexical same-directory and overlap checks. A request that fails here has written no marker, so it cannot clobber another location's.
3. `validateOnly` stops here.
4. Write the marker (bounded). On failure, return the error and write no row.
5. Insert or update in one DB transaction. If it fails, remove the marker just written (only if it holds this ID; skip this undo when the location already existed at that path).
6. Still holding the mutex, give the location a new generation (§3.7). Release it, then probe (bounded) under that generation so the response has a state. The generation is part of the guard key, so this probe cannot join a ticker probe that read the marker before step 4 wrote it.

A path change leaves the old directory's marker alone.

**Default:** setting `isDefault: true` clears the previous default in the same transaction, bumping its revision and `update_time`. Do not auto-pick a default.

**Delete**, through `settings.Update` as `Profiles.Delete` does, in one transaction: not found, etag, then `Usage` renditions > 0 is `FAILED_PRECONDITION` (`STORAGE_LOCATION_IN_USE`); if it is `transcoding.defaultStorageLocationId` then `FAILED_PRECONDITION` when the policy is `FIXED`, else clear the setting. **With `validateOnly`, return here.** `settings.Update` rolls back a dry run and returns a nil error, so a nil error alone does not mean the row is gone. After a real commit **and after releasing the mutex**, drop its monitor state and remove its marker: bounded, best effort, only if it is a regular file holding this ID. Never remove anything else.

**Output:** `capacityBytes`, `availableBytes` and `state` from the monitor; `usedBytes`, `renditionCount`, `pendingBytes` from `Usage`; `effectiveAvailableBytes = available - reserved - pending` (may be negative). The etag ignores monitor values.

**Settings check:** a non-empty `defaultStorageLocationId` must exist (`INVALID_ARGUMENT` on `settings.transcoding.defaultStorageLocationId`). `serve` and the API test helper compose it with `transcode.CheckDefaultProfiles`.

**No disk I/O inside a DB transaction**, and every disk call made while holding the mutex is bounded, so a dead location cannot block work on another.

### 3.7 Marker and health monitor (`marker.go`, `probe.go`, `monitor.go`)

**Marker.** An unmounted drive leaves an empty, writable mount point, and output would silently fill the system disk. `{path}/.fractal-storage` holds the location ID. It is written only as §3.6 says: never on re-enable or by the monitor. Anyone who can write to that directory can plant something under this name, so:
- **Write:** `os.CreateTemp(path, ".fractal-storage-*")` (exclusive), write the ID, chmod 0644, sync, close, `os.Rename` over `.fractal-storage`. Never open the existing name for writing: rename replaces a symlink or FIFO without touching a link's target. If the rename fails (a directory is in the way), remove the temp file and return `FAILED_PRECONDITION`.
- **Read:** open with `O_NOFOLLOW|O_NONBLOCK`, require a regular file by `fstat` and at most 256 bytes, read through `io.LimitReader`. Missing, link, FIFO, directory, too big or another ID all mean "not this location".
- **Remove:** only after that read returns this location's ID.

**Probe**, in this order:
1. Stat; not a directory or failing is `UNREACHABLE`.
2. Read the marker; not this location is `UNREACHABLE`, **and nothing has been written**.
3. statfs; failing is `UNREACHABLE`.
4. Create, write and remove a temp file (`.fractal-probe-*`). Failure is `DEGRADED`, except `ENOSPC`/`EDQUOT` (a full disk is capacity, not health: `OK`).
5. Otherwise `OK`.

A probe is a bounded call: timed out or still stuck is `UNREACHABLE`. Probe locations in parallel. Disabled ones are probed too. Log state changes with the cause.

`Open` probes everything once, then starts the ticker. `Close` stops it, without waiting for stuck probes.

**Cached state** (state, space, generation per location) has its own lock, `healthMu`, never held across a disk or database call. Get, List, `Paths` and `/readyz` take only that one: the service mutex can be held for a 5s marker write on a hung mount, and reads must not wait for it.

**Generations** come from one counter, so a value is never reused, even by a deleted and recreated ID. Create, path change and re-adopt set a new one; delete drops the entry. The monitor takes the service mutex only to snapshot rows with their generations, and stores a result under `healthMu` only if the entry still has that generation (a re-adopt does not change the row revision).

### 3.8 Readiness and wiring

`rd.Register(storageSvc.Checks)`: one `storage:{id}` per **enabled** location. `OK` to `OK`, `DEGRADED` to `DEGRADED` (still ready), `UNREACHABLE` to `FAILED` (503), not yet probed to `RUNNING`. Set `availableBytes` when reachable; never `detail`. No disk I/O in the request.

- `api.Options`: `Filesystem *fsaccess.FS`, `Storage *storage.Service`, `FilesystemLimiter`. Add `registerFilesystem` and `registerStorageLocations` (nil means no routes), in `handler.go` and in `newAuthEnv`.
- `serve.go`: build `FS` and the storage service; after `cfgSvc.Open` call `storageSvc.Open` and only then `settingsStarted`, so `/v1` waits for the first probe without a new check name; `Close` on shutdown. A comment there names the nil `LibraryDirectories` hook (task 12) and `Usage` hook (pending bytes: task 16; renditions: task 21).

### 3.9 Documents

- Spec: §1.3 (`sl_`, optional `?id=`); §7.1 validation (default location must exist; deletion clears it); §7.8 (path rules, canonical path, browse-root requirement, overlap refusal, marker and re-adopt, state rules, one default, delete refusal, `used_bytes` = rendition bytes, list fields); §7.9 (resolution rule including refusal of aliases outside the roots, browse and complete details and caps, `UNAVAILABLE` for an unanswering filesystem, issue code table, rate limit); §7.11 (storage status mapping). Add no JSON or `filter=` examples, or update `contract_test.go` and `filtertest`.
- `CLAUDE.md` layout: `fsaccess`, `storage`.
- `plan.md`: section E lists both packages; task 12 gains "wire `LibraryDirectories` and apply `fsaccess` validation with purpose `LIBRARY` to library directories"; **task 16** gains "wire `storage.Options.Usage` for pending bytes, and place only on `OK` locations"; **task 21** gains "add rendition count and bytes to `storage.Options.Usage`, which makes delete refusal live".

## 4. Steps

1. `fsaccess` guard and resolver with their tests (write the adversarial table first).
2. Browse, complete, list roots; disk usage; overlap and validate.
3. Migration, `store` prefix, marker, `storage` CRUD, settings check.
4. Probe, monitor, readiness checks.
5. Rate limiter, API handlers, wiring, API and serve tests.
6. Documents; `go mod tidy` if imports changed; `make check`.

## 5. Tests

Use `t.TempDir()`, resolved with `EvalSymlinks`, holding a root and an `outside` sibling. Skip permission-bit tests when `os.Geteuid() == 0`, and use the injected probe for failures. Hang tests block `BeforeIO` for chosen paths on a channel that cleanup closes, use millisecond timeouts, and run with `-race`.

| Criterion | Test |
|---|---|
| `..` | `fsaccess` table: `root/../outside`, `root/a/../../x`, `root/link/..`, `root/missing/..`, `root/../root/a` (allowed), sibling `root2`; same through all three methods |
| Escaping symlink | listed as `OTHER`/unreadable; browse, complete, validate through it 403; identical for existing and dangling targets; relative, absolute and chained links; browsing a loop is 400 |
| Symlinked root | configured as a link (including a two-hop link): configured and real paths work, `parentPath` empty, `listRoots` shows the link; missing root |
| Same 403 | API test comparing status and body for existing, missing, unreadable and `outside/x/../../root` variants |
| Rate limit | API test with a fake clock: burst, 429 with `Retry-After`, refill, separate users, `/v1/settings` unaffected |
| Permissions, planes | table over all nine routes |
| No contents, listing | sentinel file content never appears; hidden, `includeFiles`, child count caps, non-directory, FIFO |
| Order and paging with links | directory mixing links to directories and files with real ones, paged at size 1 and 2, with and without `includeFiles`: links to directories sort with directories, `totalSize` is stable, `commonPrefix` covers them |
| Bad links | directory holding a loop, an over-long target and a non-UTF-8 target: browse and complete return 200, each listed as dangling |
| Guard | concurrent calls share one goroutine; a stuck key returns at once without a new call; recovers when released; `maxHung` |
| Hung root | other roots still browse and list; `listRoots` shows it unreadable; a path under it is `UNAVAILABLE` |
| Hung only root | a root sharing no parent with another, alone: it and paths under it are `UNAVAILABLE`, an unrelated path is the 403; a symlinked root that answered once and then hangs is `UNAVAILABLE` by its real path too |
| Waiting budget | many links into one blocked directory, with a short per-call timeout and budget: browse and complete return 200, and no further calls are made once the budget is spent |
| Stale probe | block a ticker probe after its marker read (marker gone), re-adopt, expect `OK` in the response; release the old probe, state stays `OK` |
| Dry-run delete | after `validateOnly` delete: row, default setting and marker remain, state is still `OK` |
| Reads during a hung write | with a marker write blocked, Get, List and `/readyz` return at once |
| Concurrent update | two updates from one etag: one is `ABORTED`; an update without an etag does not restore a lost `isDefault` |
| Hung entry or link target | browsing its parent returns 200 with it listed |
| Hung location | with one location's directory blocked: validate, create, update and delete of another succeed, and delete of the hung one succeeds; a nested path is still refused lexically |
| Validate | each issue code, with fake library and storage funcs |
| CRUD | success, not found, invalid input, duplicate ID and path (existing marker intact), mask, etag, `validateOnly` writes no row and no file, filter and order, one default (including concurrent creates), failed insert removes the marker |
| Marker safety | `.fractal-storage` symlinked to another file: create and re-adopt replace the link and leave the target byte-identical; probe reports `UNREACHABLE` even if the target holds the ID, and writes nothing; delete leaves link and target; FIFO and oversized marker do not block or load; a directory there is `FAILED_PRECONDITION` |
| Re-adopt | with the marker gone: `updateMask=path,displayName,enabled` with the same path (also with a trailing slash) leaves it `UNREACHABLE` with no marker; `updateMask=path` makes it `OK` |
| Libraries | create and update refused with a fake `LibraryDirectories`, both directions |
| Delete | fake `Usage` refuses; FIXED default refuses; other default is cleared; marker removed |
| Monitor | marker removed or directory gone → `UNREACHABLE`; injected failure → `DEGRADED`; hung probe times out and does not stack |
| Readiness | statuses and 503; disabled omitted; no path in body |
| Wiring | `cmd/fractal` serve test: create a location under `--browse-roots`, restart, `/readyz` lists it |

## 6. Decisions and assumptions

The issue says "use your recommendations", so these were decided without asking.

1. **Storage paths must be inside the browse roots.** The server writes and later deletes there, `:validate` (the pre-flight) can only answer inside roots, and the roots are the operator's boundary. Consequence: with `--browse-roots` unset (the default) no location can be created.
2. **Aliases outside the roots are refused**, even if they point into one. Resolving them would mean touching outside paths and revealing what exists. Paths are still canonicalised before the final containment check.
3. **Marker file** to detect unmounted drives. Re-adopting a directory is deliberate: a `PATCH` whose mask is only `path`.
4. **Overlapping storage locations are refused**: they would share item directories and count space twice.
5. **Unreachable enabled location makes `/readyz` 503**, as §7.11 asks for locations "mounted and writable". `/v1` keeps working.
6. `usedBytes` is the bytes of renditions stored there; disk usage is already `capacity - available`.
7. `?id=` is optional for locations (`sl_` when omitted).
8. Hooks, not placeholder tables, for libraries and renditions.
9. A filesystem that does not answer is `UNAVAILABLE` (503), not an empty or missing result.

## 7. Risks

- **Resolver mistakes** are security bugs. Keep one code path for all methods; do not add shortcuts with `EvalSymlinks` or `Clean` on client input.
- **Unbounded calls slipping in.** Any direct `os` call outside a guarded function, on a request path or under the mutex, brings the hang back.
- **Stuck calls hold OS threads** until the mount returns. The guard limits them to one per key and 64 per client-driven guard; at that limit new client disk calls fail until the mount recovers, healthy paths included.
- **Skipped disk checks** for an unreachable location fall back to names, so a bind-mount alias of its directory would not be detected until it is back.
- **Delete then recreate:** marker removal runs outside the mutex, so a create reusing the same ID and path at that moment can lose its marker. It shows `UNREACHABLE`, and `updateMask=path` fixes it.
- **A late write** from a timed-out marker call can leave a marker for an ID with no row. It is harmless and the next write replaces it.
- **`os.Root` and search-only directories:** it may need read permission on intermediate directories. Report that as unreadable; do not fall back to plain `os.Open`.
- **One unplugged drive takes `/readyz` to 503**, so a load balancer may stop routing. This follows the spec and is worth mentioning in the report.
- **Tests as root** ignore permission bits; CI does not run as root, so check both behave.

## 8. Plan review findings

First review:

| Finding | Addressed in |
|---|---|
| 1. Marker write could overwrite arbitrary files | §3.7 (safe write, read, remove; probe checks before writing), §3.6 (order and undo), tests "Marker safety" |
| 2. Ordinary update could re-adopt an unmounted mount point | §3.6 "When they run", test "Re-adopt" |
| 3. A hung mount still hung requests | §3.1 (per-root), §3.2 (guard), §3.3 overlap, §3.6 (mutex, delete), hang tests |
| 4. Browse and complete on symlinks were contradictory | §3.3 two-phase listing and error rule, tests "Order and paging with links", "Bad links" |
| 5. Wrong task numbers | §1, §3.8, §3.9 |

Second review:

| Finding | Addressed in |
|---|---|
| 1. A hung only root gave 403 | §3.1 (hung set, prefixes as waypoints), test "Hung only root" |
| 2. Probe after re-adopt could join a stale one | §3.2 (generation in the key), §3.6 step 6, §3.7, test "Stale probe" |
| 3. `validateOnly` delete could remove the marker | §3.6 Delete, test "Dry-run delete" |
| Links into a dead submount could 503 a listing | §3.3 waiting budget, which also covers entry stats and child counts |
| Reads could wait on the service mutex | §3.7 `healthMu` |
| Update could overwrite a concurrent change | §3.6 step 2 |
