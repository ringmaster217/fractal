# Fractal implementation plan

This plan builds the API server, the transcode worker and the Angular web UI described in `docs/`. The Android client is out of scope.

There are 53 tasks, meant to be given to agents one at a time, in order. Each task leaves the repo building and passing its tests.

**To assign a task**, tell the agent: *"Do task NN in plan.md. Read the sections 'Decisions' and 'Rules for every task' first."*

## Milestones

| After task | What works |
|---|---|
| 11 | Sign-in, users, settings, storage, live events |
| 15 | Scanning a library produces a full catalog with metadata and artwork |
| 21 | Jobs run and produce playable renditions |
| **29** | **First usable version: browse and play in the browser** |
| 39 | API feature-complete |
| 50 | Web UI feature-complete |
| 53 | Audited, tested end to end, and packaged |

Tasks 12–28 have no admin UI, so libraries, storage and jobs are configured with `curl` until tasks 42–47.

---

## Decisions

"Spec" means `docs/media-server-api-design.md`. "Prototype" means `docs/design/src/App.tsx`.

### A. Decided by the project owner

| # | Decision |
|---|---|
| A1 | Accent colour is `#6366F1`. The `#4F84E8` in the guidelines, and the leftover `rgba(79,132,232,…)` in the prototype, are wrong. |
| A2 | The product is called **Fractal**. The prototype's triangle logo is a placeholder. "Prism" must not appear in the UI. |
| A3 | Transcription uses **whisper.cpp** as an external binary. No Python. |
| A4 | Screens missing from the prototype are built in the same visual style, without waiting for designs. |
| A5 | Worker output upload is **`POST`**, not `PUT` (spec §10.5, method 203). `PUT` is never used. |
| A6 | `image_cache.allow_anonymous_images` defaults to **true**. If it is off, the UI falls back to authenticated fetches. |
| A7 | API messages are real `.proto` files. Go and TypeScript types are generated from them. HTTP routes are hand-written; there is no gRPC. |
| A8 | The API is **not** extended for these prototype features, so they are left out of the UI: archive upload on import, library sizes, lists of available genres/networks/codecs, Pause Queue, Chromecast. |

### B. Proposed fixes for gaps and contradictions in the spec

The spec is silent or contradicts itself on these points. Task 01 writes them into the spec, so **review this table before assigning task 01**.

| # | Problem | Proposed resolution |
|---|---|---|
| B1 | Several messages are used but never defined: `Season`, `Session`, `ApiKey`, `StorageLocation`, `VideoEncodeSpec`, `AudioEncodeSpec`, `PackagingSpec`, `ProfileSpec`, `TranscriptSummary`, `TaskLease`, `Import`, health, filesystem and most request/response messages. So are the enums `AuthMethod`, `MetadataState` and `TvShow.Status`. | Task 03 defines them from the surrounding prose and examples, and adds the resource messages to the spec. |
| B2 | Shows have `user_state.favorite`, but nothing can write it. | `watchStates/{item}` also accepts a `tv_…` ID. Only `favorite` is writable on it. |
| B3 | §9.7 says an operator can pin a job to the built-in worker. §9.6.2 and §15 say no client can pin. | Remove the §9.7 sentence. There is no manual pinning. |
| B4 | One item's renditions can land on different storage locations, but `PlaybackInfo.storage_location_id` is singular. | Each rendition records its own location, and delivery resolves files through it. The singular field reports the newest rendition's location. |
| B5 | The disk layout covers video only. | Video: `{item}/{profile}/`. Audio: `{item}/{profile}-a{streamIndex}/`. Trickplay: `{item}/trickplay/{width}/`. Transcript: `{item}/transcript/`. Subtitle originals live in the data directory. The profile IDs `trickplay`, `transcript` and `subtitles` are reserved. |
| B6 | Segments are cached as `immutable` for a year, but re-encoding a stale profile reuses the same URLs, so browsers would play old bytes. | The manifest and trickplay index add `?v={revision}` to URLs. Paths do not change. |
| B7 | Permissions are not stated for many methods. | Jobs, tasks, profile reads and capabilities: `TRANSCODE_MANAGE`. Library reads: `LIBRARY_READ`, limited to visible libraries. Metadata edits, images and refresh: `METADATA_EDIT`. Deletes of items and renditions: `MEDIA_DELETE`. All other configuration, including reading settings and storage: `SERVER_MANAGE`. |
| B8 | A fresh server has no transcode profiles, so nothing can be encoded. | Seed H.264, HEVC, HEVC HDR and AV1 HDR ladders, `aac-stereo` and `aac-surround` on first start and make them the defaults, with only H.264 up to 1080p and the audio enabled (§7.8). |
| B9 | It is not said what happens when a source file disappears, for example when a drive is unmounted. | An unreachable or unexpectedly empty library root fails the scan and removes nothing. Otherwise missing items are hidden but keep their ID, watch history, subtitles and markers, and are restored if the file returns or the same title appears at a new path. |
| B10 | `sourceUri` has no defined schemes and could be used to reach internal services. | Import accepts `https://`, `http://`, or `file://` inside the browse roots. Subtitle upload accepts only `http(s)` and refuses private, loopback and link-local addresses, including after redirects. |
| B11 | It is not said how `max_concurrent_jobs` and `max_concurrent_tasks` are enforced. | The server grants no lease that would exceed them. 0 means unlimited. |
| B12 | `.sub` is a default sidecar extension, but that format is unsupported. | Remove it from the defaults. |
| B13 | §2.9 omits chapters from the fields excluded by the `BASIC` view; §6.6 includes them. | Follow §6.6: `BASIC` excludes chapters. |
| B14 | The "exhaustive" list of unauthenticated endpoints in §2.2 omits `/healthz`, `/readyz` and anonymous images. | Add them. |
| B15 | §10.4 allows AVIF/WebP negotiation for images. | v1 serves JPEG, or PNG where transparency matters. No negotiation. |
| B16 | The return type of `CreateImport` is not stated. | It returns an `Operation` whose response is an `Import`, matching export. |

