# CLAUDE.md

Fractal is a self-hosted media server. This repo will hold the server and its clients:

- **Backend API server**, written in Go (module `github.com/ringmaster217/fractal`)
- **Angular web frontend**, embedded into the backend server binary
- **Android client**
- Possibly other clients later

`plan.md` breaks the server and web UI into numbered tasks.

Nothing has been released yet. When making changes, so not consider backwards compatibility as a requirement.

## Commands

- `make check`: lint, test and build. CI runs this; run it before finishing.
- `make build` (or just `make`): builds the web app, embeds it and writes `bin/fractal`. Plain `go build ./cmd/fractal` also works, giving a binary with no web UI until the web app has been built once.
- `make test`, `make lint`. `make test` first downloads the DASH schema into `bin/tools` (`make dash-schema`), which the manifest tests validate against with `xmllint`; without it they only log that they did not. The test that runs the real `whisper-cli` skips unless it, `espeak-ng` and `FRACTAL_TEST_MODELS` are there (see `cmd/fractal/transcribe_test.go`).
- `make e2e`: builds, then runs the Playwright suite in `e2e/` against the binary, with generated media and a fake TMDB. It needs ffmpeg, `fpcalc` and Google Chrome, or a Chromium with H.264 and AAC: `FRACTAL_E2E_BROWSER=/usr/bin/chromium make e2e`. `make load` is the load test; record its results in `docs/load-test.md`. `make check` type-checks `e2e/` but runs neither.
- `make dev`: Go server on 127.0.0.1:8080 and Angular dev server on http://localhost:4200, which proxies the API. Data goes in `./.data`. Restart to pick up Go changes.
- `make gen`: regenerate Go (`internal/gen`) and TypeScript (`web/src/gen`) from `proto/`. Commit the output; never edit it, and keep no hand-written files in either directory (generation empties them). `make lint` fails if it is stale, and checks the `.proto` files with `buf lint` and `buf format`.
- One Go test: `go test ./internal/config -run TestName`. Web commands run in `web/` (`npm test`, `npm run format`).

`make release` writes the release archives to `dist/`. `Dockerfile` builds the image (it needs BuildKit) and `deploy/` holds the compose and Kubernetes examples; `README.md` is the user's documentation, so a new setting, flag or requirement belongs there too. CI tags each passing push to `main` with the next patch version and runs `.github/workflows/release.yml` for it; push a `v*` tag by hand, which runs it too, to start a new major or minor version.

## Layout

