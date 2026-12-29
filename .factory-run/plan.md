# Task 09: filesystem inspection and storage locations

Methods 34–38 (storage locations) and 44–47 (filesystem). Spec §7.2.2, §7.8, §7.9 (all of §7.9.1), §7.11. Task 08 is merged: settings, `Profiles` and the `Check` hook exist.

## 1. Scope

**Build:**
- `internal/fsaccess`: confined path resolution, browse, complete, validate, list roots.
- `internal/storage`: storage location CRUD, one default at a time, health monitor, `/readyz` checks.
- The nine endpoints, a rate limiter for the filesystem ones, migration `0006`, wiring in `serve`.
- Existence check for `settings.transcoding.defaultStorageLocationId` (task 08 left it for this task).
- Spec, `CLAUDE.md` and `plan.md` updates (§3.9).

**Leave to later tasks** (no tables, no stubs beyond the two hooks):
- Libraries (task 12). There is no libraries table, so the library side of the overlap checks reads an injected `LibraryDirectories` func, nil in production until task 12.
- Renditions and pending jobs (tasks 17 and 21). Counts and bytes come from an injected `Usage` func, nil in production (all zero).
- Placement (task 17), events (task 11), `/v1/health` and the image cache readiness check (task 39), web UI.
- Worker write failures marking a location `DEGRADED`.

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
- [ ] Large directories paginate; `childDirectoryCount` is `-1` past its cap; directories sort first, then case-insensitively.
- [ ] Storage CRUD supports `validateOnly`, `updateMask`, `etag`, filter, `orderBy` and paging.
- [ ] At most one location is default, enforced in the database.
- [ ] The monitor reports `state`, capacity and free space; an unmounted drive (marker gone) is `UNREACHABLE`; a hung path does not hang requests or `/readyz`.
- [ ] A storage path inside or containing a library is refused (`NESTED_UNDER_LIBRARY`, `CONTAINS_LIBRARY`), and `validate?purpose=LIBRARY` reports the reverse.
- [ ] A location that holds renditions cannot be deleted.
- [ ] `/readyz` has a `storage:{id}` entry per enabled location and discloses no path or error text.
- [ ] `make check` passes; spec, `CLAUDE.md` and `plan.md` updated.

## 3. Design

### 3.1 Confined resolution (`internal/fsaccess/resolve.go`)

This is the security core. Do not use `filepath.Clean`, `filepath.Abs` or `filepath.EvalSymlinks` on client input: lexical `..` removal is wrong after a symlink.

```go
type FS struct{ /* configured roots, hooks */ }
type Options struct {
    Roots              []string // cfg.BrowseRoots, absolute and cleaned
    LibraryDirectories func(ctx context.Context) ([]string, error)          // nil = none
    StorageLocations   func(ctx context.Context) ([]StoragePath, error)     // nil = none
}
type StoragePath struct{ ID, Path string }

type resolved struct {
    path   string      // canonical
    root   string      // real root containing it (longest match)
    info   fs.FileInfo // nil if it does not exist or cannot be statted
    denied bool        // a component inside the roots could not be searched
}
func (f *FS) resolve(p string) (resolved, error) // apierr 400, or the one 403
```

**Per request, resolve the configured roots** (trusted, unrestricted walk; a missing part stays lexical, so an unmounted root still works as a name). Collect the *real roots*, and *waypoints*: every prefix visited while resolving each root, including symlinks along the way and their targets.

**Walk the client path** component by component from `/`, keeping `cur` (already physical) and a queue of remaining components:
- `""` and `.`: skip.
- `..`: `cur = Dir(cur)`. If `cur` was missing or not a directory, the path as written does not exist.
- Otherwise `next = Join(cur, name)`. **Before touching the disk**, require that `next` is inside a real root or is a waypoint. If not, return 403 at once.
- `Lstat(next)`. For a symlink, `Readlink`, put the target's components at the front of the queue (reset `cur` to `/` if absolute), and count hops: more than 40 is `INVALID_ARGUMENT`.
- `ENOENT`/`ENOTDIR`/`EACCES`/`ENAMETOOLONG`: keep walking lexically; remember how many trailing components are missing, so `..` pops them before real resolution resumes. The allow check above still applies.