### C. Open point

The spec has no setting to **transcode new files automatically after a scan**. The plan follows the spec: new items stay `NOT_TRANSCODED` until someone queues them, either per item or with `movies:transcode` and `skipExisting`. If you want automatic queueing, add a `ScanSettings` field in task 01 and implement it in task 37.

### D. Technology

| Area | Choice |
|---|---|
| Server | Go 1.27, one binary `fractal` with subcommands `serve`, `worker`, `version` |
| Database | SQLite in WAL mode via `modernc.org/sqlite` (no cgo) |
| Contract | `buf`, `protoc-gen-go`, `protoc-gen-es`; JSON through `protojson` |
| Media tools | External `ffmpeg`, `ffprobe`, `whisper-cli` (whisper.cpp) and `fpcalc` (Chromaprint) |
| WebSocket | `github.com/coder/websocket` |
| Web | Angular 22 (standalone components, signals), Tailwind CSS 4, dash.js 5 |
| Tests | `go test`, Vitest, Playwright |

### E. Repository layout

```
cmd/fractal/            entry point and subcommands
proto/fractal/v1/       .proto files, the source of the API types
internal/gen/           generated Go (committed)
internal/api/           router, codec, errors, one handler file per resource
internal/store/         SQLite, migrations, queries
internal/filter/        AIP-160 filters and orderBy, compiled to SQL
internal/auth/          passwords, tokens, permissions
internal/settings/      the settings singleton: defaults, validation, change notification
internal/catalog/       scanner, probing, metadata, images, search
internal/transcode/     profiles, jobs, placement, scheduler, leases
internal/fsaccess/      browse roots, the filesystem methods, path validation
internal/storage/       storage locations, marker files, health monitor
internal/worker/        worker runtime, shared by built-in and remote
internal/delivery/      manifests, segments, playback sessions
internal/events/        event hub and WebSocket
internal/webui/         embedded build of the web app
web/                    Angular app; generated TypeScript in web/src/gen
```

---

## Rules for every task

1. **Read first.** Read `CLAUDE.md`, the decisions above, and the spec sections listed in the task. The spec is over 3,000 lines, so don't read it all.
2. **Follow the contract.** If the spec is unclear or wrong beyond the decisions above, stop and ask. Agreed changes go into the spec in the same change.
3. **Stay in scope.** Don't build parts of later tasks. If an earlier task left a bug that blocks you, fix it and say so.
4. **Every endpoint** goes through the shared router, codec, error and permission helpers, and has tests for success, missing permission, not found and invalid input. Items in libraries the caller can't see return `NOT_FOUND`.
5. **Publish events.** Once task 11 exists, any change to a resource with a topic in §11.4 publishes the matching event.
6. **Media tests** generate short clips with ffmpeg at test time. Don't commit media, and skip with a clear message when a tool is missing.
7. **External services** (TMDB) are faked in tests. No test needs the internet.
8. **Web screens** use the shared components and design tokens, handle loading, empty and error states, hide actions the user lacks permission for, and work by keyboard. Use the spec's names, not the prototype's (`SUCCEEDED` not `COMPLETED`, `RENDITION` not `VIDEO_RENDITION`). Don't show endpoint paths in the UI as the prototype does.
9. **Finish** with `make check` passing, `CLAUDE.md` updated if commands or layout changed, and a short report of what was built, what was tested and anything left open.

---

## Phase 1: Foundations

### 01. Correct the spec
- **Read:** the sections named in table B, plus §2.1, §2.2, §7.6, §10.4, §10.5, §12, §14.
- **Build:** apply A5, A6 and B2–B16 to the spec. Rename method 203 to `UploadTaskOutput` with `POST`. Fix the wrong cross-reference in §2.1 (filesystem methods are in §7.9). Set the accent in `Guidelines.md` to `#6366F1` and update the accent and `PUT` notes in `CLAUDE.md`. Leave the old copy of the spec in `docs/design/src/imports/` alone.
- **Done when:** a search of the spec finds no `PUT` route, every row of table B except B1 is reflected, and the method count in §12 is still 210.