- `cmd/fractal`: the binary, with subcommands `serve`, `worker`, `service` (Windows and systemd services) and `version`.
- `internal/`: `api`, `config`, `webui`, `store`, `filter`, `auth`, `settings`, `catalog`, `search`, `media`, `operation`, `transfer`, `transcode`, `fsaccess`, `storage`, `worker`, `delivery`, `events`, `update`, `sysservice` and `gen` (generated Go). Section E of `plan.md` describes them; `config` reads the start-up flags.
- `internal/api`: router, `Unary` adapter, middleware and shared helpers (pagination, etags, `requestId` replay); the package comment shows how an endpoint is written. Register endpoints under `/v1` with `Router.Handle`, never `http.ServeMux`. `api.Readiness` serves `/readyz`; add component checks with `Register`. `internal/api/apierr` (errors) and `internal/api/codec` (JSON mapping, update masks) are leaf packages that other packages may import.
- `internal/auth`: users, passwords (Argon2id), access and refresh tokens, sessions, API keys, the sign-in limiter and permission resolution, as `auth.Service`. `api.Authenticated`, `api.Require(perms...)` and `api.RequirePlane` wrap a handler and put the caller in the context, where `auth.FromContext` returns it. Only the methods listed in spec §2.2 take no token. Hash cost in tests: pass cheap `auth.HashParams` (see `internal/api/auth_test.go`).
- `internal/settings`: the Settings singleton (§7.1): defaults, validation, the write-only TMDB key. Other packages read `Service.Current()` and subscribe with `OnChange`; `Current()` and `Change` hold the TMDB key, so never log them. `auth` reads its settings from here. Profiles live in `internal/transcode`, which seeds them on first start.
- `internal/fsaccess`: confined resolution of client paths within the browse roots (§7.9.1), the filesystem methods and path validation. Resolve every client path through it (never `filepath.Clean` or `EvalSymlinks` on client input), and wrap disk calls in `fsaccess.Do` or `Request`, as a dead mount blocks for ever.
- `internal/storage`: storage locations, their marker file and the health monitor.
- `internal/catalog`: libraries, the scanner and the catalog. `Service.RunAutomation` starts the scans nobody asks for (start-up, interval, filesystem watching); those leave files still being written for later. A movie or episode is a row of `items` (one source file) plus its `movies` or `episodes` row. `internal/catalog/tmdb` is the TMDB client, and `catalog.Service.RunMetadata` looks up what a scan found. Watch state is here too: catalog reads fill `user_state` for the `Viewer` they are given, so anything published in an event must be read as `Everything` or have it cleared. `internal/catalog/images` stores pictures and avatars. `internal/media` runs ffprobe; its `mediatest` package generates clips for tests, which skip without ffmpeg.
- `internal/transcode`: profiles, jobs and tasks with their storage placement, workers, pools and capabilities, renditions, trickplay sets and transcripts (it writes the `renditions`, `trickplay_sets` and `transcripts` tables; `catalog` reads them for `PlaybackInfo`). A job's state is derived from its tasks: after changing a task, call `recompute` in the same transaction and publish the collected `changes`. Deleting items goes through `catalog`, which tells the hooks given to `OnDeleting` (also `OnMissing` and `OnFileChanged`); test servers have to register them as `serve.go` does.
- `internal/search`: `:search` and `:searchSuggest` (§4.6), from an index held in memory. Triggers on the catalog tables note what changed in `search_changes` (migration 0022), so a new column or table that search reads needs one.
- `internal/subtitles`: subtitle tracks (§6.1, §6.2): the parsers, encoding detection and WebVTT/SRT writers, uploads, sidecar import and extraction at the end of a scan (`catalog.OnScanned`), and the manifest's text sets. It writes the `subtitle_tracks` table; `catalog` reads it for `PlaybackInfo`. Files are kept as they came under `<data dir>/subtitles`.
- `internal/markers`: markers (§6.7): the methods, those derived from chapters at the end of a scan, and what `MARKER_DETECTION` tasks report (`transcode` calls it through `MarkerStore` as a task completes), including the intros correlated across a season. It writes the `markers` table; `catalog` reads it for `PlaybackInfo`.
- `internal/worker`: the worker runtime behind `fractal worker` and the built-in worker: an `Engine` over an HTTP or in-process `Transport`. A task type runs once it has a `Handler` in `DefaultHandlers`; the worker advertises only those. The whisper.cpp models it may download are pinned by commit, size and SHA-256 in `models_catalog.go`.
- `internal/delivery`: playback sessions and delivery tokens. A media route is `api.deliver(svc, mediaRequest{...}, serve)` registered with `Bare()`: it finds or creates the session and counts the bytes, which are written by `Service.Run` about once a second.
- `internal/update`: self-update of the server and remote workers (§7.12): releases, their Ed25519 signature (`key.go`, `sign/`), swapping the running binary and restarting it. Only clean `vX.Y.Z` builds update, and never in a container (the `Dockerfile` marks its build). The archive layout `make release` writes is what `release.go` unpacks: change them together.
- `internal/sysservice`: `fractal service`: installs the server or worker as a Windows service or a systemd service, and hosts a running Windows one (systemd needs nothing of the program). Files are `_windows.go` or `_linux.go`; vet the former with `GOOS=windows go vet ./...`. The CI `windows` and `service` jobs install both services for real. A Windows service stops through its context, not signals (see `stopSignals`), and restarts by exiting with `exitRestart`.
- `internal/events`: the event hub and WebSocket (§11). A change to a resource with a topic in §11.4 is published with `Hub.Publish` after its transaction commits; a nil hub discards, so tests need none. Services take the hub in their options.
- `internal/store`: SQLite. Schema changes are new goose `migrations/NNNN_name.sql` files (never edit an applied one); column conventions are in the package doc; tests use `store/storetest`.
- `internal/transfer`: export archives and imports (§7.10). Configuration is imported through the owning services, the rest by SQL in one transaction that a validation pass rolls back, so a new column that should travel has to be added to it.
- `internal/operation`: persisted long-running operations (§2.15); later tasks start them with `operation.Start` and a typed metadata message.
- `internal/filter`: each list method declares a `filter.Schema` and pages with `store.Page`. Filter examples in the design doc are collected by `filter/filtertest`: a new one has to be added to its table, and tasks that build a list method compile `filtertest.SpecExamples` against the real schema.
- `proto/fractal/v1`: the API contract. Resource messages also appear in the design doc: change both together.
- `internal/api/methods_test.go` lists every method of §12 with who may call it, and calls each with every kind of credential: a new route has to be added to its table (or to `aliases`).
- `internal/api/contract_test.go` round-trips the design doc's JSON examples through the generated types. Adding, removing or reordering an example means updating its table.
- `e2e/`: `tests/journey.spec.ts` walks spec §13 from setup to a second server in one serial story; `support/` starts the binary and the fake TMDB (`--tmdb-url`, `--tmdb-image-url`); it includes the accessibility check of the main screens, so a new one belongs in its list. Filled buttons and badges with white text use `accent-solid` and `danger-solid`, which have the contrast that `accent` and `danger` lack.
- `web/`: the Angular app; generated TypeScript goes in `web/src/gen`, imported as `@gen/...`. Call the API through `ApiClient` (`src/app/core/api`), which decodes into the generated messages and refreshes tokens; `core/auth` holds the session and the route guards. The rail and panel come from `shell/nav.ts`, which also makes a placeholder route for each entry until its page exists. Design tokens and shared classes (`btn`, `input`, `card`, `table`, `menu`) are in `src/styles.css`, and shared components in `src/app/shared` (the dev-only `/showcase` page shows them all). Live updates come from `core/events.ts`: `Events.watch(topics, {event, resync})`. Lists that scroll use `core/paged-list` with `shared/media-grid` (virtual scrolling), and `pages/library/live.ts` applies catalog and watch-state events to them. Title and person pages are in `pages/detail` (subtitle, transcript and marker editors in `pages/detail/editors`; `Player.tryOut` plays without moving the watch state), jobs in `pages/jobs` (`job-data.ts` keeps jobs and tasks current from events; `TranscodeOptions` is shared by every place that queues work). Workers, pools and capabilities are in `pages/workers`, transcode profiles in `pages/profiles`. Libraries, storage and the other admin pages are in `pages/admin`, one's own account in `pages/account`; the bell's notices (`shell/notices.ts`) come from events and last as long as the page. A new setting needs a control in `pages/admin/settings-fields.ts` (a spec fails without one). Decode what the server sends with `core/api/decode`; a page that reads operations `register`s the generated files of their metadata and response, or decoding the `Any` fails. `player/` holds what is playing: `Player`, a root service that owns the video element and the playback session and so outlives pages, and the component the shell shows it with; dash.js is loaded behind `PLAYER_ENGINE`, which tests replace. Tests stand in for the server with `src/testing/server.ts`, and for the events socket with `src/testing/socket.ts`.
- `internal/webui/dist` is filled by `make build` and is not committed, except `.gitkeep`.