At the end, `cur` must be inside a real root (a waypoint is not enough), else the same 403.

Because nothing outside the roots and their waypoints is ever statted, the 403 cannot depend on what exists there, in message or timing. It is one constant error: `PERMISSION_DENIED`, "the path is outside the server's browse roots (--browse-roots)". Never put a path in it.

"Inside" compares path components (`filepath.Rel`), never string prefixes: `/mnt/media2` is not in `/mnt/media`.

Input that is empty (where required), relative, over 4096 bytes, holds NUL or is not UTF-8 is `INVALID_ARGUMENT`.

**After resolving, use `os.Root`** (`os.OpenRoot(resolved.root)`, then the relative path) to open and stat, so a symlink swapped in afterwards cannot escape. Open only after `Lstat` says directory, with `O_NONBLOCK`, so a FIFO cannot block.

### 3.2 Filesystem methods (`browse.go`, `complete.go`, `validate.go`, `roots.go`)

All `GET`, permission `SERVER_MANAGE`, rate limited.

**Browse** (`/v1/filesystem:browse`)
- `path` required. 403 outside; `NOT_FOUND` if missing; `INVALID_ARGUMENT` if not a directory; `FAILED_PRECONDITION` if the server cannot read it.
- `response.path` is canonical. `parentPath` is `Dir(path)` if that is inside a real root, else `""`.
- Entry `path` is `canonicalDir/name`. `includeHidden=false` drops names starting with `.`. Skip names that are not UTF-8.
- Symlink entries are resolved with `resolve`:
  - Leaving the roots: `type: OTHER`, `isSymlink`, `readable`/`writable` false, size 0, the link's own `modifyTime`, count `-1`. Report nothing about the target. Listed even with `includeFiles=false`, since its type is unknown.
  - Dangling inside a root: `type: OTHER`, `readable: false`, listed only with `includeFiles`.
  - Otherwise the target's type, access, size and time.
- `includeFiles=false` otherwise returns directories only.
- Order: directories, then everything else; within each, `(filter.Fold(name), name)`. The page cursor is that key (`api.EncodePageToken`/`DecodePageToken`, `PageSize`). `totalSize` is the number of entries after filtering.
- Read names in batches; more than 100,000 entries is `FAILED_PRECONDITION`. Stat and access-check only the entries of the returned page. Check `ctx` in loops.
- `childDirectoryCount`: for readable directories on the page, real directories plus symlinks resolving to directories inside the roots (hidden ones only with `includeHidden`). `-1` if the directory has more than 1,000 entries, is unreadable, is not a directory, or the request has already examined 20,000 child entries.
- `readable`/`writable` use `access(2)` (plus search permission for directories).

**Complete** (`/v1/filesystem:complete`)
- `prefix` required and absolute. Split after the last `/` into `dir` and `base`; `base` is only a name prefix, even when it is `.` or `..`.
- Resolve `dir` (403 outside). A missing, non-directory or unreadable `dir` gives no candidates and 200.
- Match names by case-sensitive prefix; hidden names only if `base` starts with `.`. Files and directories, in browse order.
- `limit`: 0 means 20, maximum 100, negative `INVALID_ARGUMENT`.
- Candidate `path` is the client's `dir` text plus the name, so it extends what was typed. `commonPrefix` is computed over **all** matches, not just the returned ones, cut at a rune boundary; a single directory match gets a trailing `/`; no match returns `prefix`.

**ListRoots** (`/v1/filesystem:listRoots`)
- One entry per configured root, in order, with the configured `path`; `isSymlink` and the target's type as usual. A missing root is listed with `type: OTHER`, `readable: false`.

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

Overlap (`overlap.go`): canonicalise the stored or library path (unrestricted walk), compare by components, and also compare ancestors with `os.SameFile` to catch bind mounts and case-insensitive filesystems. Run it even when the candidate does not exist yet.