### 02. Scaffold the repo
- **Methods:** 26
- **Read:** §7.11.
- **Build:**
  - The layout in section E, `cmd/fractal` with its subcommands, structured logging and graceful shutdown.
  - Start-up configuration by flag and `FRACTAL_*` environment variable: listen address, data directory, browse roots, CORS origins, trusted proxies, tool paths.
  - An Angular app in `web/` with Tailwind, embedded in the binary, with client-side routes falling back to `index.html`. `go build` must work without a web build present.
  - `GET /healthz`.
  - `make` targets `gen`, `build`, `test`, `lint`, `check`, `dev`; `.gitignore`; a GitHub Actions workflow running `make check`.
- **Done when:** `make build` gives one binary that serves the Angular page and `/healthz`, and `make check` passes from a clean clone.

### 03. Write the protobuf contract
- **Read:** every `proto` block in the spec, §2.10, §2.17, and the JSON examples in §3–§11 and §13.
- **Build:**
  - All resources, enums, and request and response messages under `proto/fractal/v1/`, keeping the spec's field numbers and `field_behavior` annotations.
  - The messages missing under B1. Add the resource messages to the spec.
  - `buf` configuration and generation of Go and TypeScript, with generated code committed and a CI check that it is current.
- **Watch for:** the spec nests enums, and values such as `QUEUED` repeat, so nesting must be kept. Disable the lint rules that conflict with this.
- **Done when:** both languages compile, and a test decodes the spec's JSON examples into the Go types and back without losing fields.

### 04. HTTP foundation
- **Read:** §2.1, §2.5, §2.9–§2.17, §10 (first paragraph).
- **Build:**
  - A router that supports `/{id}:verb`, `/collection:verb` and `{path=**}`. Go's `ServeMux` cannot match a wildcard followed by `:verb`.
  - A protojson codec that emits default values, strips `INPUT_ONLY` fields from responses and ignores `OUTPUT_ONLY` fields in requests.
  - AIP-193 errors with typed details, and separate bare-status errors for §10 paths.
  - Shared helpers: `updateMask` (required, nested paths), `fields`, page size and tokens, `etag`, `validateOnly`, and `requestId` replay for 12 hours.
  - Request logging that never records tokens, panic recovery, body limits and CORS.
- **Done when:** a sample resource in tests exercises each helper, including `INVALID_ARGUMENT` for a missing `updateMask` and `ABORTED` for a stale etag.

### 05. Database, filters and ordering
- **Methods:** 27
- **Read:** §2.5–§2.8, §7.11, and all `filter=` examples in the spec.
- **Build:**
  - SQLite access with WAL, one writer, foreign keys and embedded forward-only migrations.
  - Type-prefixed ID generation (§1.3).
  - `internal/filter`: a parser for the AIP-160 subset in §2.6 that compiles to parameterised SQL from a per-resource field map, including repeated fields (`genres:"Drama"`) and nested ones (`capabilities.accelerators.backend`).
  - `orderBy` compiled the same way, and keyset pagination with stable tie-breaks.
  - `GET /readyz`, with migration progress and room for later checks.
- **Done when:** every filter example in the spec compiles, unknown fields give `INVALID_ARGUMENT`, fuzz tests show no SQL injection, and paging is stable while rows are inserted.

## Phase 2: Server core

### 06. Setup, sign-in and permissions
- **Methods:** 1–6, 9
- **Read:** §2.2, §2.4, §3.1–§3.4, `AuthSettings` in §7.6.
- **Build:** Argon2id password hashing; setup of the single `OWNER`, safe against two simultaneous calls; signed access tokens checked against password change time, user enabled state and session state; rotating refresh tokens with family revocation on reuse; sign-in limits per username and address with one generic error; role defaults plus overrides; middleware that keeps token types separate and offers permission checks.
- **Done when:** tests cover refresh reuse revoking the family, a password change invalidating tokens, lockout, and a wrong-plane token giving 403.

### 07. Users, sessions and API keys
- **Methods:** 7, 8, 10–13, 15–21
- **Read:** §3.2–§3.7.
- **Build:** user management with the self-service field limit; owner protections (cannot be demoted, disabled or deleted); `me` resolution; session listing and revocation; API keys shown once, stored hashed, with permissions intersected with the owner's on every request.
- **Done when:** demoting a user immediately narrows their API key, and a member cannot change their own role or library access.

### 08. Settings and transcode profiles
- **Methods:** 22, 23, 39–43
- **Read:** §7.1–§7.6, §7.8, §8.3 (specs).
- **Build:** the settings singleton with every default from the spec, validation, and a write-only TMDB key exposed as `tmdbApiKeySet` and a hint; an internal way for other packages to react to setting changes; profile CRUD with client-assigned IDs, the exactly-one-of video/audio rule and an immutable `kind`; the seeded profiles (B8).
- **Done when:** a new database returns the documented defaults, a nested mask such as `transcoding.hardwareAcceleration.mode` changes only that field, and the TMDB key never appears in a response or log.