Server configuration is by flag or `FRACTAL_*` environment variable; `fractal serve -h` lists them.

## API design

[docs/media-server-api-design.md](docs/media-server-api-design.md) is the source of truth for the API. It is over 3,000 lines, so search its headings and read the relevant sections rather than the whole file. §12 indexes every method, §14 lists deviations from the Google AIPs and §15 lists what is out of scope for v1.

- Read the relevant sections before implementing or consuming an endpoint. The server and all clients follow the same contract.
- If an implementation needs to differ from the design, or the design is unclear or contradicts itself, raise it rather than silently diverging. Update the doc in the same change as any agreed deviation.

Decisions that are easy to get wrong by habit:

- Resources are identified by a bare `id`, not an AIP-122 `name`.
- No on-demand transcoding. Renditions are pre-transcoded (§1.1.1).
- The server is self-contained: it serves JSON, media bytes and images itself, with no required reverse proxy or external search service.
- Remote workers never share a filesystem with the server. All task input and output goes over HTTP.
- `PUT` is never used (worker output upload is `POST`, §10.5), and no cookies are used for auth.

## Web design

`docs/design/` is a Figma Make prototype of the web UI, built with React and Tailwind. It is a **visual reference only**: the real frontend is Angular, so don't build on this code or copy its React structure.

- `docs/design/src/App.tsx` holds the screens.
- `docs/design/guidelines/Guidelines.md` describes the palette, typography and layout. The accent is `#6366F1`; some leftover blue `rgba(...)` values in `App.tsx` don't match it and are wrong.
- The `CLAUDE.md` and `AGENTS.md` inside that folder are about the Figma Make environment, not this repo.
- `docs/design/src/imports/` has a copy of the API design doc. Use and edit the one in `docs/`.