Export for `storage` and task 12: `Validate(ctx, path, purpose) (*fractalv1.ValidateFilesystemPathResponse, error)`, a variant that skips one location ID, and `Canonical(path) (string, error)` (403 outside roots).

`diskusage_{linux,bsd,other}.go`: `DiskUsage(path) (total, available int64, err error)` using `Bavail` (on Linux times `Frsize`, falling back to `Bsize`), clamped to int64. `other` returns an error so the module still compiles.

### 3.3 Rate limit (`internal/api/ratelimit.go`)

A small token bucket per user ID (API keys share their user's), no new dependency:

```go
func NewRateLimiter(burst int, perSecond float64, now func() time.Time) *RateLimiter
func RateLimit(l *RateLimiter) Middleware // after Require
```

One limiter for the four filesystem routes: burst 60, 10 per second. Refused: `RESOURCE_EXHAUSTED` (429) with `Retry-After`. Denied-path requests consume tokens. Requests rejected by auth do not. `api.Options.FilesystemLimiter` (nil = default) lets tests inject a clock.

### 3.4 Schema (`internal/store/migrations/0006_storage_locations.sql`)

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

### 3.5 Storage service (`internal/storage`)

Follow `transcode.Profiles` for CRUD shape, etag (`id`, `create_time`, `revision`), `ListSchema` and errors.

```go
type Options struct {
    Settings *settings.Service
    FS       *fsaccess.FS
    Usage    func(ctx context.Context, q store.Querier) (map[string]Usage, error) // nil = none
    Log      *slog.Logger
    Now      func() time.Time
    Interval, ProbeTimeout time.Duration // 30s, 5s
    Probe    ProbeFunc                   // tests; nil = real
}
type Usage struct{ Renditions int32; UsedBytes, PendingBytes int64 }
// Create, Get, List, Update, Delete; Open(ctx), Close(); Checks(ctx) []*fractalv1.HealthCheck
// CheckDefaultLocation: a settings.Options.Check
// Paths(ctx) []fsaccess.StoragePath
```

`fsaccess` must not import `storage`; `serve` passes `Paths` in as a func (it only needs the DB, so it can be built before the service).

**Endpoints**, all `SERVER_MANAGE`:

| Method | Route | Notes |
|---|---|---|
| Create (34) | `POST /v1/storageLocations?id=` | `id` optional, else `sl_…`; `store.ValidID`; taken is `ALREADY_EXISTS` |
| Get (35) | `GET /v1/storageLocations/{storageLocation}` | `NOT_FOUND` |
| List (36) | `GET /v1/storageLocations` | filter/sort: `id`, `displayName`, `path`, `enabled`, `isDefault`, `reservedBytes`, `createTime`, `updateTime`; default `id` |
| Update (37) | `PATCH …` | `updateMask` required; stale `etag` is `ABORTED`; unchanged keeps the etag |
| Delete (38) | `DELETE …?etag=&validateOnly=` | |

Fields: blank `displayName` becomes the ID; `enabled` and `isDefault` as sent; `reservedBytes >= 0`.

**Path rules** (create, and update when the mask names `path`; `validateOnly` runs them all):

| Condition | Error |
|---|---|
| empty, relative or malformed | `INVALID_ARGUMENT` on `storageLocation.path` |
| outside browse roots | the constant 403 |
| missing or not a directory | `INVALID_ARGUMENT` on `storageLocation.path` |
| not readable or writable (create also writes and removes a temp file, except with `validateOnly`) | `FAILED_PRECONDITION` |
| nested in or containing a library | `FAILED_PRECONDITION`, violation type = the issue code |
| same directory as another location | `ALREADY_EXISTS` |
| nested in or containing another location | `FAILED_PRECONDITION`, `OVERLAPS_STORAGE_LOCATION` |

The canonical path is what is stored and returned. An update that does not name `path` never re-checks it, so an unmounted or no-longer-allowed location can still be disabled or renamed.

**Default:** setting `isDefault: true` clears the previous default in the same transaction, bumping its revision and `update_time`. Do not auto-pick a default.

**Delete**, through `settings.Update` as `Profiles.Delete` does, in one transaction: not found, etag, then `Usage` renditions > 0 is `FAILED_PRECONDITION` (`STORAGE_LOCATION_IN_USE`); if it is `transcoding.defaultStorageLocationId` then `FAILED_PRECONDITION` when the policy is `FIXED`, else clear the setting. After commit, drop its monitor state and remove its marker, best effort. Never remove anything else.

**Output:** `capacityBytes`, `availableBytes` and `state` from the monitor; `usedBytes`, `renditionCount`, `pendingBytes` from `Usage`; `effectiveAvailableBytes = available - reserved - pending` (may be negative). The etag ignores monitor values.

**Settings check:** a non-empty `defaultStorageLocationId` must exist (`INVALID_ARGUMENT` on `settings.transcoding.defaultStorageLocationId`). `serve` and the API test helper compose it with `transcode.CheckDefaultProfiles`.

### 3.6 Health monitor (`monitor.go`, `probe.go`)

**Marker.** An unmounted drive leaves an empty, writable mount point, and output would silently fill the system disk. So on create, and on an update whose mask names `path` (even with the same value: that is how an admin re-adopts a directory), write `{path}/.fractal-storage` containing the location ID, overwriting. Never write it otherwise, including on re-enable or in the monitor.

**Probe result:**
- `UNREACHABLE`: stat fails, not a directory, marker missing or wrong, statfs fails, or timeout.
- `DEGRADED`: reachable, but creating, writing and removing a temp file (`.fractal-probe-*`) fails, except `ENOSPC`/`EDQUOT` (a full disk is capacity, not health: it stays `OK`).
- `OK` otherwise.

Each probe runs in its own goroutine with a timeout; while one is still stuck, start no other for that location and report `UNREACHABLE`. Probe locations in parallel. Disabled ones are probed too. Log state changes with the cause.

`Open` probes everything once, then starts the ticker. `Close` stops it, without waiting for stuck probes. Reads use cached state only.

**Concurrency:** a service mutex covers create, update and delete through the marker write and first probe (both with timeouts). The monitor takes it only to snapshot the list, and discards a result if that location's revision changed meanwhile. Do no filesystem I/O inside a DB write transaction; inside it, repeat the lexical overlap check against current rows to close races.

### 3.7 Readiness

`rd.Register(storageSvc.Checks)`: one `storage:{id}` per **enabled** location. `OK` to `OK`, `DEGRADED` to `DEGRADED` (still ready), `UNREACHABLE` to `FAILED` (503), not yet probed to `RUNNING`. Set `availableBytes` when reachable; never `detail`. No disk I/O in the request.

### 3.8 Wiring

- `api.Options`: `Filesystem *fsaccess.FS`, `Storage *storage.Service`, `FilesystemLimiter`. Add `registerFilesystem` and `registerStorageLocations` (nil means no routes), in `handler.go` and in `newAuthEnv`.
- `serve.go`: build `FS` and the storage service; after `cfgSvc.Open` call `storageSvc.Open` and only then `settingsStarted`, so `/v1` waits for the first probe without a new check name; `Close` on shutdown. A comment there names the nil `LibraryDirectories` and `Usage` hooks and their tasks.

### 3.9 Documents

- Spec: §1.3 (`sl_`, optional `?id=`); §7.1 validation (default location must exist; deletion clears it); §7.8 (path rules, canonical path, browse-root requirement, overlap refusal, marker, state rules, one default, delete refusal, `used_bytes` = rendition bytes, list fields); §7.9 (resolution rule including refusal of aliases outside the roots, browse and complete details and caps, issue code table, rate limit); §7.11 (storage status mapping). Add no JSON or `filter=` examples, or update `contract_test.go` and `filtertest`.
- `CLAUDE.md` layout: `fsaccess`, `storage`.
- `plan.md`: section E lists both packages; task 12 gains "wire `LibraryDirectories` and apply `fsaccess` validation with purpose `LIBRARY` to library directories"; tasks 17 and 21 gain "wire `storage.Options.Usage` (pending bytes; renditions)".

## 4. Steps

1. `fsaccess` resolver with its tests (write the adversarial table first).
2. Browse, complete, list roots; disk usage; overlap and validate.
3. Migration, `store` prefix, `storage` CRUD, settings check.
4. Probe, marker, monitor, readiness checks.
5. Rate limiter, API handlers, wiring, API and serve tests.
6. Documents; `go mod tidy` if imports changed; `make check`.

## 5. Tests

Use `t.TempDir()`, resolved with `EvalSymlinks`, holding a root and an `outside` sibling. Skip permission-bit tests when `os.Geteuid() == 0`, and use the injected probe for failures.

| Criterion | Test |
|---|---|
| `..` | `fsaccess` table: `root/../outside`, `root/a/../../x`, `root/link/..`, `root/missing/..`, `root/../root/a` (allowed), sibling `root2`; same through all three methods |
| Escaping symlink | listed as `OTHER`/unreadable; browse, complete, validate through it 403; identical for existing and dangling targets; relative, absolute and chained links; loop is 400 |
| Symlinked root | configured as a link (including a two-hop link): configured and real paths work, `parentPath` empty, `listRoots` shows the link; missing root |
| Same 403 | API test comparing status and body for existing, missing, unreadable and `outside/x/../../root` variants |
| Rate limit | API test with a fake clock: burst, 429 with `Retry-After`, refill, separate users, `/v1/settings` unaffected |
| Permissions, planes | table over all nine routes |
| No contents, listing | sentinel file content never appears; ordering, hidden, `includeFiles`, paging, child count caps, non-directory, FIFO |
| Validate | each issue code, with fake library and storage funcs |
| CRUD | success, not found, invalid input, duplicate ID and path, mask, etag, `validateOnly` writes no row and no marker, filter and order, one default (including concurrent creates) |
| Libraries | create and update refused with a fake `LibraryDirectories`, both directions |
| Delete | fake `Usage` refuses; FIXED default refuses; other default is cleared; marker removed |
| Monitor | marker removed or directory gone → `UNREACHABLE`; re-adopt via mask `path`; injected failure → `DEGRADED`; hung probe times out and does not stack; `-race` |
| Readiness | statuses and 503; disabled omitted; no path in body |
| Wiring | `cmd/fractal` serve test: create a location under `--browse-roots`, restart, `/readyz` lists it |

## 6. Decisions and assumptions

The issue says "use your recommendations", so these were decided without asking.

1. **Storage paths must be inside the browse roots.** The server writes and later deletes there, `:validate` (the pre-flight) can only answer inside roots, and the roots are the operator's boundary. Consequence: with `--browse-roots` unset (the default) no location can be created.
2. **Aliases outside the roots are refused**, even if they point into one. Resolving them would mean touching outside paths and revealing what exists. Paths are still canonicalised before the final containment check.
3. **Marker file** to detect unmounted drives (§3.6).
4. **Overlapping storage locations are refused**: they would share item directories and count space twice.
5. **Unreachable enabled location makes `/readyz` 503**, as §7.11 asks for locations "mounted and writable". `/v1` keeps working.
6. `usedBytes` is the bytes of renditions stored there; disk usage is already `capacity - available`.
7. `?id=` is optional for locations (`sl_` when omitted).
8. Hooks, not placeholder tables, for libraries and renditions.

## 7. Risks

- **Resolver mistakes** are security bugs. Keep one code path for all methods; do not add shortcuts with `EvalSymlinks` or `Clean` on client input.
- **`os.Root` and search-only directories:** it may need read permission on intermediate directories. Report that as unreadable; do not fall back to plain `os.Open`.
- **Hung network mounts** can block filesystem requests, which leave a stuck goroutine each. The rate limit bounds it; only the monitor and marker writes need timeouts.
- **One unplugged drive takes `/readyz` to 503**, so a load balancer may stop routing. This follows the spec and is worth mentioning in the report.
- **Tests as root** ignore permission bits; CI does not run as root, so check both behave.