### 09. Filesystem inspection and storage locations
- **Methods:** 34–38, 44–47
- **Read:** §7.2.2, §7.8, §7.9 (all of §7.9.1).
- **Build:** the four filesystem methods with every requirement in §7.9.1; storage location CRUD with a health monitor for state and free space, and one default at a time; `NESTED_UNDER_LIBRARY` and the reverse check; refusal to delete a location that still holds renditions; storage checks in `/readyz`.
- **Done when:** tests cover `..`, a symlink leaving a root, a root that is itself a symlink, a path outside the roots giving the same 403 whether or not it exists, and rate limiting.

### 10. Operations
- **Methods:** 207–210
- **Read:** §2.15.
- **Build:** a persisted `Operation` store and a background runner with typed metadata, progress and response, cancellation, a concurrency limit, and operations interrupted by a restart marked failed. Callers see their own operations; `SERVER_MANAGE` sees all.
- **Done when:** a test operation can be followed, cancelled and listed, and survives a restart as a clear failure.

### 11. Real-time events
- **Methods:** 205, 206
- **Read:** §11.
- **Build:** an in-process event hub; single-use tickets and bearer connection; topic subscriptions with a permission check each; a per-user sequence and replay buffer; coalescing of lossy events; bounded send buffers with the §11.7 overflow behaviour; keepalive and connection limits; forced unsubscribe on permission change; shutdown notice. Publish events for the resources built so far.
- **Done when:** tests cover ticket reuse, replay after reconnecting, `SEQUENCE_EXPIRED`, a slow client not growing memory, and a forbidden topic failing alone in a mixed request.

## Phase 3: Catalog

### 12. Libraries and scanning
- **Methods:** 28–33
- **Read:** §4.1, §4.5, §6.6, §7.6 (`ScanSettings`), §7.7.
- **Build:**
  - Library CRUD, with deletion removing catalog entries but never source files.
  - A scan `Operation` that walks directories, applies ignored patterns, skips unchanged files by size and modification time, and probes the rest with ffprobe into `MediaSource`: streams, dynamic range, chapters, subtitle extraction state.
  - Filename parsing for movies (`Title (Year)`) and episodes (`S01E05`, multi-episode, `1x05`, season folders, specials).
  - The missing-file rules in B9, and progress events.
  - Wire `fsaccess.Options.LibraryDirectories`, and apply `fsaccess` validation with purpose `LIBRARY` to library directories.
- **Done when:** a table of at least 40 realistic filenames parses correctly, a rescan with no changes does no probing, an unmounted root removes nothing, and a file that returns gets its old ID back.

### 13. Catalog methods
- **Methods:** 61–65, 69–72, 75–77, 79–83, 86–89
- **Read:** §1.3, §2.8, §2.9, §4.3–§4.5.
- **Build:** get, list, batch get, update and delete for movies, shows, seasons, episodes and people; the `-` wildcard and the flat episode alias; `BASIC` and `FULL` views; library access applied in SQL; `totalSize`; show and season counts and `PlaybackRollup`; edits honouring `metadata_locked`. Leave `user_state` empty until task 24.
- **Done when:** a user limited to one library sees nothing from others in any list, count, credit or batch result, and listing 5,000 movies in `BASIC` view takes a fixed number of queries.

### 14. TMDB metadata and people
- **Methods:** 66, 73
- **Read:** §4.2–§4.5, §7.1.
- **Build:** a rate-limited TMDB client; matching by title and year with a confidence threshold, and between equal movies by running time and vote count; details, credits, external IDs, content ratings and alternative titles in the configured language and region; people and credits; automatic lookup after scanning new items; refresh operations; locked items left alone. Without an API key, items keep their parsed names and an unmatched state.
- **Done when:** tests against a fake TMDB cover a match, an ambiguous match, no match, rate limiting and a missing key.

### 15. Images
- **Methods:** 14, 48–50, 67, 74, 78, 84, 199
- **Read:** §4.2, §7.6 (`ImageCacheSettings`), §10.4.
- **Build:** a content-addressed image store with dimensions, blurhash and dominant colour; downloads after metadata lookup and on demand for `PENDING` images (202 on timeout, 404 on permanent failure); size variants made on first request; cache limits, stats, warm and purge; setting item images and user avatars; authorisation by bearer, delivery token or anonymous access (A6). Uploads are checked and re-encoded, with a pixel limit.
- **Done when:** no response contains a TMDB image URL except `source_uri`, identical images are stored once, and turning anonymous access off gives a bare 401.

## Phase 4: Transcoding

### 16. Transcode jobs
- **Methods:** 149–163
- **Read:** §2.13, §2.14, §7.2, §7.2.2, §7.8, §8.
- **Build:** job creation that expands into tasks with immutable spec snapshots, audio fan-out by `AudioTrackSelection`, and skipping per `skip_if_source_smaller`; storage placement with pending bytes; all fan-out and convenience methods with `skipExisting` and `validateOnly`; wire `storage.Options.Usage` for pending bytes, and place only on `OK` locations; job state derived from tasks; cancel, retry, purge, priority; derived `PlaybackInfo.state`. Task types whose worker support arrives later can still be queued. Persist `requestId` replay for job creation in the same transaction, so a retry after a restart does not queue duplicates (task 04 keeps it in memory only).
- **Done when:** the §8.5 example yields exactly the eight tasks described, a 62-episode fan-out spreads across two locations, and all three placement failure cases return the documented errors.

