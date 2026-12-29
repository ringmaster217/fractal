# Task 08 plan: Settings and transcode profiles

GitHub issue #4. Phase 2, task 08 of `plan.md`. "Spec" = `docs/media-server-api-design.md`.

The prerequisite, task 06 (#2), is merged. So are tasks 07 and 10. In particular these exist and are reused: `auth.Service` with `Options.Settings` (a `func(ctx) (*AuthSettings, error)` that is never wired yet, so `serve` runs on `auth.DefaultSettings()`), `api.Require`, `Unary`, `CheckETag`/`NewETag`, `codec.ApplyUpdate` (nested masks, IMMUTABLE check, OUTPUT_ONLY ignored), `codec.Marshal` (strips INPUT_ONLY at any depth), `pageRequest`/`nextPageToken`, `store.Page`/`store.Count`, `store.ValidID`, `store.GetMeta`/`SetMeta`, `Readiness.Starting`, and the generated `Settings`, `TranscodeProfile` and request messages.

The owner's instruction on the issue is "accept all recommendations". There are therefore no open questions. Every choice the spec leaves open is decided below (section 6) and written into the spec in the same change, as `CLAUDE.md` requires.

**Revision 2** addresses the plan review:
1. §13's "turn on the GPU" request replaced a whole sub-message and so switched hardware decode and encode off. The §13 line now masks leaf paths (step 7). A new rule says hardware mode ≠ `DISABLED` needs decode or encode on (6.3), and it is tested.
2. Profile IDs are now unique regardless of case. The `-a<digits>` reservation also ignores case (3.1, 6.5, §1.3/§7.8).
3. The profile etag now includes `create_time`, so a deleted and recreated profile cannot reuse an old etag (3.3).
4. The TMDB log-capture test now captures at Debug level, and `envOptions` gains a `log` field (step 5, section 5).
5. Minor: the cached snapshot no longer holds `server_name`, `etag` or `update_time` after an update (3.2.4 step 7).

## 1. Scope

**Build**

| # | Method | HTTP | Permission (§2.4) |
|---|---|---|---|
| 22 | `GetSettings` | `GET /v1/settings` | `SERVER_MANAGE` |
| 23 | `UpdateSettings` | `PATCH /v1/settings?updateMask=…` | `SERVER_MANAGE` |
| 39 | `CreateTranscodeProfile` | `POST /v1/transcodeProfiles?id=` | `SERVER_MANAGE` |
| 40 | `GetTranscodeProfile` | `GET /v1/transcodeProfiles/{transcodeProfile}` | `TRANSCODE_MANAGE` |
| 41 | `ListTranscodeProfiles` | `GET /v1/transcodeProfiles` | `TRANSCODE_MANAGE` |
| 42 | `UpdateTranscodeProfile` | `PATCH /v1/transcodeProfiles/{transcodeProfile}?updateMask=…` | `SERVER_MANAGE` |
| 43 | `DeleteTranscodeProfile` | `DELETE /v1/transcodeProfiles/{transcodeProfile}` | `SERVER_MANAGE` |

Plus:
- A new package `internal/settings`: the singleton row, every default, normalisation, validation, the write-only TMDB key, an in-memory snapshot (`Current`) and change notification (`OnChange`) for other packages.
- Transcode profiles in `internal/transcode` (profile storage, validation, the four seeded profiles, the list schema).
- Migration `0005_settings_and_profiles.sql`.
- Wiring in `cmd/fractal/serve.go`: settings are opened (and seeded on first start) after migration, as a `Readiness.Starting("settings")` step; `auth.Options.Settings` reads the live `AuthSettings`.
- Spec edits in §7.1–§7.8 recording the defaults and rules decided here; the same default comments in `proto/fractal/v1/settings.proto` and `encoding.proto`, then `make gen`.
- `CLAUDE.md` layout line for `internal/settings`; `plan.md` section E line; the `store.MetaServerName` comment updated (it currently tells this task what to do).

**Left to later tasks (do not build)**
- Events. Task 11 publishes the `settings` topic; it will subscribe with `settings.Service.OnChange`. §11.4 has no profile topic.
- Checking that `default_storage_location_id` names an existing location: storage locations are task 09. This task checks only the ID's form, and that it is set when the policy is `FIXED`.
- `TranscodeProfile.rendition_count`: always 0 until renditions exist (task 21 fills it). Refusing to delete a profile that still has renditions, and flipping titles to `STALE` on a profile edit, are tasks 16/21.
- Any consumer of the settings (scanner, TMDB client, scheduler, worker, playback, trickplay, search). They read `Current()` and subscribe in their own tasks.
- Web UI (tasks 44 and 47).

## 2. Acceptance criteria

- [ ] **Done when (a):** on a new database, after setup, `GET /v1/settings` returns every default in the spec, the defaults decided in section 6 for fields the spec leaves open, `transcoding.defaultProfileIds = ["1080p-h264","720p-h264","480p-h264"]`, `transcoding.defaultAudioProfileIds = ["aac-stereo"]`, `tmdbApiKeySet: false`, `tmdbApiKeyHint: ""`, the server name given at setup, a non-empty `etag` and an `updateTime`. Every sub-message is present.
- [ ] **Done when (b):** `PATCH /v1/settings?updateMask=transcoding.hardwareAcceleration.mode` with a body that also sets other fields (`serverName`, `transcoding.maxConcurrentJobs`, `transcoding.hardwareAcceleration.device`) changes `transcoding.hardwareAcceleration.mode` and nothing else: the stored settings before and after differ in that field only (plus `etag`, `updateTime`).
- [ ] **Done when (c):** the TMDB key is accepted through `updateMask=tmdbApiKey`, after which responses show `tmdbApiKeySet: true` and `tmdbApiKeyHint: "…"` plus its last 4 characters. The key itself appears in no response body (GET, PATCH, `validateOnly` PATCH, a rejected PATCH, the seeded-profile list) and in no log line written while serving those requests, nor in the `settings.value` column. Masking `tmdbApiKey` with an empty value clears it.
- [ ] `ServerInfo.serverName` and `Settings.serverName` are the same stored value: changing one through `UpdateSettings` shows in `GET /v1/serverInfo`.
- [ ] A change to `auth.*` takes effect on the next request: setting `auth.allowApiKeys` to false removes `API_KEY` from `ServerInfo.supportedAuthMethods` and refuses API keys.
- [ ] Out-of-range or malformed values are `INVALID_ARGUMENT` naming the field (`settings.transcoding.segmentDuration`), and nothing is written. A stale etag is `ABORTED`. A missing `updateMask` is `INVALID_ARGUMENT`. `validateOnly` validates fully and writes nothing.
- [ ] A field in a replaced sub-message that is left unset gets its default (section 6.2), not proto zero, so `updateMask=playback` with only `maxConcurrentStreamsTotal` keeps sane timeouts.
- [ ] `transcoding.defaultProfileIds` must name existing `VIDEO` profiles and `defaultAudioProfileIds` existing `AUDIO` profiles, without duplicates; otherwise `INVALID_ARGUMENT`.
- [ ] Another package can call `settings.Service.OnChange` and is told, after commit, of each change with the old and new settings and the changed field paths. A no-op update notifies nobody and does not change the etag.
- [ ] Profiles: create with a client-assigned `?id=`; missing, malformed or reserved IDs (`trickplay`, `transcript`, `subtitles`, any case, and any ID ending `-a<digits>` in any case, such as `foo-A1`) are `INVALID_ARGUMENT`; an ID equal to an existing one regardless of case (`HD` when `hd` exists) is `ALREADY_EXISTS`. Get, update and delete look IDs up exactly.
- [ ] A profile's etag changes when it is deleted and recreated under the same ID: the old etag on the new profile is `ABORTED`.
- [ ] Hardware acceleration with `mode` other than `DISABLED` and both `hardwareDecode` and `hardwareEncode` false is `INVALID_ARGUMENT`, in settings and in a profile's `hardwareAccelerationOverride`. §13's walkthrough request, with its leaf-path mask, succeeds against the defaults and leaves decode and encode on.
- [ ] A profile carries exactly one of `video` and `audio`, matching `kind`; both, neither, or the wrong one is `INVALID_ARGUMENT`. `audioTracks` is AUDIO-only and `dynamicRangeHandling` VIDEO-only. `kind` is required, and changing it in an update is `INVALID_ARGUMENT`.
- [ ] On first start the four seeded profiles exist with the parameters in section 6.4 and are the defaults. Deleting one removes it from the default lists, and it is not recreated by a restart.
- [ ] `ListTranscodeProfiles` pages, filters (`kind`, `enabled`, `displayName`, `createTime`, `updateTime`), orders (default `id`) and reports `totalSize`.
- [ ] Every endpoint has tests for success, missing permission, not found (profiles; settings is a singleton) and invalid input (plan.md rule 4).
- [ ] Spec §7.1–§7.8 and the `.proto` comments state the decisions in section 6; the generated code is regenerated and committed.
- [ ] `make check` passes.

## 3. Design

### 3.1 Schema: `internal/store/migrations/0005_settings_and_profiles.sql`

```sql
-- +goose Up
-- The Settings singleton (spec 7.1). value is protojson of Settings without
-- server_name (kept in server_meta), the TMDB key, etag and update_time.
-- The TMDB key is a secret and is kept apart, so that the JSON can be logged,
-- diffed or exported without it.
CREATE TABLE settings (
    id           INTEGER PRIMARY KEY CHECK (id = 1),
    value        TEXT NOT NULL CHECK (json_valid(value)),
    tmdb_api_key TEXT NOT NULL DEFAULT '',
    revision     INTEGER NOT NULL,
    update_time  INTEGER NOT NULL
) STRICT;

-- A transcode profile (spec 7.8). spec is protojson of the TranscodeProfile
-- holding only its encoding fields: video, audio, audio_tracks, packaging,
-- skip_if_source_smaller, dynamic_range_handling,
-- hardware_acceleration_override and worker_selector.
CREATE TABLE transcode_profiles (
    id           TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    description  TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    kind         INTEGER NOT NULL CHECK (kind IN (1, 2)),
    spec         TEXT NOT NULL CHECK (json_valid(spec)),
    revision     INTEGER NOT NULL DEFAULT 1,
    create_time  INTEGER NOT NULL,
    update_time  INTEGER NOT NULL
) STRICT;

-- Profile IDs name directories (spec B5), which collide on a case-insensitive
-- filesystem, so no two may differ only in case. IDs are ASCII
-- (store.ValidID), which NOCASE folds fully. Lookups by id stay exact.
CREATE UNIQUE INDEX transcode_profiles_id_nocase ON transcode_profiles (id COLLATE NOCASE);
```

No row is inserted by the migration: the defaults live in Go (`settings.Defaults`), and seeding happens in `settings.Service.Open` (3.2), so there is one source of truth for them. No sort indexes: the profile table holds a handful of rows.

### 3.2 Package `internal/settings`

Files: `doc.go`, `settings.go` (Service, Open, Get, Update, Current, OnChange), `defaults.go` (Defaults, normalise), `validate.go`, `diff.go` (changed paths), tests.

```go
// Options configures a Service.
type Options struct {
    Log *slog.Logger     // nil discards
    Now func() time.Time // nil = time.Now
    // Seed runs once, in the transaction that creates the settings row on a
    // new database. It may write other tables and change s (the seeded
    // transcode profiles set the default profile lists).
    Seed func(ctx context.Context, tx *sql.Tx, s *fractalv1.Settings) error
    // Check validates what the settings refer to in other tables, inside the
    // writing transaction, after the settings' own validation.
    Check func(ctx context.Context, q store.Querier, s *fractalv1.Settings) error
}

func New(db *store.DB, opts Options) *Service
func Defaults() *fractalv1.Settings          // every sub-message set; no server name, no profile IDs
func (s *Service) Open(ctx context.Context) error
func (s *Service) Current() *fractalv1.Settings
func (s *Service) AuthSettings(ctx context.Context) (*fractalv1.AuthSettings, error)
func (s *Service) TMDBAPIKey() string
func (s *Service) Get(ctx context.Context) (*fractalv1.Settings, error)
func (s *Service) Update(ctx context.Context, o UpdateOptions,
    fn func(tx *sql.Tx, cur *fractalv1.Settings) error) (*fractalv1.Settings, error)
func (s *Service) OnChange(fn func(Change)) (remove func())

type UpdateOptions struct{ ValidateOnly bool }

// Change is one committed update. Old and New are internal views (3.2.2) and
// hold the TMDB key: never log them or send them to a client.
type Change struct {
    Old, New *fractalv1.Settings
    Paths    []string // proto-name paths that differ, e.g. "transcoding.hardware_acceleration.mode"
}
func (c Change) Touches(prefix string) bool // a path equals prefix or is under it
```

#### 3.2.1 Open

Runs after migration. In one `db.Write`: if there is no `settings` row, `s := Defaults()`, call `opts.Seed(ctx, tx, s)` if set, then insert `value = protojson(s without the excluded fields)`, revision 1, `update_time = now`. Then load the row (3.2.3) into the cached snapshot. Because seeding is tied to the creation of the settings row, a seeded profile that was deleted is never recreated. Before `Open`, `Current()` returns `Defaults()`; the `/v1` gate keeps requests out until then.

#### 3.2.2 Three views of the same settings

| View | Who | `server_name` | TMDB key | `tmdb_api_key_set` / `_hint` | `etag` / `update_time` |
|---|---|---|---|---|---|
| Stored (`settings.value`) | the table | absent (in `server_meta`) | absent (own column) | absent | own columns |
| Internal (`Current()`, `Change`, `Update`'s `cur`) | other packages | `cur` and `Change.Old`/`New`: read from `server_meta` in the transaction, so a rename shows as the path `server_name`. `Current()` always leaves it empty, before and after any update: setup writes it without this service, so a cache would go stale; read `ServerInfo` or `Get` | **present** | absent | `cur` only |
| Resource (`Get`, `Update` result) | API clients | from `server_meta` | **cleared** | filled | filled |

`Current()` returns a `proto.Clone` of the snapshot, so callers may modify it. `AuthSettings` returns `Current().Auth`. `TMDBAPIKey()` is for the TMDB client of task 14.

The resource view clears `tmdb_api_key` explicitly even though `codec.Marshal` also strips INPUT_ONLY fields: two independent guards. `tmdb_api_key_hint` is `"…"` plus the key's last 4 characters when the key has at least 12 characters, otherwise `""`; `tmdb_api_key_set` is `key != ""`. `etag` is built from `("settings", revision)`.

`settings` and `transcode` build etags but must not import `api` (which imports them). So `NewETag`'s body moves into the leaf package `internal/api/codec` as `codec.ETag(parts ...string) string`, and `api.NewETag` becomes a one-line wrapper. Both packages then build etags the same way as the rest of the API.

#### 3.2.3 Load

`SELECT value, tmdb_api_key, revision, update_time`. Unmarshal with `protojson.UnmarshalOptions{DiscardUnknown: true}` (a field removed later must not break start-up), then `normalise` (6.2), so a field added by a later version reads as its default rather than zero.

#### 3.2.4 Update

Serialised by a `sync.Mutex` held across the transaction and the notification, so the snapshot and `OnChange` see changes in commit order. Steps, all in one `db.Write`:

1. Read the row and `server_meta.server_name` into `cur` (internal view, with `Etag` and `UpdateTime` filled so the handler can check the etag).
2. Call `fn(tx, cur)`. The handler checks the etag and applies the mask here; `transcode` deletes a profile and strips its ID here.
3. Clear `etag`, `update_time`, `tmdb_api_key_set`, `tmdb_api_key_hint` on `cur`. `normalise(cur)`, then `validate(cur, old)` (6.3), then `opts.Check(ctx, tx, cur)`.
4. `paths := diff(old, cur)`. If `ValidateOnly`, return the resource view of `cur` and roll back (return a private sentinel error from the write function and swallow it), so anything `fn` wrote is undone too.
5. If `paths` is empty, commit what `fn` wrote (a profile delete that touched no defaults still commits) without touching the row, and return the current resource.
6. Otherwise write `value`, `tmdb_api_key`, `revision + 1`, `update_time = now`, and `SetMeta(server_name)` if it changed. Commit.
7. After commit: replace the snapshot with a clone of `cur` with `server_name`, `etag` and `update_time` cleared (the same shape as after `Open`), log `"settings updated"` with `paths` only (never values), and call each `OnChange` function in registration order with clones. A panicking function is recovered and logged. Functions must return quickly and must not call `Update` (it would deadlock); the package doc says so.

`diff` walks both messages with `protoreflect`: it enters singular sub-messages of our own package and compares lists, maps, well-known types and scalars whole, so its paths have the same shape as an update mask. `tmdb_api_key` appears as a path (the name, never the value) when the key changes.

### 3.3 Profiles in `internal/transcode`

Files: `profile.go` (store and service), `profile_validate.go`, `profile_seed.go`, tests. `transcode` imports `settings`; `settings` never imports `transcode` (the `Seed` and `Check` hooks break the cycle).

```go
type ProfileOptions struct {
    Settings *settings.Service // required: Delete strips default IDs through it
    Now      func() time.Time
}
func NewProfiles(db *store.DB, opts ProfileOptions) *Profiles

func (p *Profiles) Create(ctx context.Context, id string, in *fractalv1.TranscodeProfile, validateOnly bool) (*fractalv1.TranscodeProfile, error)
func (p *Profiles) Get(ctx context.Context, id string) (*fractalv1.TranscodeProfile, error)        // NOT_FOUND
func (p *Profiles) List(ctx context.Context, cond filter.SQL, order filter.Order, after filter.Cursor, size int) ([]*fractalv1.TranscodeProfile, *filter.Cursor, int, error)
func (p *Profiles) Update(ctx context.Context, id string, fn func(cur *fractalv1.TranscodeProfile) error, validateOnly bool) (*fractalv1.TranscodeProfile, error)
func (p *Profiles) Delete(ctx context.Context, id, etag string, validateOnly bool) error

var ProfileListSchema = &filter.Schema{
    Fields: map[string]filter.Field{
        "id":          {Column: "p.id", Type: filter.String, Sortable: true, NotNull: true},
        "displayName": {Column: "p.display_name", Type: filter.String, Sortable: true, NotNull: true},
        "kind":        {Column: "p.kind", Type: filter.Enum, Enum: fractalv1.TranscodeProfile_Kind(0).Descriptor(), Sortable: true, NotNull: true},
        "enabled":     {Column: "p.enabled", Type: filter.Bool},
        "createTime":  {Column: "p.create_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
        "updateTime":  {Column: "p.update_time", Type: filter.Timestamp, Sortable: true, NotNull: true},
    },
    Key: []string{"p.id"}, DefaultOrder: "id",
}

// SeedProfiles is settings.Options.Seed: it inserts the four profiles of
// section 6.4 and sets the default profile lists.
func SeedProfiles(ctx context.Context, tx *sql.Tx, s *fractalv1.Settings) error
// CheckDefaultProfiles is settings.Options.Check (6.3, default lists).
func CheckDefaultProfiles(ctx context.Context, q store.Querier, s *fractalv1.Settings) error
```

- **Create:** validate the ID (6.5), `normalise` and `validateProfile` (6.5) the body under the field prefix `transcodeProfile.`, then in `db.Write`: `SELECT id FROM transcode_profiles WHERE id = ? COLLATE NOCASE`; if a row is found, `ALREADY_EXISTS` naming the existing ID (for example "transcode profile \"hd\" already exists"). Then insert with revision 1. If the insert still fails on the unique index, that error is also mapped to `ALREADY_EXISTS`, as a backstop. With `validateOnly`, return the would-be resource (times = now) without writing.
- **Update:** in `db.Write`, load, call `fn(cur)` (the handler checks the etag and runs `codec.ApplyUpdate`, which refuses a new `kind`), re-normalise and re-validate, write with `revision + 1` unless `validateOnly`.
- **Delete:** runs inside `Settings.Update(ctx, {ValidateOnly}, fn)`: `fn` loads the profile (`NOT_FOUND`), checks the etag (`ABORTED`), deletes the row, and removes the ID from `default_profile_ids` and `default_audio_profile_ids`. Settings then validate, write and notify only if a list changed; with `validateOnly` everything rolls back.
- **Resource:** `id`, columns, the `spec` JSON merged in, `rendition_count = 0`, `etag = codec.ETag(id, strconv.FormatInt(createMicros, 10), strconv.FormatInt(revision, 10))`, times. `create_time` is in the etag because revision restarts at 1 when a profile is recreated: without it, a client holding the etag of a deleted `720p-h264` could change a new `720p-h264` without getting `ABORTED`. (A recreation in the same microsecond would repeat the etag; that cannot happen in practice and is accepted.)

`settings.ValidateHardwareAcceleration(field string, hw *fractalv1.HardwareAccelerationSettings, override bool) error` is exported for the profile's `hardware_acceleration_override`.

### 3.4 API handlers

`internal/api/settings.go`, `registerSettings(rt, opts)`:

```go
manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)
rt.Handle("GET", "/v1/settings", manage(Unary(NoBody,
    func(r *http.Request, _ *emptypb.Empty) (*fractalv1.Settings, error) { return opts.Settings.Get(r.Context()) })))
rt.Handle("PATCH", "/v1/settings", manage(Unary("settings",
    func(r *http.Request, req *fractalv1.UpdateSettingsRequest) (*fractalv1.Settings, error) {
        return opts.Settings.Update(r.Context(), settings.UpdateOptions{ValidateOnly: req.ValidateOnly},
            func(_ *sql.Tx, cur *fractalv1.Settings) error {
                if err := CheckETag(cur.Etag, req.GetSettings().GetEtag()); err != nil {
                    return err
                }
                _, err := codec.ApplyUpdate(cur, req.GetSettings() /* nil-safe: use &Settings{} */, req.UpdateMask)
                return err
            })
    })))
```

`internal/api/transcode_profiles.go`, `registerTranscodeProfiles(rt, opts)`: reads wrapped in `Require(TRANSCODE_MANAGE)`, writes in `Require(SERVER_MANAGE)`. Path value `{transcodeProfile}` overwrites `req.Id` / `req.TranscodeProfile.Id`. List follows `ListUsers` (`pageRequest`, `ProfileListSchema.Filter/Order`, `TotalSize`, `nextPageToken`). Update's `fn` does `CheckETag` then `codec.ApplyUpdate`. Delete returns `emptypb.Empty`.

`api.Options` gains `Settings *settings.Service` and `Profiles *transcode.Profiles`; `NewHandler` registers each when set (and `Auth` is set).

### 3.5 Wiring (`cmd/fractal/serve.go`)

```go
cfgSvc := settings.New(db, settings.Options{Log: log, Seed: transcode.SeedProfiles, Check: transcode.CheckDefaultProfiles})
profiles := transcode.NewProfiles(db, transcode.ProfileOptions{Settings: cfgSvc})
settingsStarted := rd.Starting("settings")
authSvc := auth.New(db, auth.Options{Log: log, Settings: cfgSvc.AuthSettings})
// after db.Migrate, before ops.Open:
err := cfgSvc.Open(ctx); settingsStarted(err); if err != nil && ctx.Err() == nil { migrateErr = fmt.Errorf("opening settings: %w", err); cancel(); return }
```

### 3.6 `auth` refactor

Extract the body of `auth.(*Service).settings` that replaces non-positive values into an exported `auth.FillSettings(in *fractalv1.AuthSettings) *fractalv1.AuthSettings` (nil in, defaults out; input not modified). `settings.normalise` uses it for `auth`, and `settings.Defaults().Auth = auth.DefaultSettings()`, so the auth defaults stay in one place. Behaviour of `auth` is unchanged; `TestSettingsFill` keeps passing.

## 4. Steps

1. `codec.ETag` (move from `api.NewETag`, keep the wrapper); `auth.FillSettings` refactor.
2. Migration `0005_settings_and_profiles.sql`.
3. `internal/settings`: `Defaults`, `normalise`, `validate`, `ValidateHardwareAcceleration`, `diff`, `Service` (Open, load, Get, Update, Current, AuthSettings, TMDBAPIKey, OnChange), package doc (views, secrecy rule, OnChange contract). Unit tests.
4. `internal/transcode`: profile validation, storage, `SeedProfiles`, `CheckDefaultProfiles`, `ProfileListSchema`, `Profiles`. Update `doc.go` to mention profiles. Unit tests.
5. `internal/api/settings.go`, `internal/api/transcode_profiles.go`, `api.Options` fields, `NewHandler` registration. Extend `newAuthEnv` (`internal/api/auth_test.go`) to build and `Open` a `settings.Service` and `transcode.Profiles` and register both route sets; `envOptions.settings`, when set, still overrides what `auth` sees, so existing tests are unchanged. Add `envOptions.log *slog.Logger`: when set, it is passed to `auth.New`, `settings.New` and `Options.Log` (so `Root`'s request logging uses it); when nil, nothing changes. API tests.
6. `serve.go` wiring; extend `TestServe` (after setup: `GET /v1/settings` is 200 and lists the seeded defaults) and add a restart test (delete `480p-h264`, restart, it stays deleted and is absent from `defaultProfileIds`).
7. Spec: §7.1 new paragraphs "Defaults", "Unset means default", "Validation", "The TMDB key", "Server name"; default comments in §7.2–§7.6 proto blocks for every field in 6.1 the spec leaves open; §7.8 profile rules (6.5), the seeded-profile table (6.4) and delete behaviour; §1.3 add the `-a<digits>` reservation (any case) beside the reserved profile IDs, and state that profile IDs are unique regardless of case. §7.1 "Validation" includes the hardware-acceleration decode/encode rule. **§13 "Bring up capacity":** change the request line to `PATCH /v1/settings?updateMask=transcoding.hardwareAcceleration.mode,transcoding.hardwareAcceleration.allowedBackends,transcoding.hardwareAcceleration.hardwareCodecs,transcoding.hardwareAcceleration.allowSoftwareFallback` (wrapped across lines as the block allows), so it no longer resets `hardwareDecode`/`hardwareEncode` to false. The JSON body there is unchanged. Same comments in `proto/fractal/v1/settings.proto` / `encoding.proto`; `make gen`; commit generated output. No JSON example is added or changed, so `contract_test.go` needs no table change.
8. `CLAUDE.md` layout (`internal/settings` bullet; mention profiles under `internal/transcode`), `plan.md` section E, `store.MetaServerName` comment.
9. `make check`.

## 5. Tests

| Criterion | Test |
|---|---|
| (a) defaults | `settings.TestDefaultsMatchSpec`: a table of every default the spec states (§7.2–§7.6), checked field by field against `Defaults()`, so `Defaults()` is not compared with itself. `settings.TestDefaultsDecided`: the same for section 6.1's chosen values. `settings.TestDefaultsComplete`: every message field of `Defaults()` (recursively) is set. `api.TestGetSettingsDefaults`: new DB, setup, GET; decode and compare with `Defaults()` + seeded IDs + server name, `tmdbApiKeySet` false, etag non-empty. |
| (b) nested mask | `api.TestUpdateSettingsNestedMask`: load stored settings (`Current()` + server name) before; PATCH as in criterion (b); load after; `proto.Equal(before with mode=PREFERRED, after)`. Also checks the response, and that `OnChange` got exactly `["transcoding.hardware_acceleration.mode"]`. |
| (c) TMDB key | `api.TestTMDBKeyNeverShown`: the env logs, through `envOptions.log`, to a `bytes.Buffer` with `slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})`, so Debug records (request logging and others) are captured too. It is passed to `Root`, `settings.New` and `auth.New`. The test first asserts that the buffer is non-empty after a request, so it cannot pass with logging disconnected. Set key `tmdb-SECRET-0123456789abcdef`; then GET, a `validateOnly` PATCH including the key, a rejected PATCH (key + `transcoding.segmentDuration: "0.1s"`), list profiles. Assert no body and not the log buffer contains the key or `SECRET`; `tmdbApiKeySet` true; hint `…cdef`; `SELECT value FROM settings` lacks it; `TMDBAPIKey()` returns it. Clear with `updateMask=tmdbApiKey` and empty body: set false, hint "". `settings.TestKeyHint` table: "", 11 chars → "", 12 chars → last 4. |
| server name | `api.TestUpdateSettingsServerName`: PATCH `serverName` → `GET /v1/serverInfo` shows it; blank or 101 characters → 400. |
| auth settings live | `api.TestUpdateSettingsAuth`: PATCH `auth.allowApiKeys=false` → `supportedAuthMethods` = `[PASSWORD]`, an existing API key gets 401/403 as today's `allowApiKeys` test expects. |
| validation, etag, mask, validateOnly | `settings.TestValidate` table: one bad value per rule in 6.3 → error naming the field. `api.TestUpdateSettingsErrors`: no mask 400, unknown mask path 400, bad value 400 and unchanged etag, stale etag 409 `ABORTED`, `validateOnly` returns the merged result and GET is unchanged. Permission: member 403, no token 401. |
| unset means default | `settings.TestNormaliseFillsDefaults`: a `Settings` with every sub-message empty, normalised, equals `Defaults()` except the meaningful-zero fields and booleans listed in 6.2 (listed explicitly in the test). `api.TestUpdateSettingsReplacesMessage`: `updateMask=playback` with only `maxConcurrentStreamsTotal: 3` → timeouts are the defaults. |
| default profile lists | `transcode.TestCheckDefaultProfiles` (unknown, wrong kind, duplicate) and `api.TestUpdateSettingsDefaultProfiles` (400 for `aac-stereo` in `defaultProfileIds`). |
| OnChange | `settings.TestOnChange`: two subscribers called in order with clones and paths; a no-op update calls neither and keeps the etag/revision; `remove` unsubscribes; a panicking subscriber is logged and the next still runs. `settings.TestValidateOnlyRollsBack`: `fn` inserts a row in another table; with `ValidateOnly` it is gone. |
| load normalises | `settings.TestLoadFillsMissing`: overwrite `value` with `{}`, `Open`, `Current()` has the defaults. `settings.TestOpenSeedsOnce`: `Seed` called on the first `Open` only. |
| profile IDs | `api.TestCreateTranscodeProfile`: success (201/200 per `Unary`; body echoes, etag set); member 403; missing id, `bad id!`, `trickplay`, `Subtitles`, `foo-a1`, `foo-A1` → 400; taken → 409 `ALREADY_EXISTS`; create `HD` then `hd` → 409, and `GET /v1/transcodeProfiles/hd` stays 404 (exact lookup); `1080P-H264` against the seeded `1080p-h264` → 409; `validateOnly` → not stored. `transcode.TestValidateProfileID` table covers the same ID rules. |
| recreated etag | `api.TestTranscodeProfileEtagAfterRecreate`: GET `720p-h264` (etag E1), delete, recreate with the same body (advancing the test clock), then PATCH with E1 → 409 `ABORTED` and DELETE `?etag=E1` → 409. |
| hw decode/encode rule | `settings.TestValidate` rows: mode `PREFERRED`/`REQUIRED` with decode and encode both false → error naming `settings.transcoding.hardwareAcceleration.hardwareEncode`; `DISABLED` with both false → ok. `transcode.TestValidateProfile` row for the same on `hardwareAccelerationOverride`. `api.TestUpdateSettingsHardwareWalkthrough`: send §13's request (leaf mask, same body) → 200, mode `PREFERRED`, decode and encode still true; the same body with `updateMask=transcoding.hardwareAcceleration` → 400. |
| exactly one / kind | `transcode.TestValidateProfile` table (both, neither, video on AUDIO, audioTracks on VIDEO, dynamicRangeHandling on AUDIO, kind unspecified, each numeric bound, encoder `-vf`, worker selector limits). `api.TestUpdateTranscodeProfile`: nested `video.bitrateBps` change; `kind` change → 400; `updateMask=audio` on a VIDEO profile → 400; stale etag 409; 404; member 403; `validateOnly`. |
| seeding | `transcode.TestSeedProfiles`: the four rows equal section 6.4 and each passes `validateProfile`. `api.TestDeleteTranscodeProfile`: delete `720p-h264` → 200, then 404, and `defaultProfileIds` is `["1080p-h264","480p-h264"]`; stale etag 409; 404; member 403; `validateOnly` keeps it. `cmd/fractal.TestServeSeededProfileNotRecreated` (restart). |
| list | `api.TestListTranscodeProfiles`: the seeded four in `id` order with `totalSize` 4; member allowed, guest 403; `filter=kind = AUDIO` → `aac-stereo`; `orderBy=displayName desc`; `pageSize=2` pages; unknown filter field 400. `api.TestGetTranscodeProfile`: 200, 404, guest 403. |
| wiring | `TestServe` extension. |

## 6. Decisions and assumptions

### 6.1 Defaults

Spec-stated defaults are used as written (marked S). The others (marked D) are decided here and written into the spec.

| Field | Default | | Field | Default | |
|---|---|---|---|---|---|
| `server_name` | setup's value (`Fractal` if blank) | existing | `transcoding.max_concurrent_jobs` / `_tasks` | 0 (unlimited) | D |
| `metadata_language` | `en` | D | `metadata_region` | `US` | D |
| `transcoding.storage_placement_policy` | `MOST_AVAILABLE_BYTES` | S | `transcoding.default_storage_location_id` | `""` | D |
| `transcoding.default_profile_ids` | the three seeded video profiles | S | `transcoding.default_audio_profile_ids` | `["aac-stereo"]` | S |
| `transcoding.default_task_max_attempts` | 3 | D | `transcoding.segment_duration` | 6s | D |
| `transcoding.delete_renditions_on_source_removal` | false | D | `include_transcription_by_default` | false | D |
| `include_trickplay_by_default` | true | D | `include_marker_detection_by_default` | true | D |
| `hardware_acceleration.mode` | `DISABLED` (§13 has the operator switch it on) | D | `hardware_acceleration.hardware_decode` / `_encode` | true / true | D |
| `hardware_acceleration.allow_software_fallback` | true | D | `hardware_acceleration.tonemap_on_gpu` | false | D |
| `hardware_acceleration.max_concurrent_sessions` | 0 (no cap) | D | `allowed_backends`, `hardware_codecs`, `device` | empty (= any / all / unset) | D |
| `playback.max_concurrent_streams_per_user` / `_total` | 0 / 0 | D | `playback.terminate_oldest_on_limit` | false | D |
| `playback.session_idle_timeout` / `_end_timeout` / `_retention` | 60s / 5m / 24h | S | `trickplay.enabled` | true | D |
| `trickplay.interval`, `widths`, `image_format`, `jpeg_quality`, `tile_columns`, `tile_rows` | 10s, [320], `jpeg`, 80, 10, 10 | S | `markers.enabled` | true | D |
| `markers.detect_types`, `min_confidence`, `min_intro_duration`, `max_intro_duration` | [INTRO, CREDITS], 0.7, 10s, 300s | S | `markers.derive_from_chapters` / `auto_detect_on_scan` | true / false | D |
| `search.max_edit_distance`, `index_file_paths`, `index_overviews`, `suggest_limit` | 2, true, true, 10 | S | `search.fuzzy_enabled` | true | D |
| `transcription.enabled` | false | D | `transcription.model` | `BASE` | D |
| `transcription.custom_model_id` / `language_code` | `""` / `""` (auto) | D | `transcription.word_timestamps` | true (alignment needs it) | D |
| `transcription.device` / `compute_type` | `AUTO` / `FLOAT16` | D | `transcription.vad_filter` / `beam_size` / `max_source_duration` | true / 5 / 6h | D |
| `subtitles.sidecar_extensions` | `.srt`, `.ass`, `.vtt` | S | `subtitles.min_alignment_confidence` / `max_auto_offset` | 0.75 / 300s | S |
| `subtitles.extract_embedded_on_scan` / `import_sidecar_files` | true / true | D | `subtitles.preferred_language_codes` | [] (all) | D |
| `subtitles.auto_align_on_import` / `_on_transcription_complete` | true / true | D | `subtitles.allow_rate_adjustment_by_default` | false | D |
| `workers.lease_duration`, `heartbeat_interval`, `ephemeral_registration_ttl`, `lease_poll_timeout` | 60s, 15s, 120s, 30s | S | `workers.enable_builtin_worker` / `builtin_worker_max_tasks` / `max_lease_extensions` | true / 1 / 0 | D |
| `scanning.scan_on_startup` / `watch_filesystem` | true / false | D | `scanning.scan_interval` | 6h (0 = no periodic scan) | D |
| `scanning.ignored_patterns` | [] (syntax is task 12's) | D | `image_cache.path` | `""` = `<data dir>/images` | D |
| `image_cache.max_size_bytes` / `download_on_scan` | 0 (unlimited) / true | D | `image_cache.cached_types` | POSTER, BACKDROP, LOGO, STILL, PROFILE | D |
| `image_cache.allow_anonymous_images` | true | S (A6) | `auth.*` | as `auth.DefaultSettings()` | S |

### 6.2 Unset means default

Proto3 cannot tell unset from zero, and `codec.ApplyUpdate` resets a masked field the body leaves out, including every field of a sub-message replaced whole. So `normalise` replaces these zero values by their default on every write and on load: an `UNSPECIFIED` enum; every duration and number whose default is non-zero, except where 0 is a documented meaning (`max_concurrent_jobs`, `max_concurrent_tasks`, both stream limits, `max_concurrent_sessions`, `max_lease_extensions`, `max_size_bytes`, `scan_interval`); `metadata_language`, `trickplay.image_format`; and the lists `trickplay.widths`, `markers.detect_types`, `subtitles.sidecar_extensions`, `image_cache.cached_types` (an empty list there has no use: the `enabled`/`import` switch turns the feature off). Booleans cannot be normalised and keep what the client sent; the spec tells clients to mask leaf fields or send a whole sub-message. In `auth`, values ≤ 0 become the default, as §7.6 already says; elsewhere a negative value is `INVALID_ARGUMENT`. This matches AIP-134 ("reset to its default"), with the server's default, so §14 needs no row.

### 6.3 Validation

Field paths in errors are `settings.` plus the JSON path. Rules (sanity bounds, kept in `validate.go` and summarised in the spec as "each numeric setting has a range; outside it is `INVALID_ARGUMENT`"):

- `server_name`: trimmed, 1–100 characters, valid UTF-8 (same limit as setup); checked only when it changed, since it is empty before setup. `metadata_language`: language tag (`^[A-Za-z]{2,3}(-[A-Za-z0-9]{1,8})*$`, ≤ 35 bytes). `metadata_region`: `""` or two letters, stored upper-case.
- `tmdb_api_key`: trimmed; `""` or 1–1024 printable ASCII characters (0x21–0x7E). The error never quotes it.
- Transcoding: caps 0–10000; `default_task_max_attempts` 1–100; `segment_duration` 1s–60s; `default_storage_location_id` `""` or `store.ValidID`, required when `FIXED`; each default list ≤ 32 IDs, no duplicates, existence and kind by `Check`.
- Hardware acceleration: no `UNSPECIFIED` or duplicate in `allowed_backends` and `hardware_codecs`; `device` ≤ 255 bytes, no control characters; `max_concurrent_sessions` 0–1000. When `mode` is not `DISABLED`, at least one of `hardware_decode` and `hardware_encode` must be true (otherwise the GPU would never be used: a silent misconfiguration, which typically comes from replacing the whole sub-message, see 6.2). The error names `…hardwareAcceleration.hardwareEncode` and says that decode or encode must be on. On a profile override, `mode` is required (`UNSPECIFIED` is an error, not a default). All of this lives in `ValidateHardwareAcceleration`, so settings and profile overrides share it.
- Playback: limits 0–10000; idle 10s–1h; end > idle and ≤ 24h; retention 1h–365d.
- Trickplay: interval 1s–10m; 1–8 unique widths, each even and 32–1920; format `jpeg`/`webp`; quality 1–100; columns and rows 1–20.
- Markers: unique, non-`UNSPECIFIED` types; `min_confidence` in (0, 1]; 1s ≤ min intro < max intro ≤ 30m.
- Search: edit distance 1–3; suggest limit 1–50.
- Transcription: `CUSTOM` requires `custom_model_id` (≤ 255 bytes, no control characters); `language_code` `""` or a tag; beam 1–16; max source duration 1m–48h.
- Subtitles: each extension one of `.srt`, `.vtt`, `.ass`, `.ssa` (the formats §6.1 supports, minus TTML which has no sidecar convention), lower-cased, no duplicates; language codes are tags, ≤ 32; confidence in (0, 1]; offset 1s–1h.
- Workers: built-in max tasks 1–64; lease 10s–1h; heartbeat 1s to half the lease; registration TTL 30s–24h; poll timeout 1s–5m; extensions ≥ 0.
- Scanning: interval 0 or 5m–30d; ≤ 100 patterns, each 1–255 bytes of valid UTF-8 without NUL.
- Image cache: path `""` or absolute and `filepath.Clean`; size ≥ 0; types unique, non-`UNSPECIFIED`.
- Auth: after filling, access 1m–24h, refresh 1h–365d, delivery 1m–7d, worker 1m–24h, lockout 1s–24h, password minimum 1–128, failures 1–100.

### 6.4 Seeded profiles

All `enabled: true`, `packaging: {}` (per-segment files), no override, no selector. Video: codec `H264`, encoder `libx264`, preset `medium`, profile `high`, pixel format `yuv420p`, no CRF, `dynamicRangeHandling: TONEMAP` (an H.264 SDR ladder).

| ID | Display name | Box | Bitrate / max | `skipIfSourceSmaller` |
|---|---|---|---|---|
| `1080p-h264` | 1080p H.264 | 1920×1080 | 6 Mb/s / 9 Mb/s | true |
| `720p-h264` | 720p H.264 | 1280×720 | 3 Mb/s / 4.5 Mb/s | true |
| `480p-h264` | 480p H.264 | 854×480 | 1.2 Mb/s / 1.8 Mb/s | false (every source gets one rendition) |
| `aac-stereo` | AAC stereo | — | AAC, encoder `aac`, 160 kb/s, 2 channels, 48 kHz; `audioTracks: {mode: ALL}` (commentary excluded) | false |

### 6.5 Profile rules

- `?id=` is required (there is no profile ID prefix to generate one with). It must pass `store.ValidID`. `trickplay`, `transcript` and `subtitles` are refused in any case (a directory name on a case-insensitive filesystem would collide). IDs ending in `-a` followed by digits are refused too: B5 stores audio at `{item}/{profile}-a{streamIndex}/`, so a video profile `aac-a1` would share a directory with stream 1 of `aac`. This check ignores case too (`foo-A1` is refused), for the same filesystem reason. IDs must be unique regardless of case: `1080P-H264` cannot be created beside `1080p-h264` (`ALREADY_EXISTS`), enforced by the unique `COLLATE NOCASE` index and a check before insert. The stored ID keeps the case it was created with, and get, update and delete match it exactly.
- `kind` required. VIDEO: `video` set; `audio` and `audio_tracks` unset; `dynamic_range_handling` `UNSPECIFIED` becomes `PASSTHROUGH_OR_TONEMAP`. AUDIO: `audio` set; `video` unset; `dynamic_range_handling` must be `UNSPECIFIED`; missing `audio_tracks` becomes `{mode: ALL}`, and `UNSPECIFIED` mode becomes `ALL`. `packaging` nil becomes `{}`.
- `display_name` blank becomes the ID; ≤ 100 characters. `description` ≤ 1000 characters. `enabled` is taken as sent (proto3: omitted means false).
- Video: codec required; width and height each even, 16–16384; `bitrate_bps` 1 kb/s–1 Gb/s (it is the basis of `estimated_output_bytes`, so it is required even with CRF); `max_bitrate_bps` 0 or ≥ bitrate; CRF 0–51 (H.264/HEVC) or 0–63 (AV1); `max_frame_rate` 0 or (0, 240].
- Audio: codec required; bitrate 8 kb/s–1.5 Mb/s; channels 0–8; sample rate 0 or 8000–192000. Track selection: `BY_LANGUAGE` and `ORIGINAL_PLUS_PREFERRED` need ≥ 1 language tag; ≤ 16 tags; `max_tracks` 0–64; `max_channels` 0–8.
- `encoder`, `preset`, `pixel_format`, `profile`, `level` are passed to ffmpeg as argument values, so each is `""` or `^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$` (no leading `-`, no spaces).
- `worker_selector`: ≤ 32 entries; keys `^[A-Za-z0-9][A-Za-z0-9._/-]{0,62}$`; values ≤ 255 bytes of valid UTF-8.
- Deleting a profile removes its ID from both default lists in the same transaction (chosen over refusing the delete: the spec says seeded profiles "can be edited or deleted").

### 6.6 Other choices

- `Settings.server_name` reads and writes `server_meta.server_name`, the copy setup writes and `ServerInfo` reads, as `store.MetaServerName`'s comment asks. No second copy.
- The TMDB key is stored in plain text in its own column: the server must send it to TMDB. Task 38's export must leave the column out; the column comment says so.
- Package placement: `internal/settings` is new (settings are used by nearly every later package, and `internal/config` is taken by start-up flags). Profiles go in `internal/transcode`, which tasks 16–21 extend.
- `OnChange` callbacks run synchronously after commit rather than through a channel: there are no consumers yet, the contract is simplest, and task 11 can hand off to its hub from the callback.

## 7. Risks

- **The decided defaults and bounds (6.1, 6.3, 6.4) are judgment calls.** They are written into the spec so the owner can see and change them; nothing is released, so changing one later costs a line in `Defaults()` and the spec.
- **Replacing a sub-message whole resets its booleans to false** (6.2 cannot help). A UI that sends partial sub-messages would switch features off. The spec paragraph says to mask leaf fields, and §13 now does so itself; task 47's UI must do that too. The worst case, hardware acceleration enabled with decode and encode off, is now refused (6.3). Other booleans still fail silently.
- **Leaking the TMDB key.** Guarded three ways: separate column, cleared in the resource view, INPUT_ONLY stripping in `codec.Marshal`; `Change` and `Current()` hold it and are documented as never to be logged. The log-capture test covers the request paths. Review any `slog` call that takes a settings message.
- **Deadlock or ordering bugs in `Update`.** `OnChange` runs under the update mutex; a subscriber that calls `Update` deadlocks. Documented, and the test uses a subscriber that only records.
- **Profile delete inside `Settings.Update`.** A profile that is not a default must still be deleted (the commit happens even with no settings diff), and `validateOnly` must roll back the `DELETE`. Both are tested.
- **Existing API tests depend on `newAuthEnv`.** Building settings into it must not change what `auth` sees unless a test sets `envOptions.settings`; `settings.Defaults().Auth` equals `auth.DefaultSettings()`, and the full suite runs in `make check`.
- **Start-up order.** `settings.Open` must run after `db.Migrate` and before requests are let in; `Readiness.Starting("settings")` holds the gate. A seed failure fails start-up rather than leaving a server without settings.