### 17. Worker registration and administration
- **Methods:** 24, 164–177, 179, 180, 184
- **Read:** §7.5 (capability discovery), §9.1–§9.5.
- **Build:** pools and persistent workers with tokens shown once; rotation with a grace period; registration including takeover and pool limits; heartbeats with token rotation and directives; offline detection and ephemeral expiry; drain, resume and deregister; capabilities with `ONLINE` and `STALE` entries.
- **Done when:** tests cover a second live registration being refused, takeover, a full pool, an ephemeral worker expiring, and a scaled-to-zero pool still showing its accelerators as `STALE`.

### 18. Scheduling and leases
- **Methods:** 178, 181–183
- **Read:** §9.5 (leasing onward), §9.6.
- **Build:** eligibility rules; the three dispatch tiers with compare-and-set pinning; long-polling that wakes on new work; lease extension with progress, expiry with requeue, and complete, fail and release semantics; retry limits; the concurrency caps in B11; `scheduling_reason` for every waiting task; pin clearing.
- **Done when:** a concurrent test with many workers never leases a task twice and sets each pin once, releasing uses no attempt, and an expired lease cannot be completed.

### 19. Worker file transfer
- **Methods:** 201–204
- **Read:** §9.7, §10.4 (logs), §10.5.
- **Build:** ranged source download; idempotent `POST` upload with checksum into a staging area per attempt; finalise with atomic promotion; validation that outputs match the task's expected layout; clean-up of abandoned staging; task log storage and ranged reading. All worker I/O requires a live lease.
- **Done when:** an interrupted download resumes, a worker that lost its lease gets `ABORTED`, a partial upload is never visible to delivery, and a path containing `..` is refused.

### 20. Worker runtime
- **Read:** §7.6 (`WorkerSettings`), §9.3, §9.5, §9.7.
- **Build:** one worker engine with two transports: HTTP for `fractal worker`, and an in-process one for the built-in worker that calls the same service layer but reads and writes disk directly. Capability detection (encoders, test-encoding on accelerators, whisper models, `fpcalc`), task slots, a bounded local source cache, supervised subprocesses with parsed progress and log upload, and shutdown on `SIGTERM`. Include a simple test task type to prove the loop.
- **Done when:** a remote worker process and the built-in worker both complete test tasks against one server, killing the remote worker requeues its task, and `SIGTERM` releases it without using an attempt.

### 21. Video and audio encoding
- **Methods:** 68, 85
- **Read:** §4.1, §7.8, §10.1, B5.
- **Build:**
  - `RENDITION` and `AUDIO_RENDITION` tasks with software encoders (H.264, HEVC, AV1; AAC, Opus), producing fragmented MP4 with keyframes aligned across all rungs. The worker reports the real segment durations.
  - Both packaging forms: separate segments and `single_file_segments`.
  - Scaling without upscaling, downmixing, HDR10 and HLG preservation, HDR to SDR tonemapping, and Dolby Vision where the ffmpeg build supports it. If a `PRESERVE` profile can't be met, the task fails as non-retryable.
  - Measured rendition records, replacement of an old rendition with a new revision (B6), and rendition deletion.
  - Add rendition count and bytes to `storage.Options.Usage`, which makes the refusal to delete a location that holds renditions live.
- **Done when:** a generated clip with two audio languages and three video profiles yields three video and two audio renditions that ffprobe validates, segment boundaries match across rungs, and an HDR10 clip tonemaps to BT.709.

## Phase 5: Playback

### 22. Playback sessions and delivery tokens
- **Methods:** 100–105
- **Read:** §5.6, §7.2.1 (`PlaybackSettings`), §10.2.
- **Build:** session creation returning a token and manifest URL; the state machine and timers; stream limits per user and in total, with the detailed error or oldest-session termination; termination on sign-out, permission change and item deletion; implicit sessions; session retention; middleware that attributes each media request to a session and batches counter writes.
- **Done when:** tests cover both limit behaviours, termination blocking the next request, a token refused on another item and on JSON endpoints, and bearer-only streaming being counted.

### 23. DASH manifests and segments
- **Methods:** 185, 186, 192, 193
- **Read:** §10.1, §10.2, B4–B6.
- **Build:** manifests generated from completed renditions, with an audio set per language, correct codec strings, HDR signalling, token propagation and revisions; a hook for subtitle and trickplay sets, added in tasks 30 and 31; segment delivery with ranges, conditional requests, cache headers, content types and strict path confinement.
- **Done when:** the manifest passes a DASH schema check, ffmpeg can play it over HTTP with the token, a partly finished item plays with its completed rungs, an item with none returns 409, and traversal attempts return 403.

### 24. Watch state
- **Methods:** 90–99
- **Read:** §5.1–§5.5, B2.
- **Build:** upsert with thresholds and the two conflict exceptions; mark played and unplayed singly and in bulk by show, season, ID list or filter; an `Operation` above 5,000 items; `user_state` on catalog reads, including show and season aggregates; next-up resolution; continue watching; show favourites; `playbackSessionId` updating the session.
- **Done when:** a table of next-up cases passes (specials, gaps, finished show, item in progress), a late progress report doesn't un-play an item, and catalog lists still use a fixed number of queries.

## Phase 6: First usable web app

### 25. Web shell, API client and sign-in
- **Read:** §2.2, §2.16, §3.1, §3.4; `docs/design/guidelines/Guidelines.md`; prototype lines 1–208 and 4626–4874.
- **Build:** design tokens in Tailwind (A1); Inter bundled locally, not from Google Fonts; a typed API client over the generated types with one shared token refresh across requests and tabs; the refresh token in `localStorage`; route guards by permission; the rail, panel and top bar with real routes; first-run setup, covering owner account, server name, TMDB key, a storage location and a library; sign-in and sign-out.
- **Done when:** a new server can be set up and signed into in the browser, an expired access token refreshes without the user noticing, and "Prism" appears nowhere.

### 26. Shared components and live updates
- **Read:** §4.2, §11.2–§11.7; prototype lines 24–463 and 801–1058.
- **Build:** buttons, inputs, selects, toggles, tables, tabs, dialogs, menus, toasts, state tags, progress bars, avatars, poster and backdrop cards; an image component with blurhash placeholder, size selection and fallback to an authenticated fetch after a 401 (A6); a filesystem path picker; formatting for durations, sizes and bitrates, accepting input such as `5m`; an event service with tickets, reconnection, replay and resynchronisation; a development-only page showing every component.
- **Done when:** component tests cover keyboard use and focus, and the event service recovers from a dropped connection and an expired sequence.

### 27. Home, Movies and TV
- **Read:** §2.6, §4.4, §4.5, §5.4, §5.5; prototype lines 89–136 and 467–604.
- **Build:** the home screen with stat tiles, continue watching, recently added and active jobs, each hidden without permission; movie and show grids with infinite scrolling, sorting and the panel's views and counts; filters for year, HDR, codec, status, genre and network. Fixed values use pickers; genre and network are typed in, or applied by clicking a genre or network on a detail page (A8). Filters live in the URL.
- **Done when:** a library of 5,000 items scrolls smoothly, a filtered view survives reload and back navigation, and cards update live when a job finishes.

### 28. Detail pages
- **Read:** §4.1–§4.5, §5.3, §5.4, §8.5. There is no prototype for these screens.
- **Build:** movie, show with seasons and episodes, episode and person pages, showing artwork, credits, source and rendition details, playback state and explanation when not playable, favourite, played toggles for item, season and show, transcode and refresh actions, metadata editing with locking, artwork selection, and deletion with confirmation.
- **Done when:** every action updates the page without a reload, a stale edit shows a clear conflict message, and a member sees no edit or delete actions.

### 29. Player
- **Read:** §5.2, §5.3, §5.6, §10.1, §10.2; prototype lines 4121–4623, without the cast controls.
- **Build:** a full-screen player on dash.js with resume, seeking, volume, audio and subtitle pickers, keyboard shortcuts and picture-in-picture; the mini player that continues across navigation; progress reports every 10 seconds and on pause, seek, stop and page hide; session updates and clean ending; user language and bitrate preferences; clear messages for stream limits, termination and unsupported codecs.
- **Done when:** a film scanned and transcoded by the server plays in Chromium and Firefox, resumes at the saved position, and shows the administrator's message when terminated.

> **Milestone: first usable version.** Try it with a real library before continuing.

## Phase 7: Remaining API

### 30. Subtitles
- **Methods:** 106–110, 112, 113, 127–131, 133, 134, 187, 188, 194, 195
- **Read:** §6.1, §6.2, §7.4, §10.3, B10, B12.
- **Build:** parsers for SRT, WebVTT, ASS/SSA and TTML with encoding detection and line-numbered errors; upload by multipart, inline or `sourceUri`; CRUD and timing; extraction of embedded text streams; sidecar import and extraction during scans; delivery as WebVTT or SRT with timing applied, or the original; subtitle sets in the manifest.
- **Done when:** CP1252, UTF-16 and GB18030 files convert correctly, an offset change shows on the next manifest fetch without touching the stored file, image-based files are refused, and private addresses are refused for `sourceUri`.

### 31. Trickplay
- **Methods:** 124–126, 145–147, 190, 191, 197, 198
- **Read:** §6.8, §7.2.1, §10.4.
- **Build:** the `TRICKPLAY` task, its resource and delivery endpoints, the item-level generate method, and the image set in the manifest.
- **Done when:** the index arithmetic finds the right thumbnail at the start, middle and end of a clip, and an unknown width returns a bare 404.

### 32. Transcription
- **Methods:** 116, 117, 137, 138, 189, 196
- **Read:** §6.3, §7.3, §8.3; the current whisper.cpp documentation for flags and model files.
- **Build:** the `TRANSCRIPTION` task using `whisper-cli`: audio extraction, language detection or forcing, word timestamps, voice-activity filtering, beam size and device; a documented mapping from `WhisperModel` and `ComputeType` to model files, reporting any approximation in the task log; model detection in a configured directory, and downloading a missing model when a task first needs it; the transcript resource and its four content formats. Also `max_source_duration`.
- **Done when:** a short speech clip produces a transcript in all four formats, a model that no worker has or can download leaves the task `QUEUED` with `MODEL_UNAVAILABLE`, and tests that need the binary skip without it.

### 33. Subtitle alignment and generation
- **Methods:** 111, 114, 115, 132, 135, 136
- **Read:** §6.4, §6.5, §7.4.
- **Build:** alignment of cue text and timing against the transcript, solving for offset and optionally rate, with confidence scoring, preview, the maximum offset and the language mismatch report; item-level alignment; automatic alignment after import or transcription; generation of readable cues from a transcript.
- **Done when:** tests recover a −2.4 s offset and a 25 to 23.976 fps drift from synthetic data, unrelated text scores below the threshold, and preview changes nothing.

### 34. Markers
- **Methods:** 118–123, 139–144, 148
- **Read:** §6.7, §7.2.1 (`MarkerSettings`), §8.3.
- **Build:** marker CRUD, with manual edits protected permanently; the `MARKER_DETECTION` task with black-frame and loudness analysis for credits and an `fpcalc` fingerprint for episodes; correlation across a season on the server when a second fingerprint arrives; markers derived from chapters; season fan-out.
- **Done when:** synthetic episodes sharing an audio segment get matching intro markers after the second one is analysed, and re-running detection never changes a manual marker.

### 35. Search
- **Methods:** 59, 60
- **Read:** §4.6, §7.2.1 (`SearchSettings`).
- **Build:** a full-text and trigram index kept current on scan, metadata change and delete; normalisation, tiered ranking, bounded fuzzy matching and credit propagation; access control before ranking; escaped highlights; page tokens that pin the ranking; substring fallback when the index is cold; a separate fast suggest query.
- **Done when:** every example in §4.6 and §13 step 7 behaves as written, hidden libraries affect no result or count, and suggestions return in under 50 ms on 20,000 items.

### 36. Hardware acceleration
- **Read:** §7.5, §9.6.1.
- **Build:** encoding and decoding with NVENC, VAAPI and QSV, including GPU tonemapping, session limits, codec restrictions, per-profile overrides and software fallback. VideoToolbox, AMF, V4L2 and RKMPP get command construction only, marked untested in the documentation.
- **Done when:** command construction is tested for every backend, mode semantics match the spec, and the backends present on the development machine complete a real encode. The report lists which were really tested.

### 37. Scan automation
- **Read:** §7.4, §7.6 (`ScanSettings`), §7.2.1 (`MarkerSettings.auto_detect_on_scan`), B9.
- **Build:** scans on start-up and at intervals; filesystem watching that waits for files to stop growing and falls back to scanning when watch limits are reached; move and rename handling; stale detection when a source file changes; rendition removal according to `delete_renditions_on_source_removal`; automatic marker detection on scan.
- **Done when:** copying a large file slowly triggers one probe after it finishes, a renamed file keeps its watch history, and settings changes apply without a restart.

### 38. Export and import
- **Methods:** 51–58, 200
- **Read:** §7.10, §10.4, B10, B16.
- **Build:** export operations producing a zstd archive of NDJSON and subtitle files, with expiry and checksum; self-service user export without credentials; import with a validation pass, `MERGE` and `REPLACE`, user mapping, and matching by library-relative path and then provider ID, with unmatched records reported. Guard against oversized archives and unsafe paths inside them.
- **Done when:** a full export imports into a new server whose IDs and library root differ, watch history reattaches, validation writes nothing, and a different format major version is refused.

### 39. Health report
- **Methods:** 25
- **Read:** §7.11.
- **Build:** `/v1/health` with every item the spec lists, and the remaining readiness checks.
- **Done when:** each component can be made to fail in a test and is reported correctly, and `/healthz` still touches nothing.

## Phase 8: Remaining web UI

### 40. Player extras
- **Read:** §6.6–§6.8, §5.5.
- **Build:** trickplay previews while scrubbing, chapter marks, skip buttons for each marker type using `skip_to_time`, a next-episode countdown that respects the user's preference, and position sync with other devices when not playing.
- **Done when:** skip appears only inside a marker's range, and the player works normally when an item has none of this data.

### 41. Search
- **Read:** §4.6; prototype lines 1134–1463.
- **Build:** typeahead in the top bar with the `/` shortcut, the results page with type tabs and counts, safe highlight rendering, "showing results for", and recent searches kept in the browser.
- **Done when:** fast typing never shows out-of-order results, and a title containing HTML is displayed as text.

### 42. Jobs
- **Read:** §8, §9.6; prototype lines 606–672, without Pause Queue.
- **Build:** active, queued, history and failed lists of jobs that expand to tasks; live progress; a job page with task state, errors, readable `scheduling_reason`, pinned worker and log viewer; cancel, retry, priority and purge; a New Job dialog for movies, shows and seasons with profiles, task options and a preview using `validateOnly`.
- **Done when:** progress updates without polling, and a task that can't run explains why.

### 43. Workers, pools and capabilities
- **Read:** §7.5, §9.2–§9.4; prototype lines 674–719.
- **Build:** worker list and page with labels, limits, leases and statistics; drain, resume, delete and token rotation; pool management; one-time token display with a ready-to-run `fractal worker` command; the capabilities page with stale entries and when they were last seen.
- **Done when:** a remote worker can be added using only the UI and a terminal on that machine.

### 44. Transcode profiles
- **Read:** §7.5, §7.8; prototype lines 2809–3192.
- **Build:** the profile list and detail, with create, edit, duplicate, enable and delete for video and audio. Encoder options come from capabilities, and unavailable ones are labelled, not hidden. Warn that edits make existing renditions stale.
- **Done when:** a stale encoder already used by a profile remains selected and visible after saving.

### 45. Libraries and storage
- **Read:** §7.2.2, §7.7–§7.9; prototype lines 801–1131 and 1466–2053, without library sizes.
- **Build:** library create, edit, delete and scan with live progress; storage location list, detail and forms, with capacity bars that show reserved and pending space; path pickers with validation messages.
- **Done when:** choosing a storage path inside a library shows a blocking explanation, and scan progress is live.

### 46. Users, API keys and streams
- **Read:** §2.4, §3.2–§3.7, §5.6; prototype lines 721–780, 2064–2806 and 3812–3888.
- **Build:** user management with roles, overrides, library access and stream limits ("Add user" with an initial password, since the API has no invitations); API keys for oneself, or for a chosen user as an administrator; the live streams table with stop and message.
- **Done when:** a new API key's secret is shown once with a copy button, and a stopped stream disappears live.

### 47. Server settings
- **Read:** §7.1–§7.6; prototype lines 3195–3656.
- **Build:** all twelve tabs with real controls: pickers for profiles, storage, enums and lists, and duration inputs. Save only changed fields, warn about unsaved changes, show errors beside their field, and offer to reload on conflict.
- **Done when:** every writable settings field in the spec can be edited, and saving one tab never overwrites another administrator's change elsewhere.

### 48. Health, export and import
- **Read:** §7.10, §7.11; prototype lines 3659–3809 and 3891–4118.
- **Build:** the health page and top bar indicator, shown only with `SERVER_MANAGE`; export creation, list and download; import from a server path or URL, not by upload (A8), with a required validation step, a readable match report and user mapping before anything is written.
- **Done when:** a full export and import can be done in the UI, and `REPLACE` needs explicit confirmation.

### 49. Subtitle, transcript and marker editors
- **Read:** §6.1–§6.7. There is no prototype for these screens.
- **Build:** on movie and episode pages: subtitle upload, extraction, flags, manual offset with preview, automatic alignment shown as a proposal to accept, reset and generation from a transcript; transcript viewing and queueing; a marker editor on a timeline with confidence and source, and detection for an episode or season.
- **Done when:** a badly timed subtitle can be fixed and checked in the player without leaving the page's workflow, and unsupported embedded streams explain why.

### 50. Account, preferences and notifications
- **Read:** §3.2, §3.5–§3.7, §7.10 (user export).
- **Build:** the account menu; profile and avatar, password, preferences, own sessions and streams, API keys and personal data export; the bell, showing failed jobs, failed scans and offline workers seen during the current browser session, since the API stores no notifications; an About section with version and the attribution TMDB requires.
- **Done when:** every field in `UserPreferences` can be edited or is deliberately omitted with a reason, and revoking another session signs it out.

## Phase 9: Release

### 51. Contract audit
- **Read:** all of the spec, section by section.
- **Build:** a table-driven test that walks all 210 methods in §12 and checks that each route exists, its permission, and that wrong token types are refused; a review of behaviour against §2–§11, fixing deviations; a security pass over filesystem access, uploads, path handling, `sourceUri`, token logging and rate limits.
- **Done when:** the test covers every method and the report lists each deviation found, with its fix or the question it raises.

### 52. End-to-end tests
- **Read:** §13.
- **Build:** a Playwright suite against the real binary with generated media and a fake TMDB: setup, scan, transcode, play, resume, subtitles, stream termination, permissions, and migration to a second server. Add an accessibility check of the main screens, and a load test with 20,000 items and concurrent streams.
- **Done when:** the suite passes in CI three times in a row, and the load test results are recorded.

### 53. Packaging and documentation
- **Build:** a multi-stage container image for amd64 and arm64 with ffmpeg, whisper.cpp and `fpcalc`, running as a non-root user; compose examples for server only and server with a remote GPU worker; a Kubernetes worker example; release builds; a README covering installation, configuration, hardware acceleration, whisper models, reverse proxies, backup and upgrades.
- **Done when:** following only the README on a clean machine leads to a playing video.

---

## Not planned

- Everything in spec §15, and the Android client.
- The four prototype features excluded by A8. Each could be added later as its own task, starting with a spec change.
- `X-Accel-Redirect` and image format negotiation, which the spec makes optional.
