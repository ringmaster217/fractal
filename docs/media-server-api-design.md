# Media Server API — Design Specification

**Version:** `v1` (unreleased)
**Style:** Google AIP-conformant, resource-oriented, JSON/HTTP + WebSocket + static byte serving
**Deviation:** AIP-122 (Resource Names) is intentionally waived. Resources are identified by a bare `id` field and addressed by simple identifiers in the URL path.

---

## 1. Design overview

| Domain | Purpose | Mutability |
|---|---|---|
| **Identity** | Users, sessions, API keys, permissions. | Client-managed |
| **Catalog** | Movies, TV shows, seasons, episodes, people. | Mostly server-populated |
| **Engagement** | Watch state, resume points, continue-watching, playback sessions. | Per-user, client-written |
| **Derived media** | Subtitle tracks, transcripts, alignment, chapters, markers, trickplay. | Mixed: scanned, uploaded, generated |
| **Discovery** | Cross-type ranked search and typeahead. | Read-only, derived |
| **Configuration** | Settings, libraries, storage, profiles, filesystem inspection, export/import, health. | Admin-managed |
| **Processing** | Transcode jobs, tasks, workers, pools, leases. | Client-queued, worker-executed |
| **Delivery** | DASH manifests, segments, subtitles, images, trickplay sheets, task I/O. | Read-only bytes |

### 1.1 Core architectural assumptions

**Renditions are pre-transcoded.** The API hands clients a DASH MPD URI and a description of its contents; representation selection is the player's job. There is no on-demand, just-in-time, or session-scoped transcoding anywhere in this API, and §1.1.1 explains why at length, because that single decision is what lets §8–§11 be as simple as they are.

#### 1.1.1 Why there is no on-demand transcoding

Every competing product in this category transcodes on the fly, so its absence needs a real defence rather than a preference.

**It would require a second, incompatible execution plane.** §9 is built for throughput: pull-based leases with a 60-second lifetime, 30-second long-polls, multi-gigabyte source transfers over HTTP (§9.7), retries measured in whole attempts, and workers that may be autoscaled pods in another datacentre. Every one of those choices is wrong for a viewer who pressed play four seconds ago. Just-in-time transcoding needs sub-second dispatch, a process on a machine that already has the bytes, kill-on-seek, and per-session lifecycle — a scheduler, a worker protocol, and a failure model with almost nothing in common with the one already specified. That is not a feature added to §8–§9; it is a parallel system with its own bugs, and the honest cost of it is roughly the size of §8, §9, and §10.5 combined.

**It would break the delivery contract.** §10 serves plain bytes: `immutable` year-long cache headers on segments, correct `ETag`/`Last-Modified`, range requests, and an explicitly optional `X-Accel-Redirect` fast path. All of that holds because a segment is a file that already exists and whose bytes never change under its URL (a re-encode gets a new URL, §10.1). A JIT segment is none of those things — it cannot be `immutable`, its length is unknown until it is produced, a range request against it means either buffering the whole segment or blocking, and no reverse proxy can serve it. Playback failure would move from "the item is not ready yet, here is its queue position" to "the third segment of the fourth representation timed out", which is far harder to explain and far harder to reproduce.

**It makes playback quality a function of instantaneous contention.** Pre-transcoding puts encoding cost in a queue where it is visible, prioritisable, cancellable, retryable, and — critically — where being slow is not a user-facing failure. JIT puts it on the playback path, where a second concurrent viewer degrades the first, a third fails outright, and capacity planning becomes "how many simultaneous 4K HEVC→H.264 sessions can this box sustain" — a question with a different answer for every file in the library. A household server is exactly the deployment least able to absorb that variance.

**The problem it actually solves is better solved once.** JIT exists to bridge a codec or bitrate gap between the source and the client. A pre-transcoded ABR ladder closes the bitrate gap by construction, and the codec gap is closed by encoding a compatible rung once instead of re-deriving it on every play. The pathological case for pre-transcoding — a file watched exactly once, on one device, that needs one rung — is the case where JIT wins, and it wins by an amount that does not pay for a second execution plane.

**Durable artifacts are debuggable.** A rendition can be listed, checksummed, played back locally, deleted, and re-produced deterministically from a `ProfileSpec` snapshot (§7.8). A JIT stream leaves nothing behind but a log line.

**The costs are real and accepted:**

- A newly added file is not instantly playable. `PlaybackInfo.state = NOT_TRANSCODED` with a queued job, a `priority` bump, and live progress on the event socket (§11) is the entire mitigation, and it is a *legible* wait rather than a stall mid-playback.
- Storage grows with the ladder. Storage is cheap relative to a GPU sized for peak concurrent viewers, and `skip_if_source_smaller` plus a modest rung count bounds it.
- A client with an unusual codec requirement has to wait for a rung rather than getting one synthesised.

**If it were ever reconsidered**, the seams are identified: it would attach to `PlaybackSession` (§5.6) as a session-scoped ephemeral rendition, need a new worker class colocated with storage, and require §10 to distinguish immutable from generated segments. It is listed in §15 as deliberately out of scope, not as an oversight.

**The server is entirely self-contained.** The same process that serves JSON serves `.mpd` manifests, `.m4s` segments, WebVTT subtitles, and cached image bytes, with full range, conditional-request, and caching semantics. A reverse proxy with `X-Accel-Redirect` is a permitted optimisation, never a requirement.

**Work is executed by workers, which may not be the server.** The API server owns the queue, the state machine, and the scheduling policy; workers pull leases and do the encoding. Remote workers never share a filesystem with the server — every byte in and out crosses the HTTP task-I/O boundary (§10.5) — so a worker can run on any machine or cluster with no volume in common with the server at all. The built-in in-process worker is the one exception, since sharing the server's own disk is not "coordination" with a separate system; it still registers and leases through the same interface as a remote one.

**Manifests are generated on read.** This is what makes partial transcodes playable, and it also makes subtitle offsets applicable without rewriting stored files.

### 1.2 Resource hierarchy

```
/v1/serverInfo                                (singleton, unauthenticated)
/v1/settings                                  (singleton)
/v1/transcodeCapabilities                     (singleton, derived)
/v1/health                                    (singleton, derived)
/v1:search                                    (virtual — custom methods only)

/v1/users/{user}
/v1/users/{user}/sessions/{session}
/v1/users/{user}/apiKeys/{apiKey}
/v1/users/{user}/watchStates/{item}
/v1/users/{user}/continueWatching             (read-only, derived)

/v1/playbackSessions/{playbackSession}

/v1/libraries/{library}
/v1/storageLocations/{storageLocation}
/v1/transcodeProfiles/{transcodeProfile}
/v1/filesystem                                (virtual — custom methods only)
/v1/exports/{export}
/v1/imports/{import}

/v1/movies/{movie}
/v1/movies/{movie}/subtitles/{subtitle}
/v1/movies/{movie}/markers/{marker}
/v1/movies/{movie}/transcript                 (singleton)
/v1/movies/{movie}/trickplay                  (singleton, derived)
/v1/tvShows/{tvShow}
/v1/tvShows/{tvShow}/seasons/{season}
/v1/tvShows/{tvShow}/seasons/{season}/episodes/{episode}
/v1/episodes/{episode}/subtitles/{subtitle}
/v1/episodes/{episode}/markers/{marker}
/v1/episodes/{episode}/transcript             (singleton)
/v1/episodes/{episode}/trickplay              (singleton, derived)
/v1/people/{person}

/v1/transcodeJobs/{transcodeJob}
/v1/transcodeJobs/{transcodeJob}/tasks/{task}

/v1/workerPools/{workerPool}
/v1/workers/{worker}
/v1/workers/{worker}/leases/{lease}

/v1/operations/{operation}
/v1/events                                    (virtual — WebSocket + ticket issuance)
```

Delivery paths (non-JSON, §10):

```
/v1/movies/{movie}/dash/manifest.mpd
/v1/movies/{movie}/dash/{path=**}
/v1/movies/{movie}/dash/subtitles/{subtitle}.vtt
/v1/movies/{movie}/subtitles/{subtitle}/content
/v1/movies/{movie}/transcript/content
/v1/movies/{movie}/trickplay/{width}/index.json
/v1/movies/{movie}/trickplay/{width}/{sheet}.jpg
/v1/episodes/{episode}/…                      (identical set)
/v1/images/{image}
/v1/exports/{export}/content
/v1/transcodeJobs/{job}/tasks/{task}/input
/v1/transcodeJobs/{job}/tasks/{task}/output/{path=**}
/v1/transcodeJobs/{job}/tasks/{task}/log
```

Unversioned paths, deliberately outside `/v1` because orchestrators are configured with a literal string and should never have to track an API version (§7.11):

```
/healthz                                      (liveness, unauthenticated)
/readyz                                       (readiness, unauthenticated)
```

### 1.3 Identifier scheme (AIP-122 waiver)

Every resource carries `id` instead of `name`.

- **Opaque, type-prefixed, server-assigned:** movies (`m_`), shows (`tv_`), episodes (`ep_`), people (`p_`), jobs (`j_`), tasks (`t_`), storage locations (`sl_`), users (`u_`), sessions (`s_`), API keys (`ak_`), subtitles (`sub_`), markers (`mk_`), workers (`w_`), leases (`l_`), operations (`op_`), playback sessions (`ps_`), exports (`ex_`), imports (`im_`).
- **Seasons:** the ID is the season number as a decimal string (`"0"` for specials).
- **Images:** content-addressed hash of the bytes (`img_9f2a7c1e`), so identical images dedupe globally and every image URI is permanently cacheable.
- **Watch states:** the ID *is* the watched item's ID (`m_7f3kq9`, `ep_2b91xc`). Deriving it removes an entire lookup from the hot path — a client that knows the item knows its watch-state address. A show's ID (`tv_bb01`) is also accepted, to hold its `favorite` flag and nothing else (§5.3).
- **Transcripts:** singleton per item, no ID.
- **Client-assignable via `?id=`:** libraries, storage locations, transcode profiles, worker pools, persistent workers. Makes configuration reproducible from a file. For a storage location `?id=` is optional: without it the server assigns an `sl_` ID.

IDs match `^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$` and are immutable. `me` is reserved in `users`; `-` is the AIP-159 wildcard everywhere. `trickplay`, `transcript`, and `subtitles` are reserved in `transcodeProfiles`, because a profile ID names a directory and a delivery path beside them (§10.1). So is any profile ID ending in `-a` and digits, such as `aac-a1`: audio is stored in `{profile}-a{streamIndex}/`, where it would share a directory with stream 1 of `aac`. Both rules ignore case, and no two profile IDs may differ only in case (`HD` beside `hd` is `ALREADY_EXISTS`), because directories collide on a case-insensitive filesystem. Lookups of a profile still match its ID exactly.

**Convenience alias.** `GET /v1/episodes/{episode}` and all `/v1/episodes/{episode}/…` sub-paths mirror the canonical hierarchical path. Writes to episode *fields* go through the canonical path; sub-collections (`subtitles`, `transcript`, `dash`) are addressed **only** through the flat form, because a 3-segment parent prefix on a media-delivery URL is unworkable.

---

## 2. Common conventions

### 2.1 Standard methods (AIP-131 → 136)

| Operation | HTTP |
|---|---|
| Get | `GET /v1/{collection}/{id}` |
| List | `GET /v1/{collection}` |
| Create | `POST /v1/{collection}` |
| Update | `PATCH /v1/{collection}/{id}?updateMask=…` |
| Delete | `DELETE /v1/{collection}/{id}` |
| Custom | `POST /v1/{collection}/{id}:verb` |

`PUT` is never used. Update without `updateMask` returns `INVALID_ARGUMENT`. Custom methods use `POST` except where genuinely safe and side-effect-free (§7.9 filesystem reads), where `GET` is used as AIP-136 permits.

`updateMask=*` is rejected: an update names the fields it changes. A body field or query parameter that the method does not define is `INVALID_ARGUMENT`, so a misspelled `validateOnly` cannot turn a dry run into a real call. An `id` in a request body that disagrees with the path is ignored.

An `updateMask` path that names an output-only field, `etag` or the resource's `id` is ignored. A path that names an immutable field is `INVALID_ARGUMENT` if the value differs from the current one.

### 2.2 Authentication

```
Authorization: Bearer <token>
```

| Token | Lifetime | Issued by | Accepted on |
|---|---|---|---|
| **Access token** | 1h | `auth:signIn`, `auth:refresh` | All user-plane JSON endpoints |
| **API key** | Until revoked | `users/{user}/apiKeys.create` | All user-plane JSON endpoints |
| **Delivery token** | 8h, one item | `:createPlaybackSession` | §10 media endpoints for that item only |
| **Worker token** | 1h, rotating | `workers:register`, `:heartbeat` | §9 worker-plane endpoints for that worker only |
| **Enrollment / registration token** | Until rotated | Pool or persistent-worker creation | `workers:register` only |

Refresh tokens are opaque and rotating, exchanged only at `auth:refresh`; they are never accepted as a bearer.

Unauthenticated, exhaustively: `GET /v1/serverInfo`, `POST /v1/auth:signIn`, `POST /v1/auth:refresh`, `POST /v1/auth:setup`, `POST /v1/workers:register` (which carries its own enrollment credential in the body), `GET /healthz`, `GET /readyz` (§7.11), and `GET /v1/images/{image}` while `image_cache.allow_anonymous_images` is on, which is the default (§10.4).

No cookies anywhere, so no CSRF surface.

**Token planes are disjoint.** A worker token on a user-plane endpoint returns `PERMISSION_DENIED`, and so does a delivery token on anything but its item. This is deliberate: the worker plane is the least-trusted credential in the system — it lives in a Kubernetes secret, is handed to autoscaled pods, and must not be usable to read the catalog, enumerate users, or queue work.

### 2.3 Credential passing where headers are unavailable

Browser `WebSocket` constructors and media players (`<video src>`, Chromecast, ExoPlayer, TV apps) cannot set headers. Both use a short-lived, single-purpose, narrowly scoped secondary credential obtained over an authenticated call:

| Case | Method | Credential | Scope |
|---|---|---|---|
| WebSocket | `POST /v1/events:createTicket` | Single-use ticket, 60s, consumed at upgrade | The issuing user's event stream |
| Media | `POST /v1/movies/{movie}:createPlaybackSession` | Delivery token, 8h | One item's manifest, segments, and subtitles, read-only |

Clients that can set headers ignore both. Detail in §10.2 and §11.2.

### 2.4 Authorization

| Permission | Grants |
|---|---|
| `LIBRARY_READ` | Browse catalog and libraries, search, play media, read subtitles, transcripts, markers, and trickplay — visible libraries only |
| `TRANSCODE_MANAGE` | Queue, cancel, retry, reprioritise jobs; read jobs, tasks, task logs, transcode profiles, and capabilities |
| `MEDIA_DELETE` | Delete catalog entries and renditions |
| `METADATA_EDIT` | Edit titles and people, set artwork, refresh metadata, upload and align subtitles, edit markers |
| `SERVER_MANAGE` | All other configuration: settings and storage (reading included), library and profile changes, scans, image cache, filesystem, users, workers, pools |

| `SERVER_MANAGE` also grants | Reading and terminating any user's playback sessions; export, import, and health detail |

Several method tables below have no permission column. They follow this one:

| Methods | Permission |
|---|---|
| Get and list of libraries, movies, shows, seasons, episodes, and people; person credits; batch get; search and suggest (§4, §7.7) | `LIBRARY_READ`, limited to visible libraries |
| Get transcript and transcript content; get trickplay (§6.3, §6.8) | `LIBRARY_READ` |
| Catalog and person updates, `:setImage`, `:refreshMetadata` (§4) | `METADATA_EDIT` |
| Delete of a movie, show, or episode; `:deleteRenditions` (§4) | `MEDIA_DELETE` |
| Delete of a transcript or of trickplay (§6.3, §6.8) | `MEDIA_DELETE` |
| All job and task methods, including `:transcode`, `:transcribe`, and `:generateTrickplay` (§8, §4.4) | `TRANSCODE_MANAGE` |
| Get and list transcode profiles; `GET /v1/transcodeCapabilities` (§7.5, §7.8) | `TRANSCODE_MANAGE` |
| Create, update, and delete of transcode profiles and libraries; `:scan` (§7.7, §7.8) | `SERVER_MANAGE` |
| Settings and storage locations, reading included; image cache methods (§4.2, §7.1, §7.8); software updates (§7.12) | `SERVER_MANAGE` |
| Worker pool and administrative worker methods (§9.2, §9.4); `:drain` is also open to the worker itself | `SERVER_MANAGE` |
| Get, list, cancel and delete of operations (§2.15) | Any signed-in user, for operations they started; `SERVER_MANAGE` for all, including those the server started itself. Another's operation is `NOT_FOUND` |

Watch state is always self-scoped: a user reads and writes their own with no permission beyond `LIBRARY_READ` (§5.3), and another user's requires `SERVER_MANAGE` as well. The same rule governs playback sessions (§5.6) — a user always sees and can terminate their own streams, which is the "I left it playing in the bedroom" case, and seeing anyone else's is `SERVER_MANAGE`. Exporting one's own data (`users/{user}:exportData`) is likewise self-scoped; a full-server export is `SERVER_MANAGE`.

Failures return `PERMISSION_DENIED` (403), except where revealing existence would itself leak — libraries the caller cannot access, and the catalog items in them, are absent from lists and return `NOT_FOUND` (404).

### 2.5 Pagination (AIP-158)

`pageSize` (default 50, max 1000, clamped) and `pageToken`; `nextPageToken` and optional `totalSize`.

A negative `pageSize` is `INVALID_ARGUMENT`. A page token works only with the path and query parameters it was issued for, and is otherwise `INVALID_ARGUMENT`; `pageSize`, `fields`, `view` and `includeUserState` may change from one page to the next.

### 2.6 Filtering (AIP-160)

`=`, `!=`, `<`, `<=`, `>`, `>=`, `:` (HAS), `AND`, `OR`, `NOT`, grouping.

```
GET /v1/movies?filter=releaseDate >= "2020-01-01" AND genres:"Science Fiction"
GET /v1/movies?filter=userState.played = false
GET /v1/transcodeJobs?filter=state = RUNNING OR state = QUEUED
GET /v1/transcodeJobs/-/tasks?filter=type = TRANSCRIPTION AND state = FAILED
GET /v1/workers?filter=state = IDLE AND capabilities.accelerators.backend = NVENC
```

Each list method has its own filterable fields, and any other name is `INVALID_ARGUMENT`. Fields are named as in JSON; their proto names work too.

- **Precedence** is AIP-160's: `OR` binds tighter than `AND`, so `a AND b OR c` means `a AND (b OR c)`.
- **Not supported**, and `INVALID_ARGUMENT`: an implicit `AND`, a value without a field, negation with `-`, functions, and presence tests such as `x:*`. A `*` inside a value is an ordinary character.
- **Values** are bare or quoted with `"` or `'`, with the escapes `\\`, `\"` and `\'`. Timestamps are RFC 3339 and have to be quoted, dates are `YYYY-MM-DD`, durations are like `90s`, and enums are written by name.
- **`=` and `!=`** match exactly, case included.
- **`:`** ignores case. On a string it matches a substring; on a list it matches a whole element, so `genres:"drama"` finds `Drama`. It is not accepted on a number, boolean, timestamp, date, duration or enum that is not inside a list.
- **Ordering comparisons** (`<`, `<=`, `>`, `>=`) are not accepted on booleans and enums.
- **Lists.** A list itself (`genres`) takes only `:`. A field reached through one (`cast.personId`) holds if any element matches, and with `!=` if no element does. Each comparison is separate, so two of them may be satisfied by different elements.
- **Unset values.** An unset timestamp, date or duration matches `!=` and `NOT`, and no other comparison. Other unset fields compare as their default value (empty string, `0`, `false`).
- **Limits:** 8192 bytes, 100 comparisons and 32 levels of parentheses.

### 2.7 Ordering

`orderBy`, comma-separated, optional ` desc`. Defaults: catalog by `sort_title` / `season_number` / `episode_number`; jobs by `priority desc, create_time asc` (the dispatch order, which the pins and held sources of §9.6.2 take precedence over); watch states by `last_played_time desc`.

`asc` is accepted too. A field the method cannot sort by, or one named twice, is `INVALID_ARGUMENT`. Ties are broken by ID, ascending. Unset values sort first ascending and last descending. Rows inserted while a client pages through a list never cause other rows to be repeated or missed; a row whose sort value changes between pages may be.

### 2.8 Reading across collections (AIP-159)

```
GET /v1/tvShows/{tvShow}/seasons/-/episodes
GET /v1/tvShows/-/seasons/-/episodes
GET /v1/transcodeJobs/-/tasks?filter=state = RUNNING
GET /v1/workers/-/leases
```

### 2.9 Partial responses and views (AIP-157)

`fields` selects a response subset: a comma-separated list of dotted paths into the response, which also reach through repeated fields (`movies.title`). Catalog resources also support `view`:

| View | Contents |
|---|---|
| `BASIC` (default for List) | Excludes `cast`, `crew`, `guest_stars`, `images.alternates`, `subtitles`, `source.chapters` |
| `FULL` (default for Get) | Everything |

Catalog reads additionally accept `includeUserState` (default `true`), which populates the caller's `user_state` (§5.4). Setting it to `false` is meaningfully cheaper for admin tooling and cache-warming paths that do not care.

### 2.10 Timestamps, durations, quantities (AIP-141, AIP-142)

Timestamps are RFC 3339 UTC ending in `_time`. Calendar dates use `google.type.Date`. Durations are `google.protobuf.Duration` (`"7245s"`, and negative values like `"-2.500s"` are legal — subtitle offsets depend on it). Quantities carry units: `bitrate_bps`, `size_bytes`, `sample_rate_hz`.

### 2.11 States (AIP-216)

Output-only `State` enums, zero value `STATE_UNSPECIFIED`, terminal values past-tense. Never directly writable.

### 2.12 Concurrency control (AIP-154)

`etag` on `Settings`, `User`, `Library`, `StorageLocation`, `TranscodeProfile`, `WorkerPool`, `Worker`, `SubtitleTrack`, and all catalog resources. Stale etag → `ABORTED`.

Sending `etag` is optional: without one the write is not checked. A `PATCH` sends it in the resource and a `DELETE` as `?etag=`; the server reads it there although the blocks mark it output only.

Deliberately **absent** on `TranscodeJob`, `TranscodeTask`, `TaskLease`, `WatchState`, and `Operation`. For jobs and tasks, server-driven churn invalidates any client etag within seconds. For `WatchState` the omission is a positive design choice: last-write-wins is the correct semantic for playback position, and an etag would surface spurious conflicts when the same user pauses on their phone while a TV is still reporting progress. §5.3 covers how those conflicts are actually resolved.

### 2.13 Idempotency (AIP-155)

`request_id` (a UUID of any version) on `transcodeJobs.create`, `transcodeJobs.batchCreate`, all `:transcode` fan-outs, `users.create`, and `workers:register`. A repeat within 12 hours returns the original result.

A `request_id` is remembered per caller. Reusing one for a different request to the same method is `INVALID_ARGUMENT`. A `validate_only` call is not recorded, and neither is a failed one, so repeating either runs it again.

### 2.14 Validation-only requests (AIP-163)

`validate_only=true` on configuration and processing mutations returns what *would* be created without persisting.

### 2.15 Long-running operations (AIP-151)

| Pattern | Used for |
|---|---|
| `Operation` | Library scans, metadata refreshes, image cache warming, subtitle extraction, subtitle alignment, export, import |
| **Job resources** (`TranscodeJob`) | Transcoding and transcription |

`Operation` is shaped as `google.longrunning.Operation`, with `id` in place of `name`.

```proto
// Shaped as google.longrunning.Operation, with `id` in place of `name` (§2.15).
message Operation {
  string id = 1; // op_
  google.protobuf.Any metadata = 2; // one of the *Metadata messages
  bool done = 3;
  oneof result {
    google.rpc.Status error = 4;
    google.protobuf.Any response = 5; // set when done without error
  }
}
```

The dividing line: work users list, filter, prioritise, retry, and audit long after it finishes is a resource; ephemeral fire-and-forget work is an `Operation`. Whisper transcription is expensive, queued, worker-executed, and retryable, so it is a task inside a job (§8.3). Subtitle alignment is a seconds-long computation over an already-produced transcript, so it is an `Operation`.

**Operation methods and lifecycle.**

- **Visibility.** As in §2.4: a caller gets, lists, cancels and deletes the operations they started, and `SERVER_MANAGE` all of them, including those the server started itself (a scheduled scan has no user). Another's operation is `NOT_FOUND`. An API key acts as its user. When a user is deleted their operations remain, visible to `SERVER_MANAGE`.
- **Listing.** `ListOperations` returns the newest first and sets `totalSize`. Its only filterable field is `done`, and it has no `orderBy`.
- **Running.** At most 4 operations run at once. The rest wait in the order they were started, with `done: false` and their initial metadata. While one runs, its metadata is updated at most once a second.
- **Cancelling.** `CancelOperation` is best effort. An operation that stops ends with `error.code` 1 (`CANCELLED`); one that finishes first keeps its result. A queued operation ends at once without running. Cancelling a finished operation does nothing.
- **Deleting.** `DeleteOperation` removes a finished operation. On an unfinished one it is `FAILED_PRECONDITION` (violation type `OPERATION_NOT_DONE`): cancel it first. It never cancels.
- **Restarts.** Operations are not resumed. One that is unfinished when the server stops, gracefully or not, ends with `error.code` 10 (`ABORTED`) and a message saying to start it again, as below.
- **Retention.** Finished operations are deleted 7 days after they finish. An operation ID kept elsewhere, such as `Library.last_scan_operation_id`, may then be `NOT_FOUND`.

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

### 2.16 Errors (AIP-193)

```json
{
  "error": {
    "code": 400,
    "message": "Automatic alignment requires a completed transcript for this item.",
    "status": "FAILED_PRECONDITION",
    "details": [
      { "@type": "type.googleapis.com/google.rpc.PreconditionFailure",
        "violations": [ { "type": "TRANSCRIPT_MISSING", "subject": "ep_2b91xc",
                          "description": "Queue a transcription task first." } ] }
    ]
  }
}
```

| Condition | Status | HTTP |
|---|---|---|
| Missing, malformed, or expired token | `UNAUTHENTICATED` | 401 |
| `auth:setup` once setup is complete | `FAILED_PRECONDITION` | 400 |
| Valid token, wrong plane or insufficient permission | `PERMISSION_DENIED` | 403 |
| Unknown ID, or hidden by library ACL | `NOT_FOUND` | 404 |
| Malformed filter, missing `updateMask` | `INVALID_ARGUMENT` | 400 |
| Aligning without a completed transcript | `FAILED_PRECONDITION` | 400 |
| Uploading an image-based or unrecognised subtitle format | `INVALID_ARGUMENT` | 400 |
| Registering a persistent worker whose token is already live | `ALREADY_EXISTS` | 409 |
| Pool at `max_workers` | `RESOURCE_EXHAUSTED` | 429 |
| Extending or completing an expired lease | `ABORTED` | 409 |
| Stale `etag` | `ABORTED` | 409 |
| Concurrent-stream limit reached at `:createPlaybackSession` | `RESOURCE_EXHAUSTED` | 429 |
| Delivery with a token whose session was terminated or expired | `UNAUTHENTICATED` | 401 |
| Empty or whitespace-only search query, or `orderBy` on `:search` | `INVALID_ARGUMENT` | 400 |
| Marker whose `end_time` precedes `start_time`, or exceeds the item runtime | `INVALID_ARGUMENT` | 400 |
| Import archive from an incompatible major API version | `FAILED_PRECONDITION` | 400 |
| Path outside configured browse roots | `PERMISSION_DENIED` | 403 |
| Explicit `storageLocationId` that is disabled or not `state = OK` | `FAILED_PRECONDITION` | 400 |
| No enabled, `state = OK` storage location exists at all | `FAILED_PRECONDITION` | 400 |
| Every eligible storage location has `effective_available_bytes ≤ 0` | `RESOURCE_EXHAUSTED` | 429 |
| Method not supported on an existing path | `UNIMPLEMENTED` | 405 |
| Request body over the size limit (1 MiB unless the method allows more) | `INVALID_ARGUMENT` | 413 |
| `/v1` request while the server is starting (migrating its database or recovering operations) | `UNAVAILABLE` | 503 |

Errors carry no `google.rpc.ErrorInfo` detail.

§10 delivery endpoints return bare HTTP statuses with empty bodies — media players and `<img>` tags cannot parse the JSON envelope.

### 2.17 JSON mapping (AIP-127)

Proto names are `snake_case`; JSON is `lowerCamelCase`. Enums are strings, `int64` is a string, `Duration` is `"7245s"`. The `Content-Type` of a JSON request body is not checked.

The full contract is in `proto/fractal/v1/`. The `proto` blocks here show the resources and match those files; request and response messages for the methods are defined only there.

---

## 3. Identity and authentication

### 3.1 ServerInfo (singleton, unauthenticated)

```proto
message ServerInfo {
  string server_name    = 1;   // "" until setup completes
  string version        = 2;   // implementation version, e.g. "0.41.2". Display only.
  string api_version    = 3;   // the URL prefix served: "v1"
  bool   setup_required = 4;   // true iff zero users exist
  repeated AuthMethod supported_auth_methods = 5;
  string server_id      = 6;
}

// How a client may authenticate (§3.1). OIDC and LDAP would be added here (§15).
enum AuthMethod {
  AUTH_METHOD_UNSPECIFIED = 0;
  PASSWORD = 1;
  API_KEY = 2; // listed while AuthSettings.allow_api_keys is on
}
```

`GET /v1/serverInfo` is unauthenticated so a client can identify the server before, or without, signing in.

### 3.2 User

```proto
message User {
  string id           = 1 [(google.api.field_behavior) = IDENTIFIER];
  string username     = 2 [(google.api.field_behavior) = REQUIRED];
  string display_name = 3;
  string email        = 4;
  string password     = 5 [(google.api.field_behavior) = INPUT_ONLY];

  Role role = 6;
  repeated Permission permissions = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated string permission_overrides = 8;   // "+METADATA_EDIT", "-TRANSCODE_MANAGE"
  repeated string library_ids = 9;            // empty = all libraries

  bool  enabled = 10;
  Image avatar  = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  UserPreferences preferences = 12;

  google.protobuf.Timestamp last_sign_in_time     = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp password_update_time  = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 active_session_count = 15 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Overrides Settings.playback.max_concurrent_streams_per_user.
  // 0 = inherit the server default; -1 = unlimited for this user.
  int32 max_concurrent_streams = 19;

  google.protobuf.Timestamp create_time = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message UserPreferences {
  string interface_language = 1;              // BCP-47
  string preferred_audio_language    = 2;
  string preferred_subtitle_language = 3;
  bool   subtitles_enabled_by_default = 4;
  bool   prefer_hearing_impaired_subtitles = 5;
  bool   prefer_forced_subtitles = 6;
  int64  max_streaming_bitrate_bps = 7;       // client hint; 0 = unlimited

  // Playback/resume behaviour (§5.2)
  int32 resume_threshold_percent = 8;         // below this, no resume point is kept (default 2)
  int32 played_threshold_percent = 9;         // at/above this, auto-mark played (default 90)
  bool  auto_play_next_episode  = 10;
}
```

### 3.3 Roles and permissions

```proto
enum Role { ROLE_UNSPECIFIED = 0; OWNER = 1; ADMIN = 2; MEMBER = 3; GUEST = 4; }
enum Permission {
  PERMISSION_UNSPECIFIED = 0;
  LIBRARY_READ = 1; TRANSCODE_MANAGE = 2; MEDIA_DELETE = 3;
  METADATA_EDIT = 4; SERVER_MANAGE = 5;
}
```

| Role | Defaults |
|---|---|
| `OWNER` | All, non-removable; exactly one; cannot be demoted or deleted |
| `ADMIN` | All |
| `MEMBER` | `LIBRARY_READ`, `TRANSCODE_MANAGE` |
| `GUEST` | `LIBRARY_READ` |

The resolved set is returned in the output-only `permissions` field so clients never reimplement resolution to decide which controls to render.

### 3.4 Authentication methods

| Method | HTTP | Auth |
|---|---|---|
| `Setup` | `POST /v1/auth:setup` | None, only while `setup_required` |
| `SignIn` | `POST /v1/auth:signIn` | None |
| `Refresh` | `POST /v1/auth:refresh` | Refresh token in body |
| `SignOut` | `POST /v1/auth:signOut` | Bearer |
| `SignOutAll` | `POST /v1/auth:signOutAll` | Bearer |

```json
POST /v1/auth:signIn
{ "username": "aaron", "password": "…", "deviceName": "Living Room TV", "deviceId": "chromecast-8f1a" }
```

```json
{
  "tokenType": "Bearer",
  "accessToken": "eyJhbGciOiJIUzI1NiIs…",
  "expiresIn": "3600s",
  "refreshToken": "rt_9f2a7c1e8b…",
  "refreshTokenExpiresIn": "2592000s",
  "sessionId": "s_k91xa2",
  "user": { "id": "u_k91xa2", "username": "aaron", "role": "OWNER", "permissions": ["…"] }
}
```

Refresh rotates; presenting an already-rotated refresh token revokes the whole session family as a compromise indicator. Sign-in is rate limited per username and per source address with a generic failure message that does not distinguish unknown user from wrong password. Password change invalidates outstanding access tokens via a `password_update_time` claim check.

Details the paragraph above leaves open:

- `Setup` after any user exists returns `FAILED_PRECONDITION`, whatever the body holds. Of several simultaneous calls exactly one succeeds. It creates the `OWNER`, signs them in and returns a `SignInResponse`.
- A failed `SignIn` is `UNAUTHENTICATED` with one message for an unknown username, a wrong password and a disabled user. A username is locked out after `max_failed_sign_in_attempts` failures, and a source address after four times as many, across usernames (§7.6). Until `sign_in_lockout_duration` has passed since the failure that set the lock, `SignIn` returns **that same error**, even for the correct password and even for a username that does not exist, so a lockout cannot be told from a wrong password and reveals nothing about which usernames exist. Attempts that are refused do not extend the lock.
- Each `Refresh` extends the session to `refresh_token_lifetime` from now. The old refresh token stops working at once.
- A password change revokes every session of the user except the one that made it, and the kept session's access token must be refreshed. An administrator resetting another user's password revokes all of them.
- `SignOut` with an API key, which has no session, returns `FAILED_PRECONDITION`.
- An access token is checked against the database on every request, so signing out, disabling the user and changing the password or role take effect at once.

### 3.5 Session, 3.6 ApiKey

`Session` is one refresh-token family, carrying `device_name`, `device_id`, `ip_address`, `user_agent`, `is_current`, `last_active_time`, `expire_time`. `DELETE /v1/users/{user}/sessions/{session}` revokes it immediately.

`ApiKey` returns its `secret` exactly once at creation, exposes a `prefix` for identification, and intersects its permissions with the owning user's live set on every request, so demoting a user immediately narrows their keys.

Details the paragraph above leaves open:

- The secret begins `frk_`, followed by 43 URL-safe characters, and `prefix` is its first 12. Only a SHA-256 hash of the secret is stored.
- An empty `permissions` list means everything the owner holds now. A key may be created only with permissions its creator holds, and a key can create keys only within its own list: asking for none passes that list on, and asking for some must stay inside it.
- A key is refused (`UNAUTHENTICATED`) once deleted or expired, while its user is disabled, and while `AuthSettings.allow_api_keys` is off. With `allow_api_keys` off, `CreateApiKey` is `FAILED_PRECONDITION`, and keys can still be listed and deleted. A password change does not revoke keys.
- Self-scoped methods need no permission, so any key, even one limited to `LIBRARY_READ`, can edit its user's profile and revoke that user's sessions and other keys. A key is as trusted as its user for account management, and its list limits only what needs a permission.
- `last_used_time` is written at most once a minute, and best effort.

```proto
// One refresh-token family (§3.5).
message Session {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER]; // s_
  string user_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  string device_name = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  string device_id = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  string ip_address = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  string user_agent = 6 [(google.api.field_behavior) = OUTPUT_ONLY];
  bool is_current = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_active_time = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp expire_time = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
}

// A long-lived user-plane credential (§3.6).
message ApiKey {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER]; // ak_
  string user_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  string display_name = 3 [(google.api.field_behavior) = REQUIRED];
  // Empty = all of the owner's. Effective permissions are always these
  // intersected with the owner's current set.
  repeated Permission permissions = 4 [(google.api.field_behavior) = IMMUTABLE];
  // Returned by CreateApiKey only.
  string secret = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  string prefix = 6 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp expire_time = 7 [(google.api.field_behavior) = IMMUTABLE]; // absent = never
  google.protobuf.Timestamp last_used_time = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

### 3.7 User methods

| Method | HTTP | Permission |
|---|---|---|
| `CreateUser` | `POST /v1/users` | `SERVER_MANAGE` |
| `GetUser` | `GET /v1/users/{user}` | Self, or `SERVER_MANAGE` |
| `GetCurrentUser` | `GET /v1/users/me` | Any authenticated |
| `ListUsers` | `GET /v1/users` | `SERVER_MANAGE` |
| `UpdateUser` | `PATCH /v1/users/{user}` | Self (limited fields), or `SERVER_MANAGE` |
| `DeleteUser` | `DELETE /v1/users/{user}` | `SERVER_MANAGE` |
| `ChangePassword` | `POST /v1/users/{user}:changePassword` | Self, or `SERVER_MANAGE` |
| `SetUserAvatar` | `POST /v1/users/{user}:setAvatar` | Self, or `SERVER_MANAGE` |

Session and API key methods:

| Method | HTTP | Permission |
|---|---|---|
| `ListSessions`, `GetSession`, `DeleteSession` | `/v1/users/{user}/sessions[/{session}]` | Self, or `SERVER_MANAGE` |
| `CreateApiKey` | `POST /v1/users/{user}/apiKeys` | Self only |
| `ListApiKeys`, `GetApiKey`, `DeleteApiKey` | `/v1/users/{user}/apiKeys[/{apiKey}]` | Self, or `SERVER_MANAGE` |

- `me` resolves to the caller in every `/v1/users/{user}` path. A caller who lacks the permission gets `PERMISSION_DENIED` whether or not the user exists.
- Self-service update accepts only `display_name`, `email` and `preferences`; any other path is `PERMISSION_DENIED`, and whether the caller is the target makes no difference to that. `password` is never updated here, only with `:changePassword`.
- The `OWNER` cannot be demoted, disabled or deleted (`FAILED_PRECONDITION`, by anyone, the owner included). The `OWNER`'s `permission_overrides` and `library_ids` stay empty. `OWNER` cannot be assigned to anyone (`INVALID_ARGUMENT`). Only the `OWNER` changes the `OWNER`'s password.
- `CreateUser` always creates an enabled user, whatever `enabled` says, and an unspecified role is `MEMBER`. A `preferences` message is stored the same way by create and update: `played_threshold_percent` 0 becomes 90.
- `ChangePassword` on one's own account requires `current_password`, whose failures count toward the sign-in limits of §3.4 and are reported as `INVALID_ARGUMENT` (a lockout looks like a wrong password). It keeps the caller's session and revokes the others. An administrator resetting another user's password revokes all of that user's sessions.
- `ListSessions` lists live sessions only, newest first, with `is_current` set on the caller's own; an expired session is `NOT_FOUND`. Deleting your own current session is a sign-out. `ListApiKeys` lists a user's keys newest first, expired ones included.
- Disabling a user revokes nothing: every credential of a disabled user is refused until the user is enabled again.

---

## 4. Catalog

### 4.1 Shared source and playback messages

```proto
message MediaSource {
  string library_id = 1 [(google.api.field_behavior) = OUTPUT_ONLY];
  string file_path  = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  size_bytes = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  string container  = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Duration duration = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  VideoStream video = 6 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated AudioStream    audio     = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated SubtitleStream subtitles = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated Chapter chapters = 11 [(google.api.field_behavior) = OUTPUT_ONLY];  // FULL view (§6.6)
  google.protobuf.Timestamp probe_time = 9  [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp file_mtime = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message VideoStream {
  string codec = 1; int32 width = 2; int32 height = 3;
  double frame_rate = 4; int64 bitrate_bps = 5; string pixel_format = 6;

  enum DynamicRange {
    DYNAMIC_RANGE_UNSPECIFIED = 0;
    SDR = 1; HDR10 = 2; HDR10_PLUS = 3; DOLBY_VISION = 4; HLG = 5;
  }
  DynamicRange dynamic_range = 7;
}

message AudioStream {
  string codec = 1; int32 channels = 2; int64 bitrate_bps = 3;
  int32 sample_rate_hz = 4; string language_code = 5; string title = 6; bool is_default = 7;
  int32 stream_index = 8;   // index in the source container, as SubtitleStream.stream_index
}

// Describes a subtitle stream *inside the source container*. Distinct from
// SubtitleTrack (§6.1), which is the servable, offsettable API resource.
message SubtitleStream {
  int32  stream_index = 1;
  string codec = 2; string language_code = 3; string title = 4;
  bool   is_forced = 5; bool is_default = 6; bool is_hearing_impaired = 7;

  enum ExtractionState {
    EXTRACTION_STATE_UNSPECIFIED = 0;
    EXTRACTABLE     = 1;   // text-based; no SubtitleTrack made yet
    EXTRACTED       = 2;   // a SubtitleTrack exists for this stream
    NOT_EXTRACTABLE = 3;   // will never produce a track; see the reason
  }
  ExtractionState extraction_state = 8 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Set iff NOT_EXTRACTABLE. One of IMAGE_BASED_FORMAT, UNSUPPORTED_CODEC,
  // UNDECODABLE_STREAM. Stable identifiers, not prose — a UI localises them.
  string not_extractable_reason = 9 [(google.api.field_behavior) = OUTPUT_ONLY];

  string extracted_track_id = 10 [(google.api.field_behavior) = OUTPUT_ONLY];  // iff EXTRACTED
}
```

A plain boolean here would be misleading: an image-based stream would sit at `false` forever with nothing to distinguish it from a text stream nobody had extracted yet, so a UI reporting "3 streams, 2 extracted" could not explain the third. `NOT_EXTRACTABLE` + `IMAGE_BASED_FORMAT` lets it say "PGS (image-based) — not supported" and stop offering an extract button that would do nothing. `extracted_track_id` closes the other half of the loop: the stream links to the track it produced instead of leaving the client to match on `source_stream_index`.

```proto
message PlaybackInfo {
  enum State {
    STATE_UNSPECIFIED = 0;
    NOT_TRANSCODED = 1; TRANSCODING = 2; PARTIAL = 3; READY = 4; STALE = 5;
  }
  State  state = 1;
  string manifest_path = 2;   // "/v1/movies/m_7f3kq9/dash/manifest.mpd"
  google.protobuf.Duration duration = 3;
  string storage_location_id = 4;   // that of the newest rendition; see VideoRendition
  int64  total_size_bytes = 5;

  repeated VideoRendition video_renditions = 6;
  repeated AudioRendition audio_renditions = 7;
  // Distinct language codes across audio_renditions, in manifest order.
  // A client picks a track from this without walking every rendition.
  repeated string audio_language_codes = 8;
  // Distinct dynamic ranges across video_renditions. A UI can badge an item
  // "HDR10" only when a rung actually preserves it.
  repeated VideoStream.DynamicRange dynamic_ranges = 9;

  int32  subtitle_track_count = 10;
  bool   has_transcript = 11;
  bool   has_chapters = 12;
  int32  marker_count = 13;
  TrickplayInfo trickplay = 14;   // §6.8; absent when none has been produced

  google.protobuf.Timestamp last_transcode_time = 15;
}

message VideoRendition {
  string profile_id = 1; string video_codec = 2;
  int32  width = 3; int32 height = 4; int64 bitrate_bps = 5;   // measured
  double frame_rate = 6;

  // What this rung actually is, not what the source was.
  VideoStream.DynamicRange dynamic_range = 7;
  // What it was derived from, retained so a client can tell an SDR rung
  // encoded from an SDR source apart from one tonemapped down from HDR10 —
  // they look different and users have opinions about which they want.
  VideoStream.DynamicRange source_dynamic_range = 8;
  bool   tonemapped = 9;
  string color_primaries = 10;    // "bt2020", "bt709"
  string transfer_characteristics = 11;   // "smpte2084", "arib-std-b67", "bt709"

  int64  size_bytes = 12;
  string produced_by_worker_id = 13;
  google.protobuf.Timestamp create_time = 14;
  // Where this rendition's files are. An item's renditions may span locations.
  string storage_location_id = 15;
}

message AudioRendition {
  string profile_id = 1;
  string codec = 2; int32 channels = 3; int64 bitrate_bps = 4; int32 sample_rate_hz = 5;

  string language_code = 6;    // BCP-47, carried from the source stream
  string display_label = 7;    // "Japanese 5.1", "English (Commentary)"
  bool   is_default = 8;
  bool   is_original = 9;      // was the source container's default track
  bool   is_downmix = 10;      // derived from a higher channel count
  int32  source_stream_index = 11;   // MediaSource.audio.stream_index it came from

  int64  size_bytes = 12;
  string produced_by_worker_id = 13;
  google.protobuf.Timestamp create_time = 14;
  string storage_location_id = 15;   // as VideoRendition.storage_location_id
}
```

**Why audio is not a field on a video rung.** A single `audio_codec`/`audio_channels` pair on a video rendition would quietly assert that an item has exactly one audio track — contradicted by `MediaSource.audio` being repeated, by `WatchState.audio_language_code` implying the user picks, and by every dual-audio anime file in every real library. It would also imply that a five-rung ladder over a three-language source re-encodes fifteen audio streams to produce three distinct ones.

DASH already has the right shape: video Representations live in one AdaptationSet, audio Representations live in one AdaptationSet per language, and the player mixes and matches. The model now matches it. Audio is produced by its own task type (`AUDIO_RENDITION`, §8.3) from its own profile kind (§7.8), once per (source stream × audio profile), and every video Representation in the manifest can be played against every audio Representation. A source with English and Japanese, transcoded with three video rungs and one stereo AAC audio profile, produces three video renditions and two audio renditions — five tasks, not fifteen — and the manifest advertises both languages against all three rungs.

**HDR is reported, not inferred.** `dynamic_range` on the rung plus `source_dynamic_range` and `tonemapped` gives a client the three facts it needs: whether this rung is HDR, whether an SDR rung is native or tonemapped, and — via `PlaybackInfo.dynamic_ranges` — whether an HDR-capable display has an HDR rung available at all. Without these, a TV that can play HDR10 has no way to prefer the HDR rung over a tonemapped one at the same resolution, which is exactly the case `tonemap_on_gpu` (§7.5) creates.

**`PlaybackInfo.state`.** With no rendition it is `TRANSCODING` while a worker holds one of the item's rendition tasks, else `NOT_TRANSCODED`. With at least one it is `STALE` if any rendition was made from a source file that has since changed, or by a video or audio profile that now encodes differently (its `video`, `audio`, packaging, dynamic-range handling or channel cap; a new name or worker selector does not count, and a deleted profile leaves its renditions as they are). Otherwise it is `PARTIAL` while a rung or track is queued or being made that does not exist yet, or there is no video or no audio to play, and else `READY`.

**Lifetime.** A rendition is replaced when the same profile (and, for audio, source stream) is encoded again, and its revision goes up (§10.1). `:deleteRenditions` removes the records and files of the named profiles, or of all with an empty `profileIds`, and needs the storage locations to be reachable to remove the files; files on a location that is not are left behind. Renditions also go with their item, and, with `transcoding.deleteRenditionsOnSourceRemoval`, when its file goes missing. `skipExisting` counts a rendition that is not stale.

### 4.1.1 Metadata lookup

A scanned title starts with its parsed name and `metadata_state = PENDING`. The server then looks it up at TMDB, in `Settings.metadata_language` (or the library's own) and `metadata_region`, and it becomes `MATCHED`, `UNMATCHED` or `FAILED`. A result can only match if its title is all but the same, also by its alternative titles, and its year, when the name has one, within one. A show is matched when one such result is clearly the best. A movie takes the result whose title and year fit best; when several fit equally well, it takes the one that alone runs about as long as the file (within 3 minutes or 5%), and failing that the one far better known than the rest (at least 50 votes, and five times those of the next), counting only those of a fitting length if there are several. Otherwise it stays `UNMATCHED`, and the server log lists what TMDB offered. Without an API key every title stays `UNMATCHED`, and setting a key looks the unmatched and failed ones up again.

`:refreshMetadata` returns an `Operation` whose response is the movie or show. It uses the title's `tmdb_id` when it has one, so setting `tmdbId` and refreshing is how a wrong or missing match is corrected. A show's refresh covers its seasons and episodes. It is `FAILED_PRECONDITION` without a key or on a locked title; locked seasons and episodes of a show are skipped.

### 4.2 Images

Every catalog image is downloaded from TMDB, stored by the server, and served from §10.4. The API never hands out an `image.tmdb.org` URL: that would break LAN-only deployments, leak library contents and browsing patterns to a third party, and make rendering depend on external uptime.

```proto
message Image {
  string id = 1;   // content-addressed hash of the stored bytes
  enum Type { TYPE_UNSPECIFIED=0; POSTER=1; BACKDROP=2; LOGO=3; STILL=4; BANNER=5; PROFILE=6; AVATAR=7; }
  Type   type = 2;
  string path = 3;              // "/v1/images/img_9f2a7c1e"
  int32  width = 4; int32 height = 5; double aspect_ratio = 6;
  string blurhash = 7;          // layout-stable placeholders
  string dominant_color = 8;
  string language_code = 9;
  enum CacheState { CACHE_STATE_UNSPECIFIED=0; PENDING=1; CACHED=2; FAILED=3; }
  CacheState cache_state = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.rpc.Status cache_error = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  size_bytes = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  string source_uri = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message ImageSet {
  Image poster = 1; Image backdrop = 2; Image logo = 3; Image still = 4; Image banner = 5;
  repeated Image alternates = 6;   // FULL view only
}
```

| Method | HTTP |
|---|---|
| `GetImageCacheStats` | `GET /v1/imageCache` |
| `WarmImageCache` | `POST /v1/imageCache:warm` |
| `PurgeImageCache` | `POST /v1/imageCache:purge` |
| `SetItemImage` | `POST /v1/movies/{movie}:setImage` (and per catalog type) |

`PENDING` images are fetched through on demand: served on success, `202` on timeout, `404` on permanent failure, so a UI never blocks on cache warming.

**IDs of images not yet fetched.** An image whose bytes are not stored yet has no content hash, so its `id` is a hash of its `source_uri`. Once it has been cached the resource reports the content hash, also after the cache drops it, and both IDs serve it.

**Which image is shown.** A lookup offers up to ten alternates of a type and selects the provider's primary. `:setImage` takes an alternate by `image_id`, an uploaded file (JPEG, PNG, GIF or WebP, at most 20 MiB and 40 megapixels, stored as JPEG, or PNG where it has transparency), or neither, to show none; after that a lookup no longer changes the selection of that type. Movies and shows take `POSTER`, `BACKDROP`, `LOGO` and `BANNER`, seasons those but `LOGO`, and episodes `STILL`.

**The cache.** `imageCache.maxSizeBytes` and `:purge` cover downloaded images and their resized copies; a dropped one is `PENDING` again and fetched when next asked for. Uploads are kept in the data directory and are never purged.

### 4.3 People, cast, and crew

```proto
message Person {
  string id = 1; string name = 2 [(google.api.field_behavior) = REQUIRED];
  string sort_name = 3; string biography = 4;
  google.type.Date birth_date = 5; google.type.Date death_date = 6;
  string birth_place = 7; string known_for_department = 8;
  Image  profile_image = 9;
  int64  tmdb_id = 10; string imdb_id = 11;
  int32  credit_count = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message CastMember {
  string person_id = 1; string name = 2; string character = 3;
  int32  order = 4; Image profile_image = 5; string credit_id = 6;
}

message CrewMember {
  string person_id = 1; string name = 2; string job = 3;
  string department = 4; Image profile_image = 5; string credit_id = 6;
}
```

Credits are denormalised into titles so a cast carousel renders from one response. `GET /v1/people/{person}/credits` gives the inverse view; `GET /v1/movies?filter=cast.personId = "p_3k9a1x"` also works.

### 4.4 Movie

```proto
message Movie {
  string id = 1; string title = 2 [(google.api.field_behavior) = REQUIRED];
  string sort_title = 3; string original_title = 4;
  string overview = 5; string tagline = 6;
  google.type.Date release_date = 7;
  google.protobuf.Duration runtime = 8;
  repeated string genres = 9; repeated string studios = 10;
  string content_rating = 11;

  ImageSet images = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated CastMember cast = 13 [(google.api.field_behavior) = OUTPUT_ONLY];  // FULL view
  repeated CrewMember crew = 14 [(google.api.field_behavior) = OUTPUT_ONLY];  // FULL view

  int64  tmdb_id = 15; string imdb_id = 16;
  MetadataState metadata_state = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  bool   metadata_locked = 18;

  MediaSource  source   = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  PlaybackInfo playback = 20 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Populated for the authenticated caller unless includeUserState=false (§5.4).
  WatchState user_state = 21 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 24 [(google.api.field_behavior) = OUTPUT_ONLY];
}

enum MetadataState {
  METADATA_STATE_UNSPECIFIED = 0;
  PENDING = 1; // not looked up yet
  MATCHED = 2;
  UNMATCHED = 3; // no confident match, or no provider key
  FAILED = 4; // the provider lookup failed
}
```

| Method | HTTP |
|---|---|
| `GetMovie` / `ListMovies` / `BatchGetMovies` | `GET /v1/movies[/{movie}]`, `GET /v1/movies:batchGet` |
| `UpdateMovie` / `DeleteMovie` | `PATCH` / `DELETE /v1/movies/{movie}` |
| `RefreshMovieMetadata` | `POST /v1/movies/{movie}:refreshMetadata` |
| `SetMovieImage` | `POST /v1/movies/{movie}:setImage` |
| `DeleteMovieRenditions` | `POST /v1/movies/{movie}:deleteRenditions` |
| `CreatePlaybackSession` | `POST /v1/movies/{movie}:createPlaybackSession` |
| `TranscodeMovie` / `TranscodeMovies` | `POST /v1/movies/{movie}:transcode`, `POST /v1/movies:transcode` |
| `TranscribeMovie` | `POST /v1/movies/{movie}:transcribe` |
| `ExtractEmbeddedSubtitles` | `POST /v1/movies/{movie}:extractEmbeddedSubtitles` |
| `GenerateSubtitlesFromTranscript` | `POST /v1/movies/{movie}:generateSubtitles` |
| `AlignSubtitles` | `POST /v1/movies/{movie}:alignSubtitles` |
| `DetectMarkers` | `POST /v1/movies/{movie}:detectMarkers` |
| `GenerateTrickplay` | `POST /v1/movies/{movie}:generateTrickplay` |

There is no `CreateMovie`; catalog entries derive from library scans. `DeleteMovie` never touches source files.

The item-level custom methods above are the convenience forms: each queues a job containing only the tasks it names (§8.5), exactly as `:transcribe` does. The sub-collections they populate — `subtitles`, `markers`, `transcript`, `trickplay` — are addressed under the item and detailed in §6. The identical set exists under `/v1/episodes/{episode}` (§1.3), including `:detectMarkers`, `:generateTrickplay`, and `:createPlaybackSession`; season-level `:detectMarkers` additionally exists under `/v1/tvShows/{tvShow}/seasons/{season}` because intro detection is only meaningful across a season (§6.7.1).

### 4.5 TvShow, Season, Episode

```proto
message TvShow {
  string id = 1; string title = 2; string sort_title = 3; string overview = 4;
  google.type.Date first_air_date = 5; google.type.Date last_air_date = 6;
  enum Status {
    STATUS_UNSPECIFIED = 0;
    RETURNING = 1; PLANNED = 2; IN_PRODUCTION = 3; ENDED = 4; CANCELLED = 5; PILOT = 6;
  }
  Status status = 7;
  repeated string genres = 8; repeated string networks = 9;
  string content_rating = 10;
  ImageSet images = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated CastMember cast = 12 [(google.api.field_behavior) = OUTPUT_ONLY];  // series regulars
  repeated CrewMember crew = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 tmdb_id = 14; string tvdb_id = 15; bool metadata_locked = 16;
  int32 season_count = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 episode_count = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  PlaybackRollup playback_rollup = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  SeriesUserState user_state = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 21 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message PlaybackRollup {
  int32 total_count = 1; int32 ready_count = 2; int32 partial_count = 3;
  int32 not_transcoded_count = 4; int32 transcoding_count = 5; int32 stale_count = 6;
}

// The ID is the season number as a decimal string (§1.3), unique only within its show.
message Season {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];
  string tv_show_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 season_number = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  string title = 4;
  string overview = 5;
  google.type.Date air_date = 6;
  ImageSet images = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated CastMember cast = 8 [(google.api.field_behavior) = OUTPUT_ONLY]; // FULL view
  repeated CrewMember crew = 9 [(google.api.field_behavior) = OUTPUT_ONLY]; // FULL view
  int64 tmdb_id = 10;
  bool metadata_locked = 11;
  int32 episode_count = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  PlaybackRollup playback_rollup = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  SeriesUserState user_state = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message Episode {
  string id = 1; string tv_show_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  season_number = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  episode_number = 4 [(google.api.field_behavior) = REQUIRED];
  int32  end_episode_number = 5;
  string title = 6; string overview = 7;
  google.type.Date air_date = 8;
  google.protobuf.Duration runtime = 9;
  ImageSet images = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated CastMember guest_stars = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated CrewMember crew = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 tmdb_id = 13; bool metadata_locked = 14;
  MediaSource  source   = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  PlaybackInfo playback = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  WatchState   user_state = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

Episodes carry `guest_stars` only; series regulars live on the parent show and the season aggregate on `Season`. Duplicating the full ensemble onto 62 episodes would balloon payloads for no gain — a UI merges `tvShow.cast` with `episode.guestStars`.

Seasons are neither creatable nor deletable independently; deleting a show cascades.

**What a catalog read shows.** A caller sees the movies and episodes whose files are present in libraries they may see; a show or a season while it has such an episode; and a person with such a credit (a caller who is not limited to libraries sees every person). Counts, rollups, `credit_count` and credit lists count only those. A season's credits are not repeated in `ListPersonCredits`.

`BatchGetMovies` returns `BASIC` unless asked otherwise, takes at most 1000 IDs, and is `NOT_FOUND` if any one of them is. Reads accept `-` for either parent of a season or episode; writes need the real ones.

**Filtering and sorting.** `ListMovies` filters on `title`, `sortTitle`, `originalTitle`, `releaseDate`, `runtime`, `genres`, `studios`, `contentRating`, `tmdbId`, `imdbId`, `metadataState`, `source.libraryId`, `source.video.codec` (the source file's codec, as ffprobe names it), `playback.state`, `playback.dynamicRanges` (those of the video renditions, taken with `:`), `cast.personId`, `crew.personId`, `userState.played`, `createTime` and `updateTime`. `ListEpisodes` has the same, with `seasonNumber`, `episodeNumber` and `airDate` in place of what only a movie has. `ListTvShows` filters on `title`, `sortTitle`, `firstAirDate`, `lastAirDate`, `status`, `genres`, `networks`, `contentRating`, `tmdbId`, `tvdbId`, `cast.personId`, `crew.personId`, `createTime`, `updateTime` and `userState.unwatchedEpisodeCount`, which counts the caller's visible episodes not yet played. Titles, the dates, `runtime`, `contentRating` and the two timestamps can be sorted by.

`metadata_locked` keeps a metadata lookup from writing over a title; it does not stop edits. Deleting a catalog entry leaves its source file, so the next scan adds it again.

### 4.6 Search

Search is the most-used interaction in any media client. `GET /v1/movies?filter=title:"cranston"` is not a substitute: AIP-160 filtering is exact substring matching against one field of one collection, so it cannot tolerate a typo, cannot rank, cannot match a person's name against the shows they appear in, and cannot answer the actual query a user types — one box, one string, results of every kind.

```
GET /v1:search?query=cranston&types=MOVIE,TV_SHOW,PERSON&pageSize=20
GET /v1:searchSuggest?query=cran&limit=10
```

Search is a custom method on the service root rather than a collection, because its defining property is that it spans collections. Scoping it under any one of them would make `/v1/movies:search` returning a person absurd, and the `types` parameter covers the scoped case anyway.

| Parameter | Meaning |
|---|---|
| `query` | The raw user string. Required, trimmed; empty is `INVALID_ARGUMENT` |
| `types` | Restrict result types. Default: all of `MOVIE`, `TV_SHOW`, `SEASON`, `EPISODE`, `PERSON` |
| `maxPerType` | Cap per type so one prolific type cannot crowd out the rest. Default 5 when `types` is omitted, unlimited when a single type is named |
| `filter` | AIP-160, applied *after* matching — `query=blade&filter=releaseDate >= "2010-01-01"` |
| `view`, `fields`, `includeUserState` | As §2.9; `BASIC` is the default here |
| `pageSize`, `pageToken` | As §2.5. The token pins the ranking snapshot, so page 2 cannot re-rank under the caller |

`orderBy` is rejected with `INVALID_ARGUMENT`. Results are ordered by relevance by definition; a caller who wants deterministic ordering wants `ListMovies` with a filter, and silently accepting `orderBy` here would produce a ranking that is neither relevance nor the requested order.

```json
{
  "results": [
    { "type": "PERSON", "score": 1.0, "matchReasons": ["PERSON_NAME"],
      "highlights": { "name": "Bryan <em>Cranston</em>" },
      "person": { "id": "p_3k9a1x", "name": "Bryan Cranston", "creditCount": 5 } },
    { "type": "TV_SHOW", "score": 0.81, "matchReasons": ["CAST_CREDIT"],
      "tvShow": { "id": "tv_bb01", "title": "Breaking Bad" } },
    { "type": "MOVIE", "score": 0.74, "matchReasons": ["CAST_CREDIT"],
      "movie": { "id": "m_9x2f01", "title": "Trumbo" } }
  ],
  "groupCounts": { "PERSON": 1, "TV_SHOW": 1, "MOVIE": 3, "EPISODE": 0, "SEASON": 0 },
  "queryInterpretation": { "normalizedQuery": "cranston", "corrected": false, "fuzzyTermCount": 0 },
  "totalSize": 5,
  "nextPageToken": ""
}
```

```proto
message SearchResult {
  enum ResultType {
    RESULT_TYPE_UNSPECIFIED = 0;
    MOVIE = 1; TV_SHOW = 2; SEASON = 3; EPISODE = 4; PERSON = 5;
  }
  ResultType type = 1;

  oneof resource {
    Movie   movie   = 2;
    TvShow  tv_show = 3;
    Season  season  = 4;
    Episode episode = 5;
    Person  person  = 6;
  }

  // 0..1, comparable only within one response. Deliberately not documented as
  // stable across queries or versions — clients that threshold on an absolute
  // score break every time the ranker is tuned.
  double score = 7;

  enum MatchReason {
    MATCH_REASON_UNSPECIFIED = 0;
    TITLE = 1; ORIGINAL_TITLE = 2; ALTERNATE_TITLE = 3; SORT_TITLE = 4;
    PERSON_NAME = 5; CAST_CREDIT = 6; CREW_CREDIT = 7;
    EPISODE_TITLE = 8; OVERVIEW = 9; TAGLINE = 10; FILE_PATH = 11;
  }
  repeated MatchReason match_reasons = 8;

  // field → snippet with matched spans wrapped in <em>. Escaped; the only
  // markup a client must handle is <em>.
  map<string, string> highlights = 9;
}
```

**Ranking.** Tiered, then scored within a tier: exact match, then prefix match, then fuzzy match. Field weights descend title → original and alternate titles → person name → episode title → overview and tagline. A match on a person's name propagates to their credits at a discount, which is what makes one query return a person, a show, and three movies. Ties break on popularity, then recency, then `sort_title`, so results are stable rather than arbitrary.

**Fuzziness.** Damerau-Levenshtein with a length-scaled budget: no fuzz under 4 characters, one edit to 7, two beyond. Transpositions count as one edit, because "Braeking" is a keystroke error and "Breaking" should still win. `queryInterpretation.corrected` reports when fuzziness contributed, so a UI can show "showing results for…".

**Normalisation.** Case, diacritics, and punctuation are folded; leading articles are indexed both ways so "expanse" finds "The Expanse" and "the expanse" still ranks it first; multi-term queries match all terms across fields, not each term in one field, so "bad breaking" works. Alternate and transliterated titles from the metadata provider are indexed, which is how a romaji query finds a Japanese title.

**What matches.** Every word of the query (the first 16 of at most 500 characters) has to be met, in any order, by the result's own title, name, alternate titles, tagline, overview or file path, by the title of its show, or by the name of one person credited on it; at least one by the result itself or the person. A season or episode is a result only if something of its own matched beyond what its show's title says, so that a show's name does not list every episode. A person's credits on the episodes of a show they are credited on are not listed again. An episode's file path is its file name; a movie's is its path within the library. Words of under four characters, numbers, and prose and paths are matched as written only.

**Exact** means the query is the whole of a title or name, with or without its leading article. Among equal scores, what more users have watched comes first (a person: who has more credited titles), then the newer, then by title.

**Parameters.** `maxPerType` applies to `results`; `groupCounts` and `totalSize` count every match. When several types are asked for, the default cap of 5 applies too. `filter` knows `title`, `releaseDate` (a show's `firstAirDate`, a season's or episode's `airDate`), `genres` and `contentRating` (a season or episode has its show's); people have only `title`, their name. `corrected` is set when even the best result needed a misspelling, and `fuzzyTermCount` counts the words of it that did. A page token holds the ranking for 15 minutes, for the user it was made for; later pages leave out what has gone since.

**File paths are searchable but weighted last.** Operators search for the thing they just dropped on disk before metadata has resolved, and `FILE_PATH` as an explicit `MatchReason` keeps that from looking like a mysterious result.

**ACL is applied before ranking, not after.** Items in libraries the caller cannot see are absent from `results`, absent from `groupCounts`, and absent from `totalSize` — a count that leaks the existence of hidden titles is the same information leak §2.4 avoids by returning `NOT_FOUND`.

**`:searchSuggest`** is a separate, deliberately impoverished method for typeahead: prefix-weighted, titles and names only, no misspellings, no `filter`, no user state, no highlights, `limit` defaulting to `SearchSettings.suggestLimit` and at most 50, returning only `{ type, id, text, subtitle, imagePath }`, plus `tvShowId` for a season, whose `id` is only unique within its show. It exists because a suggestion box fires on every keystroke and must be answerable from an index without touching the catalog tables, and because giving it the same signature as `:search` would invite clients to run the expensive one on every keystroke.

**Implementation note, non-normative.** This is satisfiable with SQLite FTS5 plus a trigram index maintained incrementally on scan, metadata refresh, and delete — no external search service, which would violate the self-contained assumption in §1.1. Search must never fail the request when the index is cold: it falls back to substring matching and sets `queryInterpretation.degraded = true`. The index is cold while it is built at start-up; a change of `indexFilePaths` or `indexOverviews` rebuilds it.

Searching subtitle and transcript text — "find the episode where someone says this" — is a genuinely different index and is out of scope for v1 (§15).

---

## 5. Watch state, resume points, and playback sessions

### 5.1 WatchState

```proto
message WatchState {
  // The ID *is* the watched item's ID. A client holding an episode already
  // knows the address of its watch state.
  string id      = 1 [(google.api.field_behavior) = IDENTIFIER];
  string user_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];

  oneof item {
    string movie_id   = 3 [(google.api.field_behavior) = IMMUTABLE];
    string episode_id = 4 [(google.api.field_behavior) = IMMUTABLE];
    string tv_show_id = 22 [(google.api.field_behavior) = IMMUTABLE];  // favorite only (§5.3)
  }
  ItemSummary item_summary = 5 [(google.api.field_behavior) = OUTPUT_ONLY];

  // The resume point.
  google.protobuf.Duration position = 6;
  google.protobuf.Duration duration = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 percent_complete = 8 [(google.api.field_behavior) = OUTPUT_ONLY];

  bool  played      = 9;
  int32 play_count  = 10;
  bool  favorite    = 11;

  // Restored on resume, so a rewatch does not reset the user's track choices.
  string audio_language_code   = 12;
  string subtitle_track_id     = 13;
  bool   subtitles_enabled     = 14;
  string last_profile_id       = 15 [(google.api.field_behavior) = OUTPUT_ONLY];

  string last_device_id   = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  string last_device_name = 17 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp first_played_time = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_played_time  = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp played_time       = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time       = 21 [(google.api.field_behavior) = OUTPUT_ONLY];

  // UpdateWatchState only: also record position on this session (§5.6.2).
  string playback_session_id = 23 [(google.api.field_behavior) = INPUT_ONLY];
}
```

`WatchState` lives under the user, not the item, because it is per-user data attached to shared catalog entries. Embedding it in `Movie` would make the catalog cache un-shareable across users, which is exactly wrong for a household server where six accounts browse the same 400 titles.

### 5.2 Derived fields and thresholds

Three fields are computed server-side from `position` rather than trusted from clients:

- `percent_complete` = `position / duration`.
- `played` flips to `true` automatically once `percent_complete >= preferences.played_threshold_percent` (default 90). Clients may also set it explicitly.
- A resume point below `preferences.resume_threshold_percent` (default 2) is discarded — nobody wants "resume at 0:07".

Marking `played` sets `position` to zero and increments `play_count`, so the next launch starts clean rather than resuming three seconds from the end. This is stated normatively because getting it wrong is the single most common resume-point bug.

These rules apply to every write of `position`, which is a progress report:

- A negative position is invalid; one beyond the duration counts as the duration.
- Below the resume threshold the stored position is zero. At or past the played threshold the item is marked played.
- A viewing is counted once: reports past the played threshold, and `:markPlayed` on an item already played, leave `play_count` alone. Another viewing is counted when the item has been started again (below the resume threshold, or marked unplayed), or six hours after the last one was counted.
- `:markUnplayed` clears `played` and the resume point, and keeps `play_count`.
- `last_played_time` is set by progress reports and by marking played, not by changing `favorite` or the track choices.

### 5.3 Methods

| Method | HTTP |
|---|---|
| `GetWatchState` | `GET /v1/users/{user}/watchStates/{item}` |
| `ListWatchStates` | `GET /v1/users/{user}/watchStates` |
| `UpdateWatchState` | `PATCH /v1/users/{user}/watchStates/{item}?updateMask=…&allowMissing=true` |
| `BatchUpdateWatchStates` | `POST /v1/users/{user}/watchStates:batchUpdate` |
| `DeleteWatchState` | `DELETE /v1/users/{user}/watchStates/{item}` |
| `MarkPlayed` | `POST /v1/users/{user}/watchStates/{item}:markPlayed` |
| `MarkUnplayed` | `POST /v1/users/{user}/watchStates/{item}:markUnplayed` |
| `BatchMarkPlayed` | `POST /v1/users/{user}/watchStates:markPlayed` |
| `BatchMarkUnplayed` | `POST /v1/users/{user}/watchStates:markUnplayed` |
| `ListContinueWatching` | `GET /v1/users/{user}/continueWatching` |

**Fan-out is user-parented.** Spelling these as `POST /v1/tvShows/{tvShow}:markPlayed` and `POST /v1/tvShows/{tvShow}/seasons/{season}:markPlayed` would make them the only pair of watch-state methods not under `/users/{user}`. That has two problems: the affected user would be implicit — necessarily `me` — so an admin correcting a family member's history would have no way to express whose history it was, and the resource being mutated (one user's watch states) would not be the resource in the path (a shared catalog entry). The scope instead goes in the body:

```
POST /v1/users/u_k91xa2/watchStates:markPlayed
{ "tvShowId": "tv_bb01" }                          // whole series
{ "tvShowId": "tv_bb01", "seasonNumber": 2 }       // one season
{ "itemIds": ["ep_2b91xc", "ep_8fk10q"] }          // explicit set
{ "filter": "episode.airDate < \"2020-01-01\"" }   // AIP-160 over the caller's visible catalog
```

Exactly one scope field may be set. The response reports `markedCount`, `unchangedCount`, and up to 100 `itemIds`; beyond 5000 items the call returns an `Operation` instead of blocking, which is the season-pack-of-a-long-running-soap case. `me` resolves as everywhere else, so the common client call is `POST /v1/users/me/watchStates:markPlayed`, and marking someone else's requires `SERVER_MANAGE` by the same rule that governs reading it.

The bulk methods answer with a `BatchMarkPlayedResponse`, or with the `Operation` whose response that will be. `seasonNumber` goes only with `tvShowId`, and a series includes its specials. A `filter` is over `episode.…` or `movie.…` fields, those of `ListEpisodes` or `ListMovies`, not both. An unknown or invisible show, season or item is `NOT_FOUND`, and then nothing is marked. An item never watched that is marked unplayed stays without a watch state.

**Access.** Every watch state method needs `LIBRARY_READ`; another user's needs `SERVER_MANAGE` as well. Only items both that user and the caller can see have a watch state, so anything else is `NOT_FOUND`. `GetWatchState`, `DeleteWatchState`, and an update without `allowMissing` of an item with no watch state are `NOT_FOUND` too. `ListWatchStates` filters on `movieId`, `episodeId`, `tvShowId`, `played`, `favorite`, `playCount`, `lastPlayedTime`, `playedTime` and `updateTime`, sorts on the last four, and defaults to `updateTime desc`. `BatchUpdateWatchStates` takes up to 1000 updates and applies all or none.

**Show favourites.** `{item}` also accepts a show ID (`tv_…`), because favouriting is the one piece of per-user state on a show that cannot be derived from its episodes. Only `favorite` is writable on it: an `updateMask` naming any other field, and `:markPlayed` or `:markUnplayed` against a show's watch state, return `INVALID_ARGUMENT`. Marking a series watched is the `tvShowId` scope above. The value is what `SeriesUserState.favorite` reports (§5.4).

```
PATCH /v1/users/me/watchStates/tv_bb01?updateMask=favorite&allowMissing=true
{ "tvShowId": "tv_bb01", "favorite": true }
```

There is deliberately **no** `CreateWatchState`. Update carries `allowMissing=true` (AIP-134 upsert), so a client that has never touched an item just PATCHes it:

```
PATCH /v1/users/me/watchStates/ep_2b91xc?updateMask=position&allowMissing=true
{ "episodeId": "ep_2b91xc", "position": "1284s" }
```

Removing the create/update distinction removes an entire error path from the highest-frequency write in the system.

**Reporting cadence.** Clients report every 10 seconds during playback and immediately on pause, seek, stop, and app background. `BatchUpdateWatchStates` (AIP-234) exists for offline clients reconciling a backlog and for "mark this whole season watched" fan-outs.

**Conflict resolution.** Concurrent writes are resolved last-write-wins by server receipt time, with two exceptions that exist because naive LWW produces visibly wrong behaviour:

1. `played = true` is sticky within a single playback window. A stale in-flight progress report arriving after an explicit mark-played does not un-play the item.
2. `play_count` is monotonic and never decreases.

The playback window is the minute after an item is marked played: during it a position report neither stores a position nor un-plays the item. Setting `played` to `false` without a position is always honoured.

An etag would be the textbook answer here and is the wrong one: two devices legitimately report progress for the same item at the same time, and surfacing that as `ABORTED` would make clients retry-loop over an unimportant conflict.

### 5.4 Embedded user state

Catalog reads populate `user_state` for the caller unless `includeUserState=false`:

```json
{
  "id": "ep_2b91xc",
  "title": "Gray Matter",
  "userState": {
    "position": "1284s", "duration": "2820s", "percentComplete": 45,
    "played": false, "playCount": 0,
    "subtitleTrackId": "sub_9k2a", "subtitlesEnabled": true,
    "lastPlayedTime": "2026-08-04T22:14:03Z"
  }
}
```

Shows and seasons carry an aggregate instead:

```proto
message SeriesUserState {
  int32  unwatched_episode_count = 1;
  int32  watched_episode_count   = 2;
  string next_up_episode_id      = 3;   // resolved next episode to play
  int32  next_up_season_number   = 4;
  int32  next_up_episode_number  = 5;
  bool   favorite = 6;   // from the show's watch state (§5.3); always false on a season
  google.protobuf.Timestamp last_played_time = 7;
}
```

`next_up_episode_id` is resolved server-side: the in-progress episode if one exists, otherwise the lowest-numbered unplayed episode after the highest-numbered played one, skipping specials (season 0) unless the user has been watching them. Every client would otherwise reimplement this rule, and reimplement it slightly differently.

Precisely: of several episodes in progress, the most recently played is next. Otherwise it is the first unplayed episode after the highest-numbered played one, or the first of all if none is played; a finished series or season has no next episode. The user is watching the specials when the episode they played most recently is one; when those run out, the series carries on. `includeUserState=false` leaves `user_state` out, and events about catalog resources never carry one.

### 5.5 Continue watching

```
GET /v1/users/me/continueWatching?pageSize=20
```

```json
{
  "items": [
    { "reason": "IN_PROGRESS", "itemType": "EPISODE", "episodeId": "ep_2b91xc",
      "tvShowId": "tv_bb01", "title": "Breaking Bad", "subtitle": "S01E05 · Gray Matter",
      "images": { "still": { "path": "/v1/images/img_71ca…" } },
      "watchState": { "position": "1284s", "percentComplete": 45 } },
    { "reason": "NEXT_UP", "itemType": "EPISODE", "episodeId": "ep_8fk10q",
      "tvShowId": "tv_bb01", "title": "Breaking Bad", "subtitle": "S01E06 · Crazy Handful of Nothin'",
      "watchState": { "position": "0s", "percentComplete": 0 } }
  ],
  "nextPageToken": ""
}
```

A read-only derived collection, ordered by `last_played_time desc`. `reason` is `IN_PROGRESS` (a real resume point) or `NEXT_UP` (the previous episode finished). Fully played movies never appear; a show appears at most once, represented by its single next-up item.

A show is listed while it has an episode played or in progress and a next-up episode (§5.4), and is ordered by the latest of its episodes. `title` is the show's title and `subtitle` the episode; `images` are the episode's, with the show's poster, backdrop and logo where it has none. A page token is a position in the list.

### 5.6 PlaybackSession

`:createPlaybackSession` returns `sessionId: ps_7a1f9c`, and that ID needs to be a real, addressable resource rather than an opaque string nothing else in the API accepts. Without it there is no way to see who is watching what, no way to stop a stream, no way to cap concurrency, and no bandwidth accounting — and §10.2's claim that delivery tokens are "independently revocable" would be aspirational unless something actually revokes them. On a server shared with family or friends, all four are table stakes.

A `PlaybackSession` is now a first-class resource: the delivery token's lifecycle, the stream's state, and its byte accounting are the same object.

```proto
message PlaybackSession {
  string id      = 1 [(google.api.field_behavior) = IDENTIFIER];   // ps_7a1f9c
  string user_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  // The auth session (§3.5) that created it, so revoking a device's sign-in
  // also stops whatever that device is streaming.
  string auth_session_id = 3 [(google.api.field_behavior) = OUTPUT_ONLY];

  oneof item {
    string movie_id   = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
    string episode_id = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  }
  ItemSummary item_summary = 6 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum State {
    STATE_UNSPECIFIED = 0;
    STARTING   = 1;   // token issued, no segment fetched yet
    PLAYING    = 2;   // segments arriving
    PAUSED     = 3;   // client-reported pause
    IDLE       = 4;   // no segment for `session_idle_timeout`, token still valid
    ENDED      = 5;   // client stopped, or idle past `session_end_timeout`
    TERMINATED = 6;   // killed by a user or admin, or by a limit
    EXPIRED    = 7;   // delivery token lifetime elapsed
  }
  State state = 7;   // server-managed; a client may PATCH it to PLAYING, PAUSED or ENDED (§5.6.2)

  enum Origin {
    ORIGIN_UNSPECIFIED = 0;
    EXPLICIT = 1;   // created by :createPlaybackSession
    IMPLICIT = 2;   // synthesised for a bearer-authenticated media request
  }
  Origin origin = 8 [(google.api.field_behavior) = OUTPUT_ONLY];

  string device_name = 9; string device_id = 10;
  string client_name = 11; string client_version = 12;
  string ip_address  = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string user_agent  = 14 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Reported by the client; mirrors, and is mirrored by, WatchState.
  google.protobuf.Duration position = 15;
  google.protobuf.Duration duration = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  string audio_language_code = 17;
  string subtitle_track_id   = 18;
  bool   subtitles_enabled   = 19;

  // Observed server-side from which rendition directory the segments came out
  // of — not client-reported, so it is true even for a client that lies.
  string current_video_profile_id = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  current_bitrate_bps      = 21 [(google.api.field_behavior) = OUTPUT_ONLY];

  int64 bytes_delivered      = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 segment_count        = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 average_bitrate_bps  = 24 [(google.api.field_behavior) = OUTPUT_ONLY];

  string delivery_token_prefix = 25 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum TerminationReason {
    TERMINATION_REASON_UNSPECIFIED = 0;
    CLIENT_STOPPED = 1; IDLE_TIMEOUT = 2; TOKEN_EXPIRED = 3;
    ADMIN_TERMINATED = 4; USER_TERMINATED = 5;
    CONCURRENT_STREAM_LIMIT = 6; PERMISSION_REVOKED = 7;
    SIGNED_OUT = 8; ITEM_DELETED = 9; SERVER_SHUTDOWN = 10;
  }
  TerminationReason termination_reason = 26 [(google.api.field_behavior) = OUTPUT_ONLY];
  string terminated_by_user_id = 27 [(google.api.field_behavior) = OUTPUT_ONLY];
  string termination_message   = 28 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp start_time         = 29 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_activity_time = 30 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp expire_time        = 31 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp end_time           = 32 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time        = 33 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

#### 5.6.1 Methods

| Method | HTTP | Permission |
|---|---|---|
| `CreatePlaybackSession` | `POST /v1/movies/{movie}:createPlaybackSession` | `LIBRARY_READ` |
| `GetPlaybackSession` | `GET /v1/playbackSessions/{playbackSession}` | Owner, or `SERVER_MANAGE` |
| `ListPlaybackSessions` | `GET /v1/playbackSessions` | Own by default; all with `SERVER_MANAGE` |
| `UpdatePlaybackSession` | `PATCH /v1/playbackSessions/{playbackSession}?updateMask=…` | Owner |
| `TerminatePlaybackSession` | `POST /v1/playbackSessions/{playbackSession}:terminate` | Owner, or `SERVER_MANAGE` |

`ListPlaybackSessions` defaults to `filter=state = PLAYING OR state = PAUSED OR state = STARTING` — the "who is watching right now" question is the one being asked 99% of the time, and making an admin write that filter to get the obvious answer is a papercut. `?filter=userId = "u_k91xa2"` and `?filter=movieId = "m_7f3kq9"` are the other two shapes; a non-`SERVER_MANAGE` caller has `userId = me` forced regardless of what they pass.

Episodes have the same method at `/v1/episodes/{episode}` and at the episode's path under its show. An item without renditions can have a session; its manifest answers `409`.

A caller sees their own sessions. One with `SERVER_MANAGE` sees every user's, within the libraries it may see. A session the caller may not see is `NOT_FOUND`; reporting on another user's session is `PERMISSION_DENIED`. The list filters on `id`, `userId`, `movieId`, `episodeId`, `state`, `deviceId`, `origin`, `startTime` and `lastActivityTime`, and sorts by `startTime` (newest first by default), `lastActivityTime`, `state` or `id`.

`:terminate` takes an optional `message` of up to 500 bytes and `reason`, one of `CLIENT_STOPPED`, `ADMIN_TERMINATED` or `USER_TERMINATED`; without one it is `USER_TERMINATED` on your own session and `ADMIN_TERMINATED` on another's. A session that is already over is returned unchanged. An `UpdatePlaybackSession` of one that is over is `FAILED_PRECONDITION`.

Creation returns the resource and the token together, so nothing dangles:

```json
POST /v1/movies/m_7f3kq9:createPlaybackSession
{ "deviceName": "Living Room TV", "deviceId": "chromecast-8f1a",
  "clientName": "livingroom-web", "clientVersion": "2.4.0" }
```

```json
{
  "session": {
    "id": "ps_7a1f9c", "userId": "u_k91xa2", "movieId": "m_7f3kq9",
    "state": "STARTING", "origin": "EXPLICIT",
    "deviceName": "Living Room TV", "startTime": "2026-08-04T19:14:00Z",
    "expireTime": "2026-08-05T03:14:00Z"
  },
  "manifestUrl": "/v1/movies/m_7f3kq9/dash/manifest.mpd?token=dt_8f1a2b9c…",
  "token": "dt_8f1a2b9c…",
  "expireTime": "2026-08-05T03:14:00Z"
}
```

It stays a custom method on the item rather than `POST /v1/playbackSessions` because the item is the parameter that matters and the response's real payload is a credential, not a resource body — see §14.

#### 5.6.2 How state is maintained

The distinguishing property of this design is that the load-bearing fields are **server-observed, not client-reported**. Every §10 delivery request carrying the session's delivery token updates `last_activity_time`, increments `bytes_delivered` and `segment_count`, and records the rendition directory the segment came from as `current_video_profile_id`. A client that stops calling home does not become invisible; it becomes `IDLE` and then `ENDED` on a timer, which is the behaviour an operator expects from a device someone unplugged.

Only the genuinely subjective fields come from the client, via `PATCH`: `position`, `state` limited to `PLAYING`/`PAUSED`/`ENDED`, and the track selections. A paused client still holds a session — pausing is not stopping — but it stops consuming bytes, so `PAUSED` and `IDLE` are distinguished by whether the client said so.

```
PATCH /v1/playbackSessions/ps_7a1f9c?updateMask=state,position
{ "state": "PAUSED", "position": "1284s" }
```

`UpdateWatchState` (§5.3) also accepts an optional `playbackSessionId`, which is how the ten-second progress report keeps the session's `position` current without a second call. The two are separate resources on purpose: watch state is durable per-user history, a playback session is a live stream that is deleted after a day.

The timers work from `last_activity_time`, which media requests and `PATCH` both set. A `PLAYING` session quiet for `session_idle_timeout` becomes `IDLE`, and `PLAYING` again at its next segment. Any unfinished session quiet for `session_end_timeout` is `ENDED` with `IDLE_TIMEOUT`, so a paused client that wants to keep its session reports its position from time to time. A `PAUSED` session stays `PAUSED` while it buffers: only the client says it resumed. A session past `expire_time` is `EXPIRED`.

The server itself terminates a session when its item is deleted (`ITEM_DELETED`), when the sign-in or API key behind it goes (`SIGNED_OUT`), when its user is disabled or may no longer play the item (`PERMISSION_REVOKED`), and when it shuts down cleanly (`SERVER_SHUTDOWN`).

Byte and segment counts are gathered in memory and written about once a second.

**Terminated sessions are terminal.** `:terminate` invalidates the delivery token in the same transaction as the state change. The next segment request returns a bare `401` (§10 returns no JSON envelope), the session emits a `PLAYBACK_TERMINATED` event on the owner's socket carrying the reason and message so the client can show "Stopped by an administrator" rather than a generic network error, and no subsequent request can revive it. Restarting playback means calling `:createPlaybackSession` again — which is where a limit or a revoked permission gets re-evaluated.

Sessions in a terminal state are retained for `Settings.playback.session_retention` (default 24h) and then deleted. Long-term playback analytics is out of scope (§15); this retention exists so "what was streaming when the network fell over an hour ago" is answerable.

#### 5.6.3 Concurrent stream limits

Enforced at `:createPlaybackSession` against the count of the user's sessions in `STARTING`, `PLAYING`, `PAUSED`, or `IDLE`:

```json
{
  "error": {
    "code": 429, "status": "RESOURCE_EXHAUSTED",
    "message": "Stream limit reached (2 of 2).",
    "details": [
      { "@type": "type.googleapis.com/google.rpc.QuotaFailure",
        "violations": [
          { "subject": "u_k91xa2", "description": "Playing on Living Room TV since 19:04" },
          { "subject": "u_k91xa2", "description": "Playing on Aaron's iPhone since 19:11" }
        ] } ]
  }
}
```

Times in the descriptions are UTC, and written `19:04 UTC`. The user's own `max_concurrent_streams` comes before the server's per-user setting: `0` inherits it and `-1` is unlimited. When the server's total is reached, the error names no other user's devices.

The violation detail names the devices holding the other streams, because "you're at your limit" without "on which device" is the single most infuriating error this class of software produces. With `Settings.playback.terminate_oldest_on_limit`, the server instead terminates the least recently active session with `CONCURRENT_STREAM_LIMIT` and grants the new one — the right default for a household where the previous stream is usually a TV someone walked away from, and the wrong one for a server shared with friends, so it is configurable rather than chosen.

`Settings.playback.max_concurrent_streams_total` is enforced the same way against the whole server, for the upstream-bandwidth case.

**The bypass is closed.** Delivery also accepts an ordinary bearer token (§10.2), so a client could otherwise skip session creation entirely and stream unmetered. A bearer-authenticated media request that carries no `X-Playback-Session` header therefore creates an `IMPLICIT` session on its first segment, counted and terminable like any other. There is no way to fetch a segment without being in this table, which is what makes the numbers in it trustworthy.

One implicit session covers the segments of one item fetched with one sign-in or API key and one `User-Agent`. Manifests create none. When an implicit session has `ENDED` or `EXPIRED`, the next segment starts another; one that was `TERMINATED` keeps refusing that credential and device for as long as it is retained, or terminating it would achieve nothing.

---

## 6. Derived media: subtitles, transcripts, chapters, markers, trickplay

### 6.1 SubtitleTrack

A `SubtitleTrack` is a servable text track attached to one playable item, regardless of where it came from. This is intentionally distinct from `MediaSource.subtitles` (§4.1), which describes streams still sitting inside the source container: a stream becomes a track only once it is extracted, at which point it gains an ID, an offset, and a delivery path.

```proto
message SubtitleTrack {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];
  oneof item {
    string movie_id   = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
    string episode_id = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  }

  string language_code = 4 [(google.api.field_behavior) = REQUIRED];  // BCP-47
  string display_label = 5;   // "English (SDH)"; defaults from language + flags

  enum Format {
    FORMAT_UNSPECIFIED = 0;
    SRT = 1; WEBVTT = 2; ASS = 3; SSA = 4; TTML = 5;
  }
  Format format = 6 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum Origin {
    ORIGIN_UNSPECIFIED = 0;
    EMBEDDED = 1;   // extracted from the source container
    SIDECAR  = 2;   // a .srt next to the video, found by the scanner
    UPLOADED = 3;   // pushed through this API
    GENERATED = 4;  // produced from a Whisper transcript
  }
  Origin origin = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  source_stream_index = 8  [(google.api.field_behavior) = OUTPUT_ONLY];  // EMBEDDED
  string source_file_path    = 9  [(google.api.field_behavior) = OUTPUT_ONLY];  // SIDECAR
  string uploaded_by_user_id = 10 [(google.api.field_behavior) = OUTPUT_ONLY];  // UPLOADED

  bool is_forced = 11;
  bool is_hearing_impaired = 12;
  bool is_default = 13;
  bool enabled = 14;   // false = retained but excluded from the manifest

  TimingAdjustment timing = 15;

  enum SyncState {
    SYNC_STATE_UNSPECIFIED = 0;
    UNADJUSTED = 1;         // timing is identity
    MANUAL = 2;             // a human set the offset
    AUTO_ALIGNED = 3;       // set by :autoAlign
    ALIGNMENT_PENDING = 4;
    ALIGNMENT_FAILED = 5;
  }
  SyncState sync_state = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  AlignmentResult last_alignment = 17 [(google.api.field_behavior) = OUTPUT_ONLY];

  string content_path = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  cue_count = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  size_bytes = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
  string character_encoding = 21 [(google.api.field_behavior) = OUTPUT_ONLY];  // as detected on ingest
  google.protobuf.Duration first_cue_time = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Duration last_cue_time  = 23 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 24 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 25 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 26 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

Only text-based formats are modeled — there is no image-based subtitle support (§15), so every `SubtitleTrack` that exists is alignable and playable the same way.

**Timing adjustment** covers both failure modes real subtitle files exhibit:

```proto
message TimingAdjustment {
  // Constant shift. Negative moves cues earlier. Applied at serve time.
  google.protobuf.Duration offset = 1;

  // Linear drift correction, default 1.0. A 25fps subtitle against 23.976fps
  // video needs ~1.0427: the error grows across the runtime, and no constant
  // offset fixes it.
  double rate_factor = 2;

  // Point about which rate_factor is applied; default 0s.
  google.protobuf.Duration anchor_time = 3;
}
```

Effective cue time is `anchor + (original − anchor) × rate_factor + offset`.

**Adjustments are never baked into stored files.** The stored subtitle is always the original bytes as ingested; `timing` is applied when the track is converted to WebVTT for delivery (§10.3). This means an offset change is an instant metadata write with no reprocessing, is losslessly reversible, and can be corrected after the fact without re-uploading — which matters because alignment is a guess that users will sometimes want to undo. The originals are kept in the server's data directory, not under a storage location (§10.1).

### 6.2 Subtitle methods

Both `movies` and `episodes` parents expose the identical set; movies shown.

| Method | HTTP | Permission |
|---|---|---|
| `UploadSubtitleTrack` | `POST /v1/movies/{movie}/subtitles` | `METADATA_EDIT` |
| `GetSubtitleTrack` | `GET /v1/movies/{movie}/subtitles/{subtitle}` | `LIBRARY_READ` |
| `ListSubtitleTracks` | `GET /v1/movies/{movie}/subtitles` | `LIBRARY_READ` |
| `UpdateSubtitleTrack` | `PATCH /v1/movies/{movie}/subtitles/{subtitle}?updateMask=…` | `METADATA_EDIT` |
| `DeleteSubtitleTrack` | `DELETE /v1/movies/{movie}/subtitles/{subtitle}` | `METADATA_EDIT` |
| `GetSubtitleContent` | `GET /v1/movies/{movie}/subtitles/{subtitle}/content` | `LIBRARY_READ` |
| `AutoAlignSubtitleTrack` | `POST /v1/movies/{movie}/subtitles/{subtitle}:autoAlign` | `METADATA_EDIT` |
| `ResetSubtitleTiming` | `POST /v1/movies/{movie}/subtitles/{subtitle}:resetTiming` | `METADATA_EDIT` |
| `ExtractEmbeddedSubtitles` | `POST /v1/movies/{movie}:extractEmbeddedSubtitles` | `METADATA_EDIT` |
| `GenerateSubtitlesFromTranscript` | `POST /v1/movies/{movie}:generateSubtitles` | `METADATA_EDIT` |
| `AlignSubtitles` | `POST /v1/movies/{movie}:alignSubtitles` | `METADATA_EDIT` |

**Upload** accepts `multipart/form-data` with a `metadata` part (`application/json`) and a `file` part:

```
POST /v1/movies/m_7f3kq9/subtitles
Content-Type: multipart/form-data; boundary=…

--…
Content-Disposition: form-data; name="metadata"
Content-Type: application/json

{ "languageCode": "en", "displayLabel": "English (SDH)", "isHearingImpaired": true,
  "isDefault": false, "autoAlign": true }
--…
Content-Disposition: form-data; name="file"; filename="Arrival.en.srt"
Content-Type: application/x-subrip

1
00:00:12,340 --> 00:00:15,120
…
```

On ingest the server detects the character encoding, normalises to UTF-8, validates the cue structure, counts cues, and rejects malformed files with `INVALID_ARGUMENT` and a `BadRequest` detail naming the first offending line. Encoding detection is not optional: real-world `.srt` files are routinely CP1252, Latin-1, or GB18030, and serving them as UTF-8 produces mojibake in the player.

A multipart file may be up to 16 MiB. `languageCode` is required (`und` if it is not known), and also tells the server which legacy encoding to expect. An empty `displayLabel` is made from the language and flags ("English (SDH)"), and setting it to `""` returns to that. At most one track of an item in a language is `is_default`: setting it clears the others. `language_code`, `display_label`, `is_forced`, `is_hearing_impaired`, `is_default`, `enabled` and `timing` can be updated; `timing.offset` is within 24 hours either way, `rate_factor` between 0.5 and 2 (0 reads as 1) and `anchor_time` between 0 and 24 hours. Disabled tracks are left out of the manifest and `subtitle_track_count`. `format=ORIGINAL` returns the ingested bytes as an attachment.

Setting `autoAlign: true` queues alignment immediately after ingest if a transcript already exists; if not, the track lands `UNADJUSTED` and alignment is available later.

A JSON alternative accepts `{ "languageCode": "…", "content": "…" }` with the subtitle inline, or `{ "sourceUri": "…" }` for server-side fetch. Both cap at 2 MiB; anything larger must use multipart. `sourceUri` must be `http://` or `https://`. The server refuses a host that resolves to a private, loopback, or link-local address (or to an IPv6 address that carries an IPv4 one: NAT64, Teredo, 6to4), and checks again after every redirect, so a subtitle upload cannot be used to probe the server's own network. Either violation is `INVALID_ARGUMENT`.

**Manual alignment** is an ordinary field update:

```
PATCH /v1/movies/m_7f3kq9/subtitles/sub_9k2a?updateMask=timing.offset
{ "timing": { "offset": "-2.500s" } }
```

The server sets `sync_state = MANUAL`. `:resetTiming` restores identity timing and `UNADJUSTED`.

There is no image-based subtitle support (§15). Uploading a `PGS` or `VOBSUB` file — or anything else that doesn't parse as one of `Format`'s text-based values — is rejected at ingest with `INVALID_ARGUMENT` and an `UNSUPPORTED_FORMAT` violation, not stored as a disabled or unplayable track. `ExtractEmbeddedSubtitles` behaves the same way toward the source container: it creates `SubtitleTrack`s only for text-based streams and silently skips any image-based streams it finds (`MediaSource.SubtitleStream` still lists them, since that reflects what the file actually contains — only the API's own `SubtitleTrack` collection stays text-only). Because every `SubtitleTrack` that exists is therefore guaranteed text-based, `:autoAlign` and manifest generation never need to check for or special-case an unsupported format.

**Tracks from the library's files.** With `import_sidecar_files`, a scan imports each file whose extension is in `sidecar_extensions` and whose name starts with that of a video in the same directory (the longest such name). The rest of the name gives the language (`und` without one) and the flags `forced`, `sdh`, `cc`, `hi` (with a language; alone it is Hindi) and `default`, as in `Arrival (2016).en.sdh.srt`. With `extract_embedded_on_scan`, it extracts the text streams whose language is in `preferred_language_codes` (all if the list is empty, and those of no language). `ExtractEmbeddedSubtitles` extracts whatever it is asked for, and its response holds the tracks of the streams asked for, including those that existed. ffmpeg cannot read TTML, so an embedded TTML stream is `NOT_EXTRACTABLE` with `UNSUPPORTED_CODEC`.

A stream or sidecar file has at most one track, which is read again, keeping its ID, timing and flags, when its file changes; a renamed sidecar keeps its track. A track whose sidecar or stream has gone stays. A scan does not remake a track that was deleted, or retry a file or stream it could not read, until the file changes.

### 6.3 Transcript

A transcript is a Whisper output attached to an item. It is a singleton because there is exactly one current transcript per item; regenerating replaces it.

```proto
message Transcript {
  oneof item {
    string movie_id   = 1 [(google.api.field_behavior) = OUTPUT_ONLY];
    string episode_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
  }

  enum State {
    STATE_UNSPECIFIED = 0;
    ABSENT = 1; QUEUED = 2; RUNNING = 3; SUCCEEDED = 4; FAILED = 5;
  }
  State state = 3 [(google.api.field_behavior) = OUTPUT_ONLY];

  string language_code = 4 [(google.api.field_behavior) = OUTPUT_ONLY];  // detected or forced
  double language_confidence = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  string model = 6 [(google.api.field_behavior) = OUTPUT_ONLY];          // "large-v3"
  string engine_version = 7 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Duration duration = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  segment_count = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32  word_count = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  bool   has_word_timestamps = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  size_bytes = 12 [(google.api.field_behavior) = OUTPUT_ONLY];

  string content_path = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string produced_by_task_id = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.rpc.Status error = 15 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time   = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp complete_time = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

| Method | HTTP |
|---|---|
| `GetTranscript` | `GET /v1/movies/{movie}/transcript` |
| `DeleteTranscript` | `DELETE /v1/movies/{movie}/transcript` |
| `GetTranscriptContent` | `GET /v1/movies/{movie}/transcript/content?format=JSON` |

`GetTranscript` on an item that has never been transcribed returns `state: ABSENT` with a `200`, not a `404`. A singleton that always exists conceptually is easier for a UI to bind to than one that 404s, and it lets the settings panel show "not transcribed — transcribe now" without special-casing an error.

Segment and word arrays are **not** inlined in the resource — a two-hour film with word timestamps is several megabytes. `/content` serves them, with `format` in `JSON`, `VTT`, `SRT`, or `TEXT`.

```proto
// The body of .../transcript/content?format=JSON (#189).
message TranscriptContent {
  message Word {
    google.protobuf.Duration start_time = 1;
    google.protobuf.Duration end_time = 2;
    string text = 3;
    double confidence = 4; // 0..1
  }
  message Segment {
    google.protobuf.Duration start_time = 1;
    google.protobuf.Duration end_time = 2;
    string text = 3;
    repeated Word words = 4; // empty without word timestamps
  }
  string language_code = 1;
  repeated Segment segments = 2;
}
```

Transcripts are produced by transcription tasks (§8.3). `POST /v1/movies/{movie}:transcribe` is a convenience that creates a job containing only a transcription task.

**State.** An item that has a transcript is `SUCCEEDED`, also while another is being made or after that failed: the one there is stays in use until a new one replaces it. Without one, `state` follows the newest transcription task that is queued, leased or running (`QUEUED`, `RUNNING`), else the newest that failed (`FAILED`, with its `error`), else is `ABSENT`. `DeleteTranscript` of an item with no transcript is `NOT_FOUND`; it does not cancel a task. A transcript goes when its item does. It is kept when the file goes or changes; a fan-out with `skip_existing` then makes it again after a change. `language_confidence` is 1 when the language was set rather than detected.

**Content** is served by §10 rules (bare status errors, bearer or delivery token), cached `private, max-age=60`; `format` defaults to `JSON`. `VTT` and `SRT` have one cue for each segment and `TEXT` one line.

**What is transcribed** is one audio stream: one in the language set, if one is, else the default one, and no commentary or description while there is another.

### 6.4 Automatic alignment

```
POST /v1/movies/m_7f3kq9/subtitles/sub_9k2a:autoAlign
```

```json
{
  "apply": true,
  "searchWindow": "180s",
  "allowRateAdjustment": true,
  "minConfidence": 0.75
}
```

Returns an `Operation` whose response is:

```proto
message AlignmentResult {
  google.protobuf.Duration offset = 1;
  double rate_factor = 2;
  double confidence = 3;            // 0..1
  int32  matched_cue_count = 4;
  int32  total_cue_count = 5;
  enum Method { METHOD_UNSPECIFIED = 0; CROSS_CORRELATION = 1; DTW = 2; }
  Method method = 6;
  string transcript_language_code = 7;
  bool   applied = 8;               // false when apply=false, or confidence below threshold
  string not_applied_reason = 9;
  google.protobuf.Timestamp align_time = 10;
  google.rpc.Status error = 11;
}
```

Behaviour:

- **Preconditions.** The item's transcript must be `SUCCEEDED`. Otherwise `FAILED_PRECONDITION` with a `TRANSCRIPT_MISSING` violation naming the remedy.
- **`apply: false` is a preview.** The computed offset and confidence come back without mutating the track, so a UI can show "we think this is −2.4s (confidence 0.92) — apply?" before touching anything. This is the recommended default for interactive use.
- **Confidence gating.** With `apply: true`, the result is written only if `confidence >= minConfidence` (falling back to `Settings.subtitles.min_alignment_confidence`). Below it, the operation still succeeds with `applied: false` and a reason — a low-confidence alignment is an answer, not an error, and silently applying a bad guess is worse than doing nothing.
- **Sanity clamp.** An offset beyond `Settings.subtitles.max_auto_offset` (default 300s) is never applied. Correlating a French subtitle against an English transcript can produce a confident-looking nonsense result, and a subtitle 40 minutes out of sync is more likely a mismatched file than a sync problem.
- **`allowRateAdjustment`** permits solving for `rate_factor` as well as `offset`, catching framerate-conversion drift. It requires more matched cues to reach the same confidence, since fitting two parameters to noisy data overfits easily.
- **Language mismatch is tolerated but reported.** Aligning a Spanish track against an English transcript works poorly; the response reports `transcript_language_code` so the caller can see why confidence was low.
- On success: `sync_state = AUTO_ALIGNED`, `last_alignment` populated, `timing` updated. On failure: `ALIGNMENT_FAILED` with the error retained.

**Item-level alignment**, `POST /v1/movies/{movie}:alignSubtitles`, runs the same operation over every eligible track and returns an `Operation` whose response holds one `AlignmentResult` per track. This is the practical entry point after a transcription completes, and `Settings.subtitles.auto_align_on_transcription_complete` invokes it automatically.

**How it works.** The words of the cues are matched with the words of the transcript, leaving out markup, bracketed sound descriptions, speaker names and sung lines. Each match votes for an offset, at rate 1 and, if allowed, at rates near 1 (the ratios of the common frame rates among them); `method` is `CROSS_CORRELATION`. `confidence` is the share of the cues that have words and are then heard where the result puts them, reduced when fewer than 5 are (10 for a rate other than 1), and `total_cue_count` counts those cues. An unset `searchWindow` is twice `max_auto_offset`, so that an offset too large to apply is still reported; it is at most 24 hours.

**What is written.** Alignment is worked out from the cues as the file has them, so applying a result replaces the track's `timing` (`anchor_time` becomes 0). `apply: false` writes nothing at all, and `not_applied_reason` then says why applying would be refused, or is empty. With `apply: true`, `last_alignment` is recorded either way; a refused result leaves `timing` and `sync_state` as they were, except that `ALIGNMENT_FAILED` gives way to `UNADJUSTED` or `MANUAL`. Nothing is applied to a track whose timing was changed while it was being aligned. A track is `ALIGNMENT_PENDING` while that runs.

**Eligible tracks** are those not `GENERATED`; `:autoAlign` of a generated one is `FAILED_PRECONDITION`. When the server aligns by itself it also leaves `MANUAL` tracks alone. It does so for tracks imported from sidecar files or extracted from the video (`auto_align_on_import`), if the item already has a transcript, and for all of an item's tracks when a transcript of it arrives (`auto_align_on_transcription_complete`). An upload is aligned only if it asks with `autoAlign`.

### 6.5 Generating subtitles from a transcript

```
POST /v1/movies/{movie}:generateSubtitles
{ "languageCode": "en", "displayLabel": "English (auto-generated)", "maxLineLength": 42, "maxLinesPerCue": 2 }
```

Creates a `GENERATED`-origin track from the existing transcript, cue-segmented for readability. Because it derives from the transcript's own timings it is aligned by construction, so it lands `UNADJUSTED` and is never a candidate for `:autoAlign`. It is marked `is_default = false` unless no other track in that language exists — machine transcription should not silently outrank a human-authored subtitle.

The track is WebVTT. `languageCode` defaults to the transcript's and may only narrow it (`en-GB` of `en`): this does not translate. `maxLineLength` is 16 to 100 characters (default 42) and `maxLinesPerCue` 1 to 4 (default 2). A cue ends at the end of a sentence, at a pause, or when it is full or 7 seconds long. An item with no transcript is `FAILED_PRECONDITION` with `TRANSCRIPT_MISSING`, as for alignment.

### 6.6 Chapters

Chapters are read from the source container at probe time and exposed on `MediaSource.chapters`. They are not a separate resource and not separately fetchable: a chapter list is a few dozen short records that arrive with the item anyway, and a `/chapters` sub-collection would add a round trip to render a scrubber.

```proto
message Chapter {
  int32  index = 1;                            // 0-based, in file order
  string title = 2;                            // "" when the container names none
  google.protobuf.Duration start_time = 3;
  google.protobuf.Duration end_time = 4;       // = next start, or item duration
}
```

Chapters are excluded from the `BASIC` view along with the other bulky output-only fields (§2.9). A container with no chapter metadata yields an empty list, and `PlaybackInfo.has_chapters` lets a UI decide whether to render the affordance without pulling `FULL`.

**Chapters are not markers.** Some releases label a chapter "Intro" or "End Credits" and some do not, and chapter boundaries are authored for navigation rather than for skipping. A marker (§6.7) may be *derived* from a chapter — `Marker.source = CHAPTER_DERIVED` — but conflating the two would mean the skip-intro button silently depends on how a particular ripper felt that day. Editing chapters is out of scope for v1 (§15); markers are editable precisely because they are the thing users will want to correct.

### 6.7 Markers

A `Marker` is a labelled time range used to offer skipping: intros, recaps, credits, and previews.

```proto
message Marker {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];   // mk_
  oneof item {
    string movie_id   = 2 [(google.api.field_behavior) = OUTPUT_ONLY];
    string episode_id = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  }

  enum Type {
    TYPE_UNSPECIFIED = 0;
    INTRO = 1; RECAP = 2; CREDITS = 3; PREVIEW = 4; COMMERCIAL = 5;
  }
  Type type = 4 [(google.api.field_behavior) = REQUIRED];

  google.protobuf.Duration start_time = 5 [(google.api.field_behavior) = REQUIRED];
  google.protobuf.Duration end_time   = 6 [(google.api.field_behavior) = REQUIRED];
  // Where a skip lands. Defaults to end_time; settable so a credits marker can
  // skip to the next episode rather than to a black frame.
  google.protobuf.Duration skip_to_time = 7;

  enum Source {
    SOURCE_UNSPECIFIED = 0;
    DETECTED = 1; MANUAL = 2; CHAPTER_DERIVED = 3; PROVIDER = 4;
  }
  Source source = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  double confidence = 9 [(google.api.field_behavior) = OUTPUT_ONLY];   // DETECTED only
  string produced_by_task_id = 10 [(google.api.field_behavior) = OUTPUT_ONLY];

  bool enabled = 11;   // false = retained but not offered to players

  google.protobuf.Timestamp create_time = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

| Method | HTTP | Permission |
|---|---|---|
| `CreateMarker` | `POST /v1/movies/{movie}/markers` | `METADATA_EDIT` |
| `ListMarkers` | `GET /v1/movies/{movie}/markers` | `LIBRARY_READ` |
| `GetMarker` | `GET /v1/movies/{movie}/markers/{marker}` | `LIBRARY_READ` |
| `UpdateMarker` | `PATCH /v1/movies/{movie}/markers/{marker}?updateMask=…` | `METADATA_EDIT` |
| `DeleteMarker` | `DELETE /v1/movies/{movie}/markers/{marker}` | `METADATA_EDIT` |
| `DetectMarkers` | `POST /v1/movies/{movie}:detectMarkers` | `TRANSCODE_MANAGE` |
| `DetectSeasonMarkers` | `POST /v1/tvShows/{tvShow}/seasons/{season}:detectMarkers` | `TRANSCODE_MANAGE` |

The episode parent exposes the identical set under `/v1/episodes/{episode}/markers`.

Markers are a resource rather than a repeated field on the item — unlike chapters — for three reasons: they are individually editable, so a user dragging an intro boundary two seconds later should not PATCH the whole item; they carry provenance a user needs to see, since a `DETECTED` marker at confidence 0.6 and a `MANUAL` one deserve different treatment in a UI; and they are produced asynchronously by a task, so they appear after the item does.

**A manual edit wins permanently.** Re-running detection never overwrites, moves, or deletes a `MANUAL` marker of the same type — it skips it and reports the skip. Detection that silently reverts a user's correction is worse than no detection.

A marker that is created or updated by a person is `MANUAL`, whatever it was. Deleting one that is not `MANUAL` is remembered: detection and chapters do not make a marker of that type over that range again (until the file changes). `CreateMarker` makes an enabled marker. `start_time < end_time`, both within the file, and `skip_to_time` between `start_time` and the file's end; an unset `skip_to_time` follows `end_time`. Markers list in `start_time` order. `PlaybackInfo.marker_count` counts the enabled ones.

**From chapters.** With `derive_from_chapters`, chapters titled for what they hold become `CHAPTER_DERIVED` markers at the end of a scan: `Intro`, `Introduction`, `Opening`, `OP`, `Title Sequence`, `Main Title` (no longer than `max_intro_duration`), `Recap`, `Previously on …`, `Credits`, `End Credits`, `Ending`, `Outro`, `Preview`, `Next Episode`, `Next on …`, in any case. They are preferred to detected markers of the same type. When a file is replaced, what was derived or detected from it goes; `MANUAL` markers stay.

#### 6.7.1 Detection

Detection runs as a `MARKER_DETECTION` task inside a transcode job (§8.3), for the same reasons transcription does: it is expensive, queued, worker-executed, and retryable.

Credits and previews are single-item problems — black-frame and loudness analysis over the tail of one file — and a task produces markers for them directly.

Intros and recaps are not. An intro is identifiable only as *the thing repeated across episodes of this season*, which no single-item task can see. Rather than inventing a job whose source is a set of items — which would break the "a job is one playable item" invariant that all of §8–§9 rests on — detection is split:

1. Each episode's `MARKER_DETECTION` task computes a chromaprint audio fingerprint over the first and last portion of the file and reports it on completion. This is per-item, fits the existing lease and retry model exactly, and needs no new job shape.
2. The **server** correlates fingerprints across a season once at least two episodes have one, and materialises the resulting `INTRO` and `RECAP` markers itself.

**What a task looks for.** Credits: the longest stretch of at least 15 s in the last part of the file (30 %, at most 15 minutes) where the picture is nearly all black, as rolling text is; a stretch that reaches the end, and silence where it begins, raise the confidence. Without one, the last fade to black and quiet is offered with confidence 0.5, below the default `min_confidence`. Previews: what follows an episode's credits, when it is 10 s to 2 minutes long. Intros: the longest stretch of sound, within `min_intro_duration` and `max_intro_duration`, that the episode's start shares with others of the season. Recaps: what runs from an earlier shared stretch ("previously on") up to the intro. Commercials are not detected.

**Reporting.** `:complete` carries the markers the task found in `markers`, with their confidence, and an episode's two fingerprints in `fingerprints` (`AudioFingerprint`: `start_time`, `duration` and the raw chromaprint `items` of `fpcalc -raw`, as little-endian 32-bit integers). No files are uploaded. The server writes the task's `marker_output`. A worker advertises `supports_marker_detection` only with `fpcalc`.

The consequence is that detecting markers for a single episode of a season where nothing else has been analysed yields credits markers but no intro marker, and the intro appears later when a sibling episode completes. `POST …/seasons/{season}:detectMarkers` fans out jobs for the whole season and is the entry point that actually works; the single-item form exists for re-running one file. The task's `scheduling_reason` is not the right place to express "waiting for a sibling", so the task's `marker_output` reports `intro_detection_pending: true` and the correlation runs unprompted when the second fingerprint lands.

### 6.8 Trickplay

Trickplay is the strip of thumbnails a player shows while scrubbing. It is generated once, stored as tiled sprite sheets, and served as static bytes.

```proto
message TrickplayInfo {
  repeated TrickplaySet sets = 1;   // one per configured width
  google.protobuf.Timestamp create_time = 2;
  string produced_by_task_id = 3;
}

message TrickplaySet {
  int32 width = 1;                  // thumbnail width in px; the set's identity
  int32 height = 2;                 // derived from source aspect ratio
  google.protobuf.Duration interval = 3;   // seconds between thumbnails
  int32 columns = 4; int32 rows = 5;       // grid per sheet
  int32 thumbnail_count = 6;
  int32 sheet_count = 7;
  string image_format = 8;          // "jpeg" | "webp"
  int64  size_bytes = 9;

  // "/v1/movies/m_7f3kq9/trickplay/320/index.json"
  string index_path = 10;
  // "/v1/movies/m_7f3kq9/trickplay/320/sheet-{index}.jpg?v=2"  (revision, §10.1)
  string sheet_path_template = 11;
}

// The body of .../trickplay/{width}/index.json (#190, a §10 path).
message TrickplayIndex {
  int32 width = 1;
  int32 height = 2;
  google.protobuf.Duration interval = 3;
  int32 columns = 4;
  int32 rows = 5;
  int32 thumbnail_count = 6;
  int32 sheet_count = 7;
  string format = 8; // "jpeg" | "webp"
  repeated string sheets = 9; // relative URLs, in order
}
```

`index.json` describes the grid so a player can compute the sheet, row, and column for a scrub position arithmetically:

```json
{ "width": 320, "height": 180, "interval": "10s", "columns": 10, "rows": 10,
  "thumbnailCount": 842, "sheetCount": 9, "format": "jpeg",
  "sheets": ["sheet-0.jpg?v=2", "…"] }
```

Delivery is §10-class: bare bytes, `Cache-Control: private, max-age=31536000, immutable`, range-capable, and gated on the same delivery token or bearer as the manifest. A sheet never changes under its URL: sheet URLs carry `?v={revision}`, which goes up when a new task replaces the set, while `index.json` itself is served `private, max-age=60, must-revalidate` so that players learn the new one.

**Tiles rather than one image per thumbnail** because a two-hour film at 10-second intervals is 720 thumbnails, and 720 HTTP requests to scrub is not a design. Ten-by-ten sheets bring it to eight requests, and a player fetches only the sheets it scrubs near.

**Optionally advertised in the manifest.** When the client supports it, the generated MPD (§10.1) includes a DASH-IF image `AdaptationSet` pointing at the sheets, so dash.js picks trickplay up with no client work at all. The standalone `index.json` exists for the many players that do not implement it. Serving both costs one small JSON file.

Production is a `TRICKPLAY` task (§8.3) with a `TrickplaySpec` snapshot, defaulting from `Settings.trickplay`. It is a cheap task — a single decode pass at low resolution — and it does not depend on any rendition, so it runs in parallel with them.

**Which thumbnail.** Thumbnail `n` is the picture at `n × interval`, so the one for a position `p` is `n = min(floor(p / interval), thumbnail_count - 1)`. It is on sheet `floor(n / (columns × rows))`, at row `floor((n mod (columns × rows)) / columns)` and column `n mod columns`. Sheets are numbered from 0; the last one is as large as the others, its unused tiles black. `thumbnail_count` is the file's duration divided by the interval, rounded up; where the picture ends before the file does, its last frame stands for what is missing.

One task makes the sets of every configured width, and they replace all the sets the item had; its `trickplay_output` is the set of the first configured width. `GetTrickplay` of an item with none returns a `TrickplayInfo` with no `sets`; `DeleteTrickplay` of one is `NOT_FOUND`. Sets go when their item does, and, with `delete_renditions_on_source_removal`, when its file does. After the file changes they are still served until a new task replaces them; a fan-out with `skip_existing` makes them again then, and when the settings ask for another interval, grid, width or format. Their bytes count in a storage location's `used_bytes` (§7.4). The manifest's image set has one `Representation` for each width.

---

## 7. Configuration

### 7.1 Settings (singleton, AIP-156)

```proto
message Settings {
  // 1 to 100 characters. The same value as ServerInfo.server_name: setup writes it.
  string server_name       = 1;
  string metadata_language = 2;   // language tag, default "en"
  string metadata_region   = 3;   // "" or two letters, stored upper-case; default "US"

  // Write-only: never returned, and never logged. An empty value in the mask removes the key.
  string tmdb_api_key      = 4 [(google.api.field_behavior) = INPUT_ONLY];
  bool   tmdb_api_key_set  = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  // "…" and the last 4 characters of a key of 12 or more characters; otherwise "".
  string tmdb_api_key_hint = 6 [(google.api.field_behavior) = OUTPUT_ONLY];

  TranscodingSettings   transcoding   = 7;
  TranscriptionSettings transcription = 8;
  SubtitleSettings      subtitles     = 9;
  ScanSettings          scanning      = 10;
  ImageCacheSettings    image_cache   = 11;
  AuthSettings          auth          = 12;
  WorkerSettings        workers       = 13;
  PlaybackSettings      playback      = 16;
  TrickplaySettings     trickplay     = 17;
  MarkerSettings        markers       = 18;
  SearchSettings        search        = 19;
  SoftwareUpdateSettings updates      = 20;  // §7.12

  google.protobuf.Timestamp update_time = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

| Method | HTTP |
|---|---|
| `GetSettings` | `GET /v1/settings` |
| `UpdateSettings` | `PATCH /v1/settings?updateMask=…` |

**Defaults.** A new server has every default marked in §7.2–§7.6, and every sub-message is always present in a response. `GetSettings` and `UpdateSettings` need `SERVER_MANAGE`.

**Unset means default.** Proto3 cannot tell an unset field from zero, and a masked field that the body leaves out is reset (§2.1). So when an update replaces a sub-message, each number, duration, enum and list in it that the body leaves unset takes its default, where the default is not zero: `updateMask=playback` with only `maxConcurrentStreamsTotal` keeps the session timeouts. Zero stays zero where it means something: the caps (0 = unlimited), `scanInterval` (0 = no periodic scan), `maxLeaseExtensions`, `imageCache.maxSizeBytes` and `updates.checkInterval` (0 = never check). Booleans cannot be normalised and become `false`, so a client changes a flag by masking the leaf (`updateMask=trickplay.enabled`), as §13 does. A negative number is `INVALID_ARGUMENT`, except in `auth`, where a value of 0 or less means the default (§7.6).

**Validation.** Each number and duration has a range; a value outside it is `INVALID_ARGUMENT` naming the field (`settings.transcoding.segmentDuration`), and nothing is written. Details that matter to a client: `transcoding.defaultProfileIds` must name existing `VIDEO` profiles and `defaultAudioProfileIds` existing `AUDIO` profiles, each without duplicates; `defaultStorageLocationId` is required when the placement policy is `FIXED` and, when set, must name an existing storage location (deleting that location clears it, §7.8); `hardwareAcceleration` with a `mode` other than `DISABLED` needs `hardwareDecode` or `hardwareEncode` on, since otherwise no hardware would be used; subtitle sidecar extensions are among `.srt`, `.vtt`, `.ass` and `.ssa`; `imageCache.path` is empty or a clean absolute path. `validateOnly` validates fully and writes nothing. A stale `etag` is `ABORTED`, and an update that changes nothing leaves the `etag` as it was.

**The TMDB key.** `tmdbApiKey` is accepted in an update and never returned or logged: responses carry `tmdbApiKeySet` and `tmdbApiKeyHint` instead. It is 1 to 1024 printable ASCII characters, or empty (with the field in the mask) to remove it. It is stored in plain text, apart from the rest of the settings, because the server has to send it to TMDB; an export (§7.10) must leave it out.

**Server name.** `serverName` and `ServerInfo.serverName` are one value: setup sets it, and `UpdateSettings` changes it.

### 7.2 TranscodingSettings

```proto
message TranscodingSettings {
  // Caps on jobs with a live lease, and on live leases, across all workers.
  // The server grants no lease that would exceed either. 0 = unlimited.
  int32  max_concurrent_jobs  = 1;   // default 0
  int32  max_concurrent_tasks = 2;   // default 0

  enum StoragePlacementPolicy {
    STORAGE_PLACEMENT_POLICY_UNSPECIFIED = 0;
    // Default. Place each job on the enabled, healthy location with the most
    // effective_available_bytes at the moment the job is created (§7.2.2).
    MOST_AVAILABLE_BYTES = 1;
    // Always use default_storage_location_id; a job may still override it.
    FIXED = 2;
  }
  StoragePlacementPolicy storage_placement_policy = 13;   // default MOST_AVAILABLE_BYTES

  // Used only when storage_placement_policy = FIXED, and as the tie-break
  // location when two candidates are equally free under MOST_AVAILABLE_BYTES.
  string default_storage_location_id = 3;   // default ""; required when the policy is FIXED

  repeated string default_profile_ids = 4;   // seeded: every video profile (§7.8)
  int32  default_task_max_attempts = 5;      // default 3
  google.protobuf.Duration segment_duration = 6;   // default 6s
  // Applies when an item's source file goes missing (§7.7). Default false.
  bool   delete_renditions_on_source_removal = 7;

  HardwareAccelerationSettings hardware_acceleration = 8;

  // Task types included in every job created without an explicit choice.
  bool include_transcription_by_default    = 9;    // default false
  bool include_trickplay_by_default        = 10;   // default true
  bool include_marker_detection_by_default = 11;   // default true

  // Audio profiles applied to every job. Separate from default_profile_ids
  // because a ladder change and an audio-encoding change are different
  // decisions with different blast radii (§7.8).
  repeated string default_audio_profile_ids = 12;   // seeded: ["aac-stereo", "aac-surround"]
}
```

### 7.2.1 PlaybackSettings, TrickplaySettings, MarkerSettings, SearchSettings

```proto
message PlaybackSettings {
  // 0 = unlimited. Overridable per user by User.max_concurrent_streams.
  int32 max_concurrent_streams_per_user = 1;   // default 0
  int32 max_concurrent_streams_total    = 2;   // default 0

  // On hitting a per-user limit: terminate the least recently active session
  // instead of rejecting the new one (§5.6.3). Default false.
  bool terminate_oldest_on_limit = 3;

  google.protobuf.Duration session_idle_timeout = 4;   // → IDLE,  default 60s
  google.protobuf.Duration session_end_timeout  = 5;   // → ENDED, default 5m
  google.protobuf.Duration session_retention    = 6;   // keep terminal sessions, default 24h
}

message TrickplaySettings {
  bool enabled = 1;                        // default true
  google.protobuf.Duration interval = 2;   // default 10s
  repeated int32 widths = 3;               // default [320]
  string image_format = 4;                 // "jpeg" (default) | "webp"
  int32  jpeg_quality = 5;                 // default 80
  int32  tile_columns = 6;                 // default 10
  int32  tile_rows = 7;                    // default 10
}

message MarkerSettings {
  bool enabled = 1;                        // default true
  repeated Marker.Type detect_types = 2;   // default [INTRO, CREDITS]
  double min_confidence = 3;               // below this, no marker is written; default 0.7
  // Shortest and longest an INTRO may plausibly be; a 4-second or 9-minute
  // "intro" is a correlation artifact, not an intro.
  google.protobuf.Duration min_intro_duration = 4;   // default 10s
  google.protobuf.Duration max_intro_duration = 5;   // default 300s
  bool derive_from_chapters = 6;           // trust chapters titled "Intro"/"Credits"; default true
  bool auto_detect_on_scan = 7;            // default false
}

message SearchSettings {
  bool   fuzzy_enabled = 1;                // default true
  int32  max_edit_distance = 2;            // hard cap, default 2
  bool   index_file_paths = 3;             // default true
  bool   index_overviews = 4;              // default true; largest index contributor
  int32  suggest_limit = 5;                // default 10
}
```

### 7.2.2 Storage placement

`TranscodeJob.storage_location_id` is optional at creation. Requiring it was the wrong default for the common case: a household running two or three storage locations wants new jobs to land wherever there is room, not to have every client and every automation remember which disk currently has space. Leaving it unset invokes automatic placement; setting it explicitly always wins.

**Resolution happens synchronously, at creation, not deferred.** This is unlike worker pinning (§9.6.2), which is discovered lazily because worker capacity is unknown until a lease is requested. A location's free space is known at the instant `CreateTranscodeJob` runs, so there is nothing to gain by waiting — the response already carries the resolved `storage_location_id`.

**Eligibility.** A location is a placement candidate only if `enabled` and `state = OK`. `DEGRADED` and `UNREACHABLE` locations are skipped even if they report free space, since a location the server can't currently trust with writes is worse than one that is merely full.

**Ranking.** Among eligible candidates, the job is placed on the one with the greatest `effective_available_bytes` (below). Ties — most often two freshly added, empty locations — break on `is_default`, then on `id`, so placement is deterministic and not a coin flip a client has to explain to a confused operator.

**`effective_available_bytes` is not the same as `available_bytes`.** `StorageLocation.available_bytes` (§7.8) is disk-level free space and only changes as a worker actually writes rendition bytes over the course of a task, which can take hours. Ranking on it directly would mean a burst of jobs created together — the 62-job season fan-out in §13 — all read the same nearly-unchanged `available_bytes` and pile onto a single location, since none of their output exists yet. To avoid that, each placement decision also subtracts every other job's `pending_bytes`: an estimate of what that job will eventually write, held only until the job stops being queued or running.

```
effective_available_bytes = available_bytes − reserved_bytes − pending_bytes
```

`pending_bytes` is a soft, in-memory ledger, not a filesystem reservation — no space is actually blocked out on disk, so it cannot itself cause `RESOURCE_EXHAUSTED` on an unrelated write. It only steers where the *next* placement decision looks. `TranscodeJob.estimated_output_bytes` (§8.2) is what gets added to it at creation and removed at `SUCCEEDED`, `FAILED`, `CANCELLED`, or `DeleteTranscodeJob` — whichever comes first. The result: the season fan-out spreads across whichever locations have room, in proportion to how much room each has, rather than emptying one and leaving the other untouched until the first job finishes hours later.

**Placement never blocks on a perfect fit.** Ranking prefers a location whose `effective_available_bytes` covers the job's `estimated_output_bytes` in full, but a location that is merely close is still better than refusing the request:

1. Among eligible locations with `effective_available_bytes ≥ estimated_output_bytes`, place on the greatest — the common case.
2. If none qualify but at least one eligible location has `effective_available_bytes > 0`, place on the greatest anyway. The job proceeds; if the estimate undercounted the ladder's real output and the location fills up mid-job, its remaining tasks stick at `QUEUED` with `scheduling_reason: STORAGE_UNAVAILABLE` (§8.3) rather than the original `CreateTranscodeJob` call having been rejected for a shortfall that hadn't happened yet.
3. If every eligible location has `effective_available_bytes ≤ 0`, the call returns `RESOURCE_EXHAUSTED`.

`CreateTranscodeJob` returns `FAILED_PRECONDITION` instead, before ranking is attempted, when there are zero enabled, `state = OK` locations at all — that is a configuration problem, not a capacity one, and the two should not look the same to a caller retrying the request.

### 7.3 TranscriptionSettings

```proto
message TranscriptionSettings {
  bool enabled = 1;                // default false

  enum WhisperModel {
    WHISPER_MODEL_UNSPECIFIED = 0;
    TINY = 1; TINY_EN = 2;
    BASE = 3; BASE_EN = 4;
    SMALL = 5; SMALL_EN = 6;
    MEDIUM = 7; MEDIUM_EN = 8;
    LARGE_V2 = 9; LARGE_V3 = 10; LARGE_V3_TURBO = 11;
    DISTIL_LARGE_V3 = 12;
    CUSTOM = 13;   // use custom_model_id
  }
  WhisperModel model = 2;          // default BASE
  string custom_model_id = 3;      // model name or path when model = CUSTOM; required then

  // "" = auto-detect. Forcing a language is faster and avoids misdetection on
  // films that open with foreign-language dialogue.
  string language_code = 4;   // default ""

  // Required for high-quality alignment; costs runtime and output size. Default true.
  bool word_timestamps = 5;

  enum Device { DEVICE_UNSPECIFIED = 0; AUTO = 1; CPU = 2; CUDA = 3; }
  Device device = 6;               // default AUTO
  enum ComputeType { COMPUTE_TYPE_UNSPECIFIED = 0; FLOAT32 = 1; FLOAT16 = 2; INT8_FLOAT16 = 3; INT8 = 4; }
  ComputeType compute_type = 7;    // default FLOAT16

  bool  vad_filter = 8;            // voice-activity detection; skips silence; default true
  int32 beam_size = 9;             // default 5
  google.protobuf.Duration max_source_duration = 10;   // guard against runaway inputs, default 6h
}
```

Model selection is a server-wide setting, but a job may override it per-task (§8.3) — useful for re-running one stubborn file on `large-v3` when the default is `base`.

Workers advertise which models they hold locally, and which they can download (§9.3). A transcription task requiring a model no worker has stays `QUEUED` with a scheduling reason rather than failing, so bringing up a suitable worker drains the backlog automatically.

**Model files.** Workers run whisper.cpp's `whisper-cli` and hold models in one directory (`models-dir`), as `ggml-{name}.bin`. The name of a `WhisperModel` is its lower-case form with `_EN` as `.en` and the other underscores as hyphens (`base.en`, `large-v3-turbo`, `distil-large-v3`). `custom_model_id` is such a name, with or without `ggml-` and `.bin`; it is not a path. A quantized file (`ggml-base-q8_0.bin`) also counts as its model (`base`).

**Downloads.** A worker downloads a model it lacks when a task first needs it, from Hugging Face directly rather than through the server. Only the files in a catalog built into the worker are downloaded: the models of `ggerganov/whisper.cpp`, quantized ones included, `distil-large-v3` from `distil-whisper/distil-large-v3-ggml`, and the voice activity model `silero-v5.1.2` from `ggml-org/whisper-vad`. Each is fetched from a fixed commit and checked against its size and SHA-256 before use. A file already in the directory is used as it is; any other model has to be put there by hand. The file wanted is the plain one, or for `INT8` and `INT8_FLOAT16` a quantized one where the catalog has it; if fetching it fails and a file of the other kind is there, that is used and the log says so. `--download-models=false` turns downloading off.

whisper.cpp has no compute types: its files are 16-bit floating point or quantized. `FLOAT16` uses the plain file; `FLOAT32` uses it too; `INT8` and `INT8_FLOAT16` use a quantized file if there is one, or one can be downloaded. Where the model used differs from what was asked for, the task log says so. `vad_filter` needs a voice activity model (`ggml-silero-*.bin`) in the same directory, which is downloaded if there is none; without one the task runs unfiltered and says so in its log. Word times are much better with it. `device: CPU` runs without a GPU; `AUTO` and `CUDA` use whatever the worker's whisper.cpp was built with.

A source longer than `max_source_duration` is not transcribed: the task is `SKIPPED` with `SOURCE_TOO_LONG`.

### 7.4 SubtitleSettings

```proto
message SubtitleSettings {
  bool extract_embedded_on_scan = 1;              // default true
  bool import_sidecar_files = 2;                  // default true
  repeated string sidecar_extensions = 3;         // default ".srt", ".ass", ".vtt"
  repeated string preferred_language_codes = 4;   // which embedded streams to extract; default [] (all)

  bool   auto_align_on_import = 5;                // default true
  bool   auto_align_on_transcription_complete = 6;   // default true
  double min_alignment_confidence = 7;            // default 0.75
  google.protobuf.Duration max_auto_offset = 8;   // default 300s
  bool   allow_rate_adjustment_by_default = 9;    // default false
}
```

### 7.5 Hardware acceleration

```proto
message HardwareAccelerationSettings {
  enum Mode {
    MODE_UNSPECIFIED = 0;
    DISABLED  = 1;   // software only
    PREFERRED = 2;   // use hardware when available, fall back to software
    REQUIRED  = 3;   // only schedule to workers with a matching accelerator
  }
  // Default DISABLED on the server. Required on a profile's override. When it is
  // not DISABLED, hardware_decode or hardware_encode must be true.
  Mode mode = 1;

  enum Backend {
    BACKEND_UNSPECIFIED = 0;
    NVENC = 1; QSV = 2; VAAPI = 3; VIDEOTOOLBOX = 4; AMF = 5; V4L2M2M = 6; RKMPP = 7;
  }
  // Empty = any backend the worker reports.
  repeated Backend allowed_backends = 2;

  // The GPUs to use, separated by commas, the preferred first: render nodes such
  // as "/dev/dri/renderD128" for VAAPI and QSV, CUDA ordinals such as "1" for
  // NVENC, and "amd:N" for the AMD adapter N on Windows (AMF), as DXGI numbers
  // them. A bare number is always a CUDA device. Empty = every render node and
  // AMD adapter, and CUDA device 0; so is a kind the list names none of. Only
  // meaningful for the built-in worker; remote workers configure their own
  // devices locally.
  string device = 3;

  bool hardware_decode = 4;           // default true
  bool hardware_encode = 5;           // default true
  bool allow_software_fallback = 6;   // ignored when mode = REQUIRED; default true

  // Restrict hardware use to specific output codecs. Hardware AV1 is scarce and
  // hardware H.264 at low bitrates is often visibly worse than x264, so operators
  // routinely want hardware for some codecs and software for others.
  repeated VideoEncodeSpec.Codec hardware_codecs = 7;

  bool  tonemap_on_gpu = 8;           // HDR→SDR on the GPU; default false
  int32 max_concurrent_sessions = 9;  // consumer NVENC caps concurrent sessions; 0 = no cap
}
```

The same message appears on `TranscodeProfile.hardware_acceleration_override`, which takes precedence over the server default when set. This is what lets a 480p ladder rung run on the GPU while a 1080p archival rung runs on x264 `slow` for quality.

**When the server default applies.** A task of a profile without an override follows `Settings.transcoding.hardwareAcceleration` for as long as it is `QUEUED`: a change to the setting changes how it is scheduled and what its `profileSpec` shows. The whole message is taken, and fixed in the task when it is leased, so a leased or finished task keeps what it was given. A task that returns to the queue (a released or expired lease, a failed attempt, a retry) follows the server again. An override is copied when the job is created, like the rest of the profile.

**Mode semantics are scheduling semantics, not just encoder flags.** With `REQUIRED`, the scheduler filters candidate workers to those reporting a matching accelerator; if none exist the task stays `QUEUED` with `scheduling_reason: NO_MATCHING_WORKER` rather than failing or silently running in software. With `PREFERRED` and `allow_software_fallback`, any worker may take it and chooses hardware if it has it. Making this explicit avoids the classic surprise of a "hardware transcode" quietly consuming a CPU for six hours.

**What a worker does.** NVENC, VAAPI and QSV decode, scale, tonemap (`tonemapOnGpu`) and encode; an attempt that fails is retried with less on the device, and in software where the mode allows. A worker reports one accelerator for each backend and GPU that works, and holds one GPU for each rendition: of those that can make it and have a session free, the one with the fewest tasks, and the first listed of equals. A GPU reached by two backends is used through one. What fails on one GPU is tried on the next before software. `maxConcurrentSessions` is counted by each worker for each backend on each GPU: with every GPU full a task goes to software where allowed, and waits otherwise. A profile that names a software `encoder` is encoded with it, using hardware only to decode. `VIDEOTOOLBOX`, `AMF`, `V4L2M2M` and `RKMPP` are **untested**: their commands are built but have never been run on such hardware. Of the other three, only VAAPI (on an AMD GPU) has been run, and never on two GPUs at once.

**Capability discovery.** Operators need to know what is actually available before configuring any of this:

```
GET /v1/transcodeCapabilities[?availability=ONLINE]
```

```proto
// A derived singleton (§7.5).
message TranscodeCapabilities {
  enum Availability {
    AVAILABILITY_UNSPECIFIED = 0;
    ONLINE = 1;
    STALE = 2;
  }

  message Accelerator {
    HardwareAccelerationSettings.Backend backend = 1;
    string name = 2;
    Availability availability = 3;
    repeated string online_worker_ids = 4;
    repeated string offline_worker_ids = 5;
    repeated string source_pool_ids = 6;
    google.protobuf.Timestamp last_seen_time = 7; // STALE only
    repeated string encode_codecs = 8;
    repeated string decode_codecs = 9;
    int32 max_sessions = 10;
  }

  // An encoder or a whisper model.
  message Capability {
    string name = 1;
    Availability availability = 2;
    google.protobuf.Timestamp last_seen_time = 3; // STALE only
  }

  int32 online_worker_count = 1;
  int32 offline_worker_count = 2;
  repeated Accelerator accelerators = 3;
  repeated Capability video_encoders = 4;
  repeated Capability audio_encoders = 5;
  repeated Capability whisper_models = 6;
  bool supports_trickplay = 7;
  bool supports_marker_detection = 8;
  int32 online_task_capacity = 9;
  int32 total_task_capacity = 10;
  // Models some worker would fetch when a task first needs one.
  repeated Capability downloadable_whisper_models = 11;
}
```

```json
{
  "onlineWorkerCount": 2,
  "offlineWorkerCount": 1,
  "accelerators": [
    { "backend": "VAAPI", "name": "Intel UHD Graphics 770",
      "availability": "ONLINE", "onlineWorkerIds": ["w_nas"], "offlineWorkerIds": [],
      "encodeCodecs": ["h264", "hevc"], "decodeCodecs": ["h264", "hevc", "vp9"] },
    { "backend": "NVENC", "name": "NVIDIA GeForce RTX 4070",
      "availability": "STALE", "onlineWorkerIds": [], "offlineWorkerIds": ["w_gpu-tower"],
      "lastSeenTime": "2026-08-05T00:41:11Z",
      "encodeCodecs": ["h264", "hevc", "av1"], "decodeCodecs": ["h264", "hevc", "vp9", "av1"],
      "maxSessions": 8 },
    { "backend": "NVENC", "name": "NVIDIA L4",
      "availability": "STALE", "sourcePoolIds": ["gpu-pool"],
      "lastSeenTime": "2026-08-04T22:03:50Z",
      "encodeCodecs": ["h264", "hevc", "av1"], "maxSessions": 8 }
  ],
  "videoEncoders": [
    { "name": "libx264", "availability": "ONLINE" },
    { "name": "libsvtav1", "availability": "ONLINE" },
    { "name": "av1_nvenc", "availability": "STALE", "lastSeenTime": "2026-08-05T00:41:11Z" }
  ],
  "audioEncoders": [ { "name": "aac", "availability": "ONLINE" },
                     { "name": "libopus", "availability": "ONLINE" } ],
  "whisperModels": [ { "name": "base", "availability": "ONLINE" },
                     { "name": "large-v3", "availability": "STALE",
                       "lastSeenTime": "2026-08-05T00:41:11Z" } ],
  "downloadableWhisperModels": [ { "name": "base", "availability": "ONLINE" },
                                 { "name": "small", "availability": "ONLINE" } ],
  "supportsTrickplay": true,
  "supportsMarkerDetection": true,
  "onlineTaskCapacity": 4,
  "totalTaskCapacity": 6
}
```

A derived singleton. `availability` is `ONLINE` when at least one enabled, heartbeating worker reports the capability, and `STALE` when it is known only from a source that is not currently connected.

**Stale entries are included on purpose.** Unioning across online workers only meant that opening the settings page while the GPU tower happened to be rebooting made AV1 vanish from the picker — and an operator who then saved the form has silently reconfigured their ladder around a transient absence. Two sources contribute stale capabilities:

- **Persistent workers retain `capabilities`** while `OFFLINE` or `DISABLED`. Their identity outlives the process by definition (§9.1), so their last self-report is the best available evidence about a machine that is expected back.
- **Worker pools retain `last_known_capabilities`** from their most recent enrollment (§9.2). A Kubernetes pool scaled to zero overnight has no workers at all, and without this a nightly scale-down would erase every GPU capability from the UI at exactly the hour an operator is most likely to be tinkering.

Ephemeral workers that have deregistered contribute nothing directly — their resource is gone — which is why the pool carries the memory instead.

A settings UI should offer `STALE` options annotated with their `lastSeenTime` ("NVENC — last seen 40 minutes ago") rather than hiding them, and should refuse to hide a capability the *current configuration already depends on*. `?availability=ONLINE` returns the strict union for callers that genuinely want present capacity — a dashboard, or an autoscaler.

**Scheduling is unaffected.** Eligibility (§9.6.1) considers only online workers, so configuring a profile against a stale capability produces tasks that sit `QUEUED` with `scheduling_reason: NO_MATCHING_WORKER` until the worker returns. That is the correct outcome, and with stale entries present the UI can now explain it: the encoder exists, the machine holding it is offline.

### 7.6 WorkerSettings, ScanSettings, ImageCacheSettings, AuthSettings

```proto
message WorkerSettings {
  bool  enable_builtin_worker = 1;         // run a worker in the server process; default true
  int32 builtin_worker_max_tasks = 2;      // default 1
  google.protobuf.Duration lease_duration = 3;              // default 60s
  google.protobuf.Duration heartbeat_interval = 4;          // default 15s
  google.protobuf.Duration ephemeral_registration_ttl = 5;  // default 120s
  google.protobuf.Duration lease_poll_timeout = 6;          // long-poll cap, default 30s
  int32 max_lease_extensions = 7;   // 0 = unlimited
}

message ScanSettings {
  bool scan_on_startup = 1;                         // default true
  google.protobuf.Duration scan_interval = 2;       // 0 = no periodic scan; default 6h
  bool watch_filesystem = 3;                        // default false
  repeated string ignored_patterns = 4;             // default []; see §7.7
}

message ImageCacheSettings {
  string path = 1;                  // "" = <data dir>/images; otherwise a clean absolute path
  int64 max_size_bytes = 2;         // 0 = unlimited
  bool download_on_scan = 3;        // default true
  repeated Image.Type cached_types = 4;   // default [POSTER, BACKDROP, LOGO, STILL, PROFILE]
  bool allow_anonymous_images = 5;   // default true (§10.4)
}

message AuthSettings {
  // A duration or count of 0 or less below means "use the default", so a
  // partly filled row cannot switch lockout or the password minimum off.
  google.protobuf.Duration access_token_lifetime = 1; // default 1h
  google.protobuf.Duration refresh_token_lifetime = 2; // default 30d, sliding: each refresh extends the session
  google.protobuf.Duration delivery_token_lifetime = 3; // default 8h
  google.protobuf.Duration worker_token_lifetime = 4; // default 1h
  int32 min_password_length = 5; // default 8
  // Failed sign-ins per username before it is locked out; default 5. A source
  // address is locked after 4 times as many failures from it, across usernames.
  int32 max_failed_sign_in_attempts = 6;
  // How long a locked-out username or address is refused; default 15m. A
  // locked-out sign-in gets the same UNAUTHENTICATED error as a wrong password.
  google.protobuf.Duration sign_in_lockout_duration = 7;
  bool allow_api_keys = 8; // default true
}
```

### 7.7 Library

```proto
message Library {
  string id = 1; string display_name = 2 [(google.api.field_behavior) = REQUIRED];
  enum ContentType { CONTENT_TYPE_UNSPECIFIED = 0; MOVIES = 1; TV_SHOWS = 2; }
  ContentType content_type = 3 [(google.api.field_behavior) = REQUIRED,
                                (google.api.field_behavior) = IMMUTABLE];
  repeated string directories = 4 [(google.api.field_behavior) = REQUIRED];
  bool   enabled = 5;
  string metadata_language = 6;
  enum ScanState { SCAN_STATE_UNSPECIFIED = 0; IDLE = 1; SCANNING = 2; FAILED = 3; }
  ScanState scan_state = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_scan_time = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  string last_scan_operation_id = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.rpc.Status last_scan_error = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 item_count = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 metadata_pending_count = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

`content_type` is immutable; `directories` is replaced wholesale when in the `updateMask` (AIP-144). `POST /v1/libraries/{library}:scan` returns an `Operation` and also broadcasts on the `libraries/{id}` event topic. Scan metadata now includes `subtitlesImported` and `subtitlesExtracted` counters. After the files have been read, extracting embedded subtitles can take far longer than reading them did; `extractionVideosTotal` and `extractionVideosProcessed` say how many videos that step has to read and how many are done, and are 0 before it.

`item_count` is the number of movies or episodes that are not hidden. `metadata_pending_count` is how many of them are still waiting to be looked up (§4.1.1): those with `metadata_state = PENDING` that are not locked. While lookups run, the server publishes the library as this falls, at most about once a second, without holding back `SCAN_PROGRESS`; the etag does not change with it.

**What a scan reads.** Video files by extension, skipping names that begin with `.` and whatever `ScanSettings.ignored_patterns` matches. In a pattern `*` and `?` match within a name and `**` across names, in either case; a pattern with a `/` is matched against the path below the library directory, any other against each file and directory name. A movie's title and year come from its file or folder name; an episode needs a marker such as `S01E05`, `1x05`, or a number inside a `Season N` or `Specials` folder, and a file without one is left out. A symbolic link is followed only within the browse roots.

**A missing file is not a deletion.** If any of a library's directories cannot be read, or holds no media files although the catalog has items under it, the scan fails with `scan_state = FAILED` and `last_scan_error` set, and nothing is removed or hidden: an unmounted drive must not empty the library. Otherwise an item whose source file has gone is hidden from catalog reads, search, and continue watching, but keeps its ID, watch history, subtitles, and markers. It is restored if the file returns, or if the same title (the same movie, or the same episode of the same show) appears at a new path.

**Renamed and moved files.** A new file with the size and modification time of exactly one file that has gone is that file: its item takes the new path without being probed again, keeping everything, renditions included. (Among several alike, one of the same file name is chosen, else none.) For an episode the new name must give the same season and episode. A movie that was not matched is looked up again under its new name.

**Scans the server starts** (`ScanSettings`, §7.6). With `scanOnStartup` each enabled library is scanned when the server starts, and then whenever `scanInterval` has passed since its last scan; a library that has never been scanned is due at once. With `watchFilesystem` a change under a library is followed by a scan once the file has stopped changing for 30 s. A scan the server starts leaves a file written in the last 30 s until it has settled, so that one being copied is probed once; a scan asked for with `:scan` takes every file. A library the system will not watch (the watch limit, or a filesystem without change notification reporting an error) is scanned every 15 minutes, or every `scanInterval` if that is shorter. Changes to these settings apply without a restart. Network filesystems often report no changes made by other machines, so keep an interval for them.

With `MarkerSettings.autoDetectOnScan`, marker detection is queued for what a scan added or found changed.

### 7.8 StorageLocation and TranscodeProfile

`StorageLocation`: `display_name`, `path`, `enabled`, `is_default`, `reserved_bytes`, and output-only `state`, `capacity_bytes`, `available_bytes`, `used_bytes`, `rendition_count`. There is no `base_uri` — the server serves its own bytes.

Two more output-only fields exist to support automatic placement (§7.2.2): `pending_bytes`, the sum of `estimated_output_bytes` across jobs currently placed here that haven't finished, and `effective_available_bytes`, computed as `available_bytes − reserved_bytes − pending_bytes`. Both are informational — `ListStorageLocations` is how an admin UI explains *why* a job landed where it did — and neither is itself a capacity limit; only `available_bytes` reflects the filesystem.

`state` is `OK`, `DEGRADED` (reachable but reporting errors — repeated write failures, for instance), or `UNREACHABLE`. Only `OK` locations are placement-eligible (§7.2.2); `DEGRADED` and `UNREACHABLE` remain visible and their existing renditions remain servable, but the scheduler stops sending them new work.

`used_bytes` is the total size of the renditions, trickplay sheets and transcripts stored in the location and `rendition_count` how many renditions there are; how full the disk is follows from `capacity_bytes` and `available_bytes`. The storage location methods need `SERVER_MANAGE`. `ListStorageLocations` filters and sorts by `id` (the default), `displayName`, `path`, `enabled`, `isDefault`, `reservedBytes`, `createTime` and `updateTime`. `reserved_bytes` is not negative, and a blank `display_name` becomes the ID.

**The path.** It must be an existing directory inside the browse roots (§7.9.1) that the server can read and write, so with no browse roots no location can be created. The server stores and returns its canonical form, with symlinks resolved. Creating a location, or changing its path, is refused as follows; `validateOnly` applies the same rules and writes nothing.

| Path | Error |
|---|---|
| empty, relative, missing or not a directory | `INVALID_ARGUMENT` on `storageLocation.path` |
| outside the browse roots | `PERMISSION_DENIED` |
| not readable or writable | `FAILED_PRECONDITION` |
| a library directory, inside one, or containing one | `FAILED_PRECONDITION`, violation `NESTED_UNDER_LIBRARY` or `CONTAINS_LIBRARY` |
| the directory of another location | `ALREADY_EXISTS` |
| inside another location, or containing one | `FAILED_PRECONDITION`, violation `OVERLAPS_STORAGE_LOCATION` |

**The marker.** An unmounted drive leaves an empty, writable mount point, which output would silently fill. The server writes `{path}/.fractal-storage`, holding the location's ID, and a directory without it is `UNREACHABLE`. It is written only when a location is created, when its path changes, and on a **re-adopt**: an update whose `updateMask` is exactly `path`, which checks and marks the directory even if the path is unchanged. No other update looks at or writes to the disk unless it names a different path, so a location whose drive is gone can still be disabled. A path change leaves the old directory as it is.

**State.** The server probes every location, disabled ones too, at start, every 30 seconds and after writing its marker. A directory that is missing, lacks its marker or does not answer is `UNREACHABLE`, and nothing is written to it. One that has its marker but refuses a test write is `DEGRADED`; a full disk is not (it is a matter of capacity). Otherwise it is `OK`.

**The default.** At most one location has `is_default`. Setting it clears it on the previous one, which changes that one's `etag`. The server never picks one itself.

**Delete.** A location that holds renditions, trickplay sheets or transcripts, or that the settings name as the default under the `FIXED` placement policy, is `FAILED_PRECONDITION` (violation `STORAGE_LOCATION_IN_USE` or `DEFAULT_STORAGE_LOCATION`). Under another policy the settings' `defaultStorageLocationId` is cleared. The server removes its marker file and nothing else in the directory.

```proto
message StorageLocation {
  enum State {
    STATE_UNSPECIFIED = 0;
    OK = 1;
    DEGRADED = 2;
    UNREACHABLE = 3;
  }
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];
  string display_name = 2;
  string path = 3 [(google.api.field_behavior) = REQUIRED];
  bool enabled = 4;
  bool is_default = 5;
  int64 reserved_bytes = 6;
  State state = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 capacity_bytes = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 available_bytes = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 used_bytes = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 rendition_count = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 pending_bytes = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64 effective_available_bytes = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

`TranscodeProfile` gains a `kind`, splitting video and audio encoding into separate profiles:

```proto
message TranscodeProfile {
  string id = 1;            // client-assigned with ?id=; unique regardless of case
  string display_name = 2;  // a blank one becomes the ID
  string description = 3; bool enabled = 4;

  enum Kind { KIND_UNSPECIFIED = 0; VIDEO = 1; AUDIO = 2; }
  Kind kind = 15 [(google.api.field_behavior) = REQUIRED,
                  (google.api.field_behavior) = IMMUTABLE];

  VideoEncodeSpec video = 5;      // VIDEO only
  AudioEncodeSpec audio = 6;      // AUDIO only
  AudioTrackSelection audio_tracks = 16;   // AUDIO only
  PackagingSpec packaging = 7;
  // Lower than the profile: a picture narrower and lower than video's box, or an
  // audio track with fewer channels than audio.channels.
  bool skip_if_source_smaller = 8;
  bool skip_if_source_sdr = 18;   // VIDEO only

  // VIDEO only. What to do when the source is HDR and this rung is not.
  enum DynamicRangeHandling {
    DYNAMIC_RANGE_HANDLING_UNSPECIFIED = 0;
    PRESERVE   = 1;   // keep HDR10/HLG/DV; fails if the codec can't carry it
    TONEMAP    = 2;   // HDR → SDR, honouring tonemap_on_gpu
    PASSTHROUGH_OR_TONEMAP = 3;   // preserve when possible, else tonemap
  }
  DynamicRangeHandling dynamic_range_handling = 17;

  // Overrides Settings.transcoding.hardware_acceleration for this rung.
  HardwareAccelerationSettings hardware_acceleration_override = 9;

  // Matched against Worker.labels. Empty = any worker.
  map<string, string> worker_selector = 10;

  int32 rendition_count = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message AudioTrackSelection {
  enum Mode {
    MODE_UNSPECIFIED = 0;
    ALL          = 1;   // every audio stream in the source
    DEFAULT_ONLY = 2;   // the container's default track only
    BY_LANGUAGE  = 3;   // language_codes, in preference order
    ORIGINAL_PLUS_PREFERRED = 4;   // the original language plus language_codes
  }
  Mode mode = 1;
  repeated string language_codes = 2;   // BY_LANGUAGE / ORIGINAL_PLUS_PREFERRED
  int32 max_tracks = 3;                 // 0 = unbounded

  // Include commentary and descriptive tracks. Default false: a source with
  // four commentary tracks should not quadruple the audio encode by default.
  bool include_commentary = 4;

  // Downmix anything above this to stereo instead of preserving it. 0 = never.
  int32 max_channels = 5;
}
```

```proto
// Snapshot-able encoding parameters of a VIDEO profile (§7.8).
message VideoEncodeSpec {
  enum Codec {
    CODEC_UNSPECIFIED = 0;
    H264 = 1;
    HEVC = 2;
    AV1 = 3;
  }
  Codec codec = 1;
  string encoder = 2; // ffmpeg encoder, e.g. "libx264"; empty = server chooses
  // The box the output must fit in. Aspect ratio is kept and nothing is upscaled.
  int32 width = 3;
  int32 height = 4;
  int64 bitrate_bps = 5; // target; also the basis of estimated_output_bytes. Lowered for a source that justifies less (§8.5)
  int64 max_bitrate_bps = 6; // 0 = no cap
  optional int32 crf = 7; // set = constant quality instead of average bitrate
  string preset = 8; // "fast", "medium", "slow"; empty = encoder default
  string pixel_format = 9; // "yuv420p", "yuv420p10le"; empty = chosen from the source
  string profile = 10; // codec profile, e.g. "high"; empty = encoder default
  string level = 11; // e.g. "4.1"; empty = encoder default
  double max_frame_rate = 12; // 0 = keep the source rate
}

message AudioEncodeSpec {
  enum Codec {
    CODEC_UNSPECIFIED = 0;
    AAC = 1;
    OPUS = 2;
  }
  Codec codec = 1;
  string encoder = 2; // ffmpeg encoder, e.g. "libopus"; empty = server chooses
  int64 bitrate_bps = 3; // per output track
  int32 channels = 4; // 0 = keep the source layout
  int32 sample_rate_hz = 5; // 0 = keep the source rate
}

message PackagingSpec {
  // One fragmented MP4 per rendition addressed by byte range, instead of one file per segment.
  bool single_file_segments = 1;
}
```

A profile carries `video` or `audio`, never both. This is the change that makes multi-track audio expressible: an item's audio track set is a property of the *source*, not of a video rung, so a single `AUDIO` profile with `mode: ALL` applied to a job produces one `AudioRendition` per source stream, shared by every video rung in the manifest. Ladders and audio encoding also change on completely different schedules — adding a 1440p rung should not re-encode Japanese audio — and separating them means it doesn't.

`dynamic_range_handling` is the counterpart on the video side. `PRESERVE` is what an HDR rung needs, `TONEMAP` is what an SDR rung derived from an HDR source needs, and `PASSTHROUGH_OR_TONEMAP` is the ladder-authoring convenience that does the right thing per source. Whichever applies is recorded on the output as `VideoRendition.dynamic_range`, `source_dynamic_range`, and `tonemapped`, so the decision is legible afterward rather than reconstructed from the profile.

What workers do with it: an SDR source stays SDR whatever the setting. Preserving needs a 10-bit pixel format (the default when preserving) and, for H.264, a 10-bit profile. `PASSTHROUGH_OR_TONEMAP` preserves HDR in HEVC and AV1 and tonemaps for H.264, which players do not expect to be HDR. HDR10+ is kept as HDR10. Dolby Vision is kept by an ffmpeg whose libx265 or SVT-AV1 can; otherwise `PASSTHROUGH_OR_TONEMAP` and `TONEMAP` work from its HDR10, HLG or SDR base layer, and a source without one (profile 5) cannot be encoded.

Tasks store an immutable snapshot of the profile at creation, so profile edits never corrupt in-flight or historical work; affected titles flip to `PlaybackInfo.state = STALE`. The one part not fixed at creation is the hardware setting of a profile without an override (§7.5).

A profile is required to carry exactly one of `video` or `audio` — submitting both, or neither, is rejected with `INVALID_ARGUMENT` rather than guessed at. A ladder of N rungs is therefore N video profiles plus, typically, one audio profile referenced by every job: the audio encode is declared once instead of once per rung, so adding a 1440p rung to a ladder does not silently re-specify — or re-encode — the Japanese audio track.

`?id=` is required on `CreateTranscodeProfile`: there is no prefix to generate one from. The IDs `trickplay`, `transcript`, and `subtitles` are reserved (§10.1), in any case, as is any ID ending in `-a` and digits (§1.3); `CreateTranscodeProfile` rejects them with `INVALID_ARGUMENT`. An ID equal to an existing one in any case is `ALREADY_EXISTS`. `kind` is required and cannot change. A `VIDEO` profile has `video` and may not have `audio` or `audio_tracks`; an `AUDIO` profile has `audio`, may not have `video`, `dynamic_range_handling` or `skip_if_source_sdr`, and `audio_tracks` defaults to `{ mode: ALL }`. A blank `display_name` becomes the ID; an unset `dynamic_range_handling` on a `VIDEO` profile becomes `PASSTHROUGH_OR_TONEMAP`. Encoder names, presets, pixel formats, profiles and levels are passed to ffmpeg as arguments, so each is empty or letters, digits, `_` and `.`, starting with a letter or digit. A `hardware_acceleration_override` needs its `mode`, and follows the rule of §7.5 on decode and encode. `rendition_count` is 0 until renditions exist (§8). The `etag` changes with every edit, and also when a profile is deleted and created again under the same ID.

`GetTranscodeProfile` and `ListTranscodeProfiles` need `TRANSCODE_MANAGE`; create, update and delete need `SERVER_MANAGE`. The list filters and sorts by `id`, `displayName`, `kind`, `enabled`, `createTime` and `updateTime`, and sorts by `id` unless told otherwise.

**Seeded profiles.** On first start the server creates four video ladders and two audio profiles, and makes them all the defaults in `default_profile_ids` and `default_audio_profile_ids`. Only the H.264 profiles of 1080p and below and the two audio profiles are enabled, so a new server can encode without any configuration; as jobs leave disabled defaults out (§8.5), enabling one of the others is all it takes to use it. They are ordinary profiles: they can be edited or deleted, and a deleted one is not recreated. Deleting a profile removes its ID from `default_profile_ids` and `default_audio_profile_ids` in the same transaction.

Each video profile is `{size}-{ladder}`, such as `1080p-hevc-hdr`, and named likewise ("1080p HEVC HDR"). The bitrates are the target and the most, in Mb/s:

| Size | Box | `h264` | `hevc` | `hevc-hdr` | `av1-hdr` |
|---|---|---|---|---|---|
| `2160p` | 3840×2160 | 16 / 24 | 10 / 15 | 12 / 18 | 9 / 13.5 |
| `1080p` | 1920×1080 | 6 / 9 (enabled) | 4 / 6 | 5 / 7.5 | 3.5 / 5.25 |
| `720p` | 1280×720 | 3 / 4.5 (enabled) | 2 / 3 | 2.5 / 3.75 | 1.8 / 2.7 |
| `480p` | 854×480 | 1.2 / 1.8 (enabled) | 0.8 / 1.2 | 1 / 1.5 | 0.7 / 1.05 |

| Ladder | `dynamic_range_handling` | Pixel format, codec profile | `skip_if_source_sdr` |
|---|---|---|---|
| `h264` | `TONEMAP` | `yuv420p`, `high` | false |
| `hevc` | `TONEMAP` | `yuv420p`, `main` | false |
| `hevc-hdr`, `av1-hdr` | `PASSTHROUGH_OR_TONEMAP` | empty: 10 bits where HDR is kept | true |

`skip_if_source_smaller` is true for every size but `480p`, which every source gets (of an HDR ladder, every HDR source). No video profile names an encoder (the software one, or the GPU's under hardware acceleration), and all have preset `medium`, no CRF and per-segment files. The HDR ladders do not use `PRESERVE`, which would fail a source whose Dolby Vision signal ffmpeg cannot carry instead of keeping the HDR10 beneath it.

| ID | Display name | Encoding | `skip_if_source_smaller` |
|---|---|---|---|
| `aac-stereo` | AAC stereo | AAC (`aac`), 160 kb/s, 2 channels, 48 kHz | false |
| `aac-surround` | AAC 5.1 surround | AAC (`aac`), 384 kb/s, 6 channels, 48 kHz | true: tracks of fewer than 6 channels are skipped |

Both have `audio_tracks: { mode: ALL }`, so commentary is excluded.

### 7.9 Filesystem inspection

`filesystem` is a virtual resource — no Get, no List, no state, no ID — existing only as a namespace for four read-only custom methods that back directory pickers and path autocomplete.

| Method | HTTP |
|---|---|
| `BrowseFilesystem` | `GET /v1/filesystem:browse?path=&includeFiles=&includeHidden=` |
| `CompleteFilesystemPath` | `GET /v1/filesystem:complete?prefix=&limit=` |
| `ValidateFilesystemPath` | `GET /v1/filesystem:validate?path=&purpose=` |
| `ListFilesystemRoots` | `GET /v1/filesystem:listRoots` |

`:browse` returns `FilesystemEntry` records with `name`, `path`, `type`, `is_symlink`, `readable`, `writable`, `hidden`, `size_bytes`, `modify_time`, and `child_directory_count` (`-1` when not computed, so a tree UI can render a disclosure arrow without a second round trip). Directories sort before files, then case-insensitively.

`:complete` returns candidates plus a `commonPrefix` for shell-style tab completion. `:validate` takes `purpose` in `LIBRARY`, `STORAGE_LOCATION`, `IMAGE_CACHE`, and returns `exists`, `isDirectory`, `readable`, `writable`, `totalBytes`, `availableBytes`, a `suitability` of `OK`/`WARNING`/`ERROR`, and structured `issues` — including `NESTED_UNDER_LIBRARY`, which catches the genuinely destructive mistake of pointing transcoded output inside a scanned library and creating a scanner feedback loop.

A missing path is a `200` with `exists: false`, and validating writes nothing. `suitability` is the worst severity among the issues, `OK` if there are none:

| Code | Severity | When |
|---|---|---|
| `NOT_FOUND` | `ERROR` | the path does not exist |
| `NOT_A_DIRECTORY` | `ERROR` | |
| `NOT_READABLE` | `ERROR` | |
| `NOT_WRITABLE` | `ERROR` | `STORAGE_LOCATION`, `IMAGE_CACHE` |
| `NESTED_UNDER_LIBRARY` | `ERROR` | those two purposes: the path is a library directory or inside one |
| `CONTAINS_LIBRARY` | `ERROR` | those two purposes: a library directory is inside the path |
| `NESTED_UNDER_STORAGE_LOCATION` | `ERROR` | `LIBRARY`: the path is a storage location or inside one |
| `CONTAINS_STORAGE_LOCATION` | `ERROR` | `LIBRARY`: a storage location is inside the path |
| `ALREADY_STORAGE_LOCATION` | `WARNING` | `STORAGE_LOCATION`: the directory of a location, as when an edit form validates its own path |
| `OVERLAPS_STORAGE_LOCATION` | `ERROR` for `STORAGE_LOCATION`, `WARNING` for `IMAGE_CACHE` | inside a storage location or containing one |

All four need `SERVER_MANAGE`. `path` and `prefix` are absolute UTF-8 paths of at most 4096 bytes. A filesystem that does not answer in time (a dead network mount) is `UNAVAILABLE`, not an empty or missing result.

**Resolution.** A path is resolved one component at a time, as the operating system would: `..` goes up from where a symlink leads, not from the link. Nothing is looked at outside the browse roots and the directories leading to them, and a path that needs anything else is refused, so a name outside the roots that points into one is refused too. A root that is itself a symlink works by its configured and by its real path.

**Browse.** `path` in the response is canonical and `parentPath` is its parent, or `""` at a root. A missing directory is `NOT_FOUND`, something that is not a directory `INVALID_ARGUMENT`, and a directory the server cannot read `FAILED_PRECONDITION`. Without `includeFiles` only directories are listed; without `includeHidden`, names starting with `.` are left out, as are names that are not UTF-8. `totalSize` counts the entries after that. A link is listed with the `type` of its target, and sorts with it. A link that leaves the roots is listed even without `includeFiles`, as `OTHER`, not readable and with nothing about its target; a link that leads nowhere (a loop, a missing target) is `OTHER` and listed only with `includeFiles`. A link that does not answer in time, or that the request has stopped waiting for, is also listed even without `includeFiles`, as `OTHER` and not readable, since its type is unknown. A directory with more than 100,000 entries is `FAILED_PRECONDITION`. `childDirectoryCount` is `-1` for a directory with more than 1,000 entries, and once a request has examined 20,000 entries counting. Entries that do not answer are listed as unreadable rather than failing the request.

**Complete.** `prefix` is split after its last `/` into a directory and the start of a name, matched case-sensitively; hidden names match only a start beginning with `.`. A missing or unreadable directory gives no candidates, but one with more than 100,000 entries is `FAILED_PRECONDITION`, as in Browse. A candidate's `path` extends what was sent, and its `childDirectoryCount` is `-1`. `limit` is 20 by default and at most 100; `commonPrefix` is what all matches share, not just those returned, with a trailing `/` when the only match is a directory, and is `prefix` when nothing matches.

**ListRoots** has one entry per configured root, under its configured path. A root that is missing or does not answer is `OTHER` and not readable.

```proto
message FilesystemEntry {
  enum Type {
    TYPE_UNSPECIFIED = 0;
    DIRECTORY = 1;
    FILE = 2;
    OTHER = 3;
  }
  string name = 1;
  string path = 2;
  Type type = 3; // of the target, when the entry is a symlink
  bool is_symlink = 4;
  bool readable = 5;
  bool writable = 6;
  bool hidden = 7;
  int64 size_bytes = 8;
  google.protobuf.Timestamp modify_time = 9;
  int32 child_directory_count = 10; // -1 = not computed
}

// ValidateFilesystemPath (#46): GET /v1/filesystem:validate.
message ValidateFilesystemPathRequest {
  enum Purpose {
    PURPOSE_UNSPECIFIED = 0;
    LIBRARY = 1;
    STORAGE_LOCATION = 2;
    IMAGE_CACHE = 3;
  }
  string path = 1;
  Purpose purpose = 2;
}

message ValidateFilesystemPathResponse {
  enum Suitability {
    SUITABILITY_UNSPECIFIED = 0;
    OK = 1;
    WARNING = 2;
    ERROR = 3;
  }
  message Issue {
    string code = 1; // stable identifier, e.g. "NESTED_UNDER_LIBRARY"
    Suitability severity = 2;
    string message = 3;
  }
  bool exists = 1;
  bool is_directory = 2;
  bool readable = 3;
  bool writable = 4;
  int64 total_bytes = 5;
  int64 available_bytes = 6;
  Suitability suitability = 7;
  repeated Issue issues = 8;
}
```

#### 7.9.1 Security requirements

This is a remote directory-listing primitive and the most dangerous endpoint family in the API. Non-negotiable:

1. **`SERVER_MANAGE` only.** Never reachable with a delivery or worker token.
2. **Root allowlist configured outside the API** — config file, environment variable, or CLI flag. An API-configurable allowlist is not a boundary, because anyone who can widen it has already defeated it.
3. **Canonicalise, then authorise.** Resolve `..`, symlinks, and relative components to a real path *first*, then check containment. Checking the raw string is the classic traversal bug.
4. **Symlinks are not followed out of a root**; they are listed with `readable: false` and cannot be descended.
5. **Never return file contents.**
6. **Rate limited independently** of the general API limit: per user (an API key counts as its user), bursts of 60 refilled at 10 a second, over the four methods together. Beyond it, `RESOURCE_EXHAUSTED` with `Retry-After`.
7. **Bounded work.** Large directories paginate; `child_directory_count` is capped and returns `-1` past the cap.
8. **Errors do not leak existence.** Paths outside the roots return `PERMISSION_DENIED` whether or not they exist.

### 7.10 Backup, export, and import

Self-hosted users move servers. They rebuild a NAS, migrate from a laptop to a real box, restore from a snapshot that lost the database but not the media, or simply want their watch history to be theirs. Without an export path, every one of those is a total loss of everything the server accumulated that is *not* recoverable from the filesystem — watch history above all, but also uploaded subtitles, subtitle offsets someone tuned by hand, corrected markers, and the entire configuration.

```proto
message Export {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];   // ex_

  enum Scope {
    SCOPE_UNSPECIFIED = 0;
    SETTINGS = 1; LIBRARIES = 2; STORAGE_LOCATIONS = 3; TRANSCODE_PROFILES = 4;
    WORKER_CONFIG = 5; USERS = 6; WATCH_STATES = 7;
    SUBTITLES = 8; MARKERS = 9; CATALOG_METADATA = 10; TRANSCODE_HISTORY = 11;
  }
  repeated Scope scopes = 2 [(google.api.field_behavior) = REQUIRED];
  repeated string user_ids = 3;   // empty = all users, for USERS / WATCH_STATES

  // Include password hashes and API key hashes. SERVER_MANAGE only, defaults
  // false, and recorded on the resource so an archive's sensitivity is
  // knowable without opening it.
  bool include_credentials = 4;

  enum State { STATE_UNSPECIFIED = 0; RUNNING = 1; SUCCEEDED = 2; FAILED = 3; EXPIRED = 4; }
  State state = 5 [(google.api.field_behavior) = OUTPUT_ONLY];

  string format_version = 6 [(google.api.field_behavior) = OUTPUT_ONLY];  // "mediaserver-export-1"
  string content_path = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  int64  size_bytes = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  string sha256 = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  map<string, int64> record_counts = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.rpc.Status error = 11 [(google.api.field_behavior) = OUTPUT_ONLY];

  string created_by_user_id = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time   = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp complete_time = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp expire_time   = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
}

// One run of CreateImport (§7.10). Also the request body.
message Import {
  enum Mode {
    MODE_UNSPECIFIED = 0;
    MERGE = 1;
    REPLACE = 2;
  }
  enum State {
    STATE_UNSPECIFIED = 0;
    RUNNING = 1;
    SUCCEEDED = 2;
    FAILED = 3;
  }
  string id = 1 [(google.api.field_behavior) = IDENTIFIER]; // im_
  string source_uri = 2 [(google.api.field_behavior) = REQUIRED];
  Mode mode = 3 [(google.api.field_behavior) = REQUIRED];
  repeated Export.Scope scopes = 4; // empty = everything in the archive
  map<string, string> user_id_mapping = 5; // archive user ID -> local user ID
  bool validate_only = 6;
  State state = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  string format_version = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 matched_count = 9 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 unmatched_count = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated string unmatched_samples = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  map<string, int64> record_counts = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.rpc.Status error = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  string created_by_user_id = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp create_time = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp complete_time = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  // The accounts whose records the import reads.
  repeated ImportUser users = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
}

// An account of an archive, and whom it is here.
message ImportUser {
  enum Outcome {
    OUTCOME_UNSPECIFIED = 0;
    MATCHED = 1;   // its records go to local_user_id
    CREATED = 2;   // the USERS scope makes the account
    UNMATCHED = 3; // nothing of it is imported unless it is mapped
  }
  string archive_user_id = 1;
  string username = 2;
  Outcome outcome = 3;
  string local_user_id = 4;
}
```

| Method | HTTP | Permission |
|---|---|---|
| `CreateExport` | `POST /v1/exports` | `SERVER_MANAGE` |
| `GetExport` / `ListExports` | `GET /v1/exports[/{export}]` | `SERVER_MANAGE`; `GetExport` also the user of an export of their own data |
| `DeleteExport` | `DELETE /v1/exports/{export}` | `SERVER_MANAGE` |
| `GetExportContent` | `GET /v1/exports/{export}/content` | As `GetExport` |
| `ExportUserData` | `POST /v1/users/{user}:exportData` | Self, or `SERVER_MANAGE` |
| `CreateImport` | `POST /v1/imports` | `SERVER_MANAGE` |
| `GetImport` / `ListImports` | `GET /v1/imports[/{import}]` | `SERVER_MANAGE` |

`CreateExport` returns an `Operation` (§2.15 — fire-and-forget, minutes at most, nothing to prioritise or retry from a queue) whose response is the `Export`. The archive is zstd-compressed NDJSON, one file per resource type, plus the subtitle blobs, which are the only opaque bytes worth carrying. Exports expire and are deleted after 7 days; leaving an archive containing password hashes on disk indefinitely because someone clicked a button once is not acceptable.

**Media, renditions, and the image cache are never included.** They are large and reproducible: media is on the filesystem already, renditions regenerate from it, images re-download. An export is the irreplaceable half.

**Import matches on file path, not on ID.** This is the decision that makes migration actually work. A rebuilt server assigns new opaque IDs to everything, so an import that keyed on `m_7f3kq9` would reconnect nothing. Catalog-attached records — watch states, subtitles, markers — are instead matched to the destination catalog by library-relative source path, falling back to provider ID (`tmdb_id` + season/episode) when the path has changed. A show's watch state has no source file, so it is matched by the show's `tmdb_id`. Unmatched records are reported in the operation's metadata rather than dropped silently, so "412 of 418 episodes matched; 6 listed" is visible before anything is written.

```json
POST /v1/imports
{ "sourceUri": "…", "mode": "MERGE", "scopes": ["WATCH_STATES", "SUBTITLES", "MARKERS"],
  "userIdMapping": { "u_old123": "u_k91xa2" }, "validateOnly": true }
```

`mode` is `MERGE` (destination wins on conflict, new records added) or `REPLACE` (source wins within the listed scopes). `validateOnly: true` (§2.14) runs the whole match pass and reports what *would* happen, which is not optional for an operation this destructive. `userIdMapping` handles the case where accounts were recreated with different IDs — without it, a migration silently attributes one person's history to another, which is the worst possible failure mode for this feature.

`CreateImport` returns an `Operation`, matching export, whose response is the `Import`; this includes a `validateOnly` run. `sourceUri` is `https://`, `http://`, or `file://` naming a file inside the configured browse roots (§7.9.1), resolved to its real path before the check. Any other scheme is `INVALID_ARGUMENT`, and a `file://` path outside the roots is `PERMISSION_DENIED`. Private addresses are allowed here, unlike subtitle upload (§6.2): pulling an archive from the old server on the same network is the normal case, and the caller already holds `SERVER_MANAGE`.

An archive whose `format_version` implies a different major API version is rejected with `FAILED_PRECONDITION` rather than partially applied.

**The archive** is a tar inside zstd: `manifest.json`, an NDJSON file for each kind of record, and `subtitles/{track}`. `items.ndjson` and `shows.ndjson` say what each ID was (its library-relative path and `tmdb_id`). An import accepts only those names, only plain files, at most 1 GiB compressed, 4 GiB expanded and 200,000 files.

**Credentials** (`includeCredentials`) are password hashes, API key hashes, the TMDB key, and worker registration and pool token hashes.

**Users** are matched by `userIdMapping`, else by an equal ID, and never by name. `Import.users` lists each account whose records the import read and what became of it, so a client can offer a mapping after a `validateOnly` run. With the `USERS` scope one that matches nobody is created, unless its username is taken, which is reported for mapping. A created account without a password hash has none until it is given one. An imported owner becomes an `ADMIN`, and only the destination's owner may import into the owner's account.

**What each mode writes.** Neither deletes, except that under `REPLACE` the markers of a type the archive has for an item replace that item's markers of the type. Settings exist on every server, so `MERGE` only fills in a missing TMDB key; `REPLACE` applies them all but the image cache path. Libraries, storage locations and profiles are matched by ID and go through the same checks as their methods: what is refused (a directory that is not there, say) is reported in `unmatchedSamples` and left out, and a replaced storage location keeps its path. Catalog metadata carries locked (hand-edited) titles, seasons and episodes, and which `tmdb_id` each title was matched to, which is looked up again. Of transcode history only ended jobs travel, without their output.

`matchedCount` and `unmatchedCount` count the movies, episodes and shows that records refer to. An export of one's own data (`ExportUserData`, scopes `USERS` and `WATCH_STATES`, limited to libraries the user sees) may also be read and downloaded by that user; to anyone without `SERVER_MANAGE` every other export is `PERMISSION_DENIED`. `CreateExport` with `validateOnly` returns a finished operation whose response is the export that would be made. An expired export stays listed as `EXPIRED` until deleted; its content is gone.

### 7.11 Health and readiness

```
GET /healthz     → 200 "ok"                       (liveness, unauthenticated, unversioned)
GET /readyz      → 200 / 503 + JSON               (readiness, unauthenticated, unversioned)
GET /v1/health   → detailed component report      (SERVER_MANAGE)
```

`/healthz` and `/readyz` sit outside `/v1` deliberately. They are configured as literal strings in a Dockerfile `HEALTHCHECK`, a compose file, or a Kubernetes probe — by people who should never have to care what the API version is, and who will not update those strings when `/v2` ships.

**`/healthz` answers "is this process alive" and nothing else.** It touches no database, no disk, and no worker registry, and it returns `200 ok` as plain text with `Cache-Control: no-store`. This is the load-bearing property: a liveness probe that queries the database will restart the container every time the database is slow, turning a recoverable stall into a crash loop at exactly the wrong moment.

**`/readyz` answers "should traffic be routed here"** and does check dependencies: database reachable and migrated, configured storage locations mounted and writable, image cache path writable. It returns `503` with a JSON body naming the failing component while a migration runs, so a rolling deploy does not route to a server mid-schema-change.

```json
{ "ready": false, "checks": [
  { "name": "database", "status": "OK" },
  { "name": "migrations", "status": "RUNNING", "detail": "3 of 5" },
  { "name": "storage:ssd-cache", "status": "OK", "availableBytes": "412000000000" } ] }
```

There is one `storage:{id}` check for each enabled storage location, from its `state` (§7.8): `OK` is `OK`, `DEGRADED` is `DEGRADED`, `UNREACHABLE` is `FAILED`, so that one unmounted drive makes the server unready, and one not yet probed is `RUNNING`. `availableBytes` is given when the location is reachable, and never a path or an error.

While the database is migrating, and then while the operations that the last stop interrupted are being recovered (§2.15; an `operations` check reported as `RUNNING`), `/v1` methods answer `503`. A `DEGRADED` component still counts as ready. Components other than the database and its migrations are listed only once the migrations are done. A migration that fails stops the server.

```proto
message HealthCheck {
  enum Status {
    STATUS_UNSPECIFIED = 0;
    OK = 1;
    DEGRADED = 2;
    FAILED = 3;
    RUNNING = 4; // e.g. a migration in progress
  }
  string name = 1; // "database", "migrations", "operations", "storage:{id}", "imageCache"
  Status status = 2;
  string detail = 3;
  optional int64 available_bytes = 4;
}

// GetReadiness (#27): GET /readyz, 200 or 503. No request message (no parameters).
message Readiness {
  bool ready = 1;
  repeated HealthCheck checks = 2;
}

message QueueDepth {
  TranscodeTask.Type type = 1;
  string scheduling_reason = 2;
  int32 task_count = 3;
}

// GetHealth (#25): GET /v1/health. No request message (no parameters).
message Health {
  HealthCheck.Status status = 1 [(google.api.field_behavior) = OUTPUT_ONLY]; // worst of checks
  repeated HealthCheck checks = 2 [(google.api.field_behavior) = OUTPUT_ONLY]; // includes one per storage location
  google.protobuf.Duration database_latency = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 online_worker_count = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 offline_worker_count = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated QueueDepth queue_depths = 6 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 active_playback_session_count = 7 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 event_connection_count = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

`GET /v1/health` is the operator-facing view and requires `SERVER_MANAGE`: per-component status, database latency, per-storage-location free space, online and offline worker counts, queue depth by task type and `scheduling_reason`, active playback session count, and event-socket connection count. It is authenticated because that set is a detailed map of the deployment; the two unauthenticated probes deliberately expose no more than a boolean and a component name.

The `imageCache` check writes a file in the cache directory, or above it if it has yet to be made. `status` is the worst of the checks, in the order `OK`, `DEGRADED`, `RUNNING`, `FAILED`. Online workers are those connected, draining ones included; offline are the enabled ones that are not. Sessions count until they end. A figure that cannot be read is left at zero.

`GET /v1/serverInfo` remains the *client*-facing probe — a client checking whether the server is reachable and what it supports should read `serverInfo`, not `/healthz`.

### 7.12 Software updates

The server and its remote workers replace their own program with a newer release. A release is published as archives, a `SHA256SUMS` of them and `SHA256SUMS.sig`, an Ed25519 signature of that file by a key compiled into the program. Nothing is run that the signature does not cover, and the archive's name carries the version, so checksums signed for one release do not vouch for another.

```proto
message SoftwareUpdateSettings {
  bool install_automatically = 1;               // default true
  google.protobuf.Duration check_interval = 2;  // 1h to 7d, 0 = never check; default 6h
}

// The releases of Fractal as this server knows them, a singleton.
message SoftwareUpdate {
  enum State {
    STATE_UNSPECIFIED = 0; // not known: no check has found a release
    UP_TO_DATE = 1;
    AVAILABLE = 2;         // latest_version is not installed, and nothing is under way
    DOWNLOADING = 3;
    WAITING_FOR_IDLE = 4;  // downloaded
    RESTARTING = 5;
  }
  enum Blocker {           // why the server cannot install a release itself
    BLOCKER_UNSPECIFIED = 0; // nothing: it can
    NOT_A_RELEASE = 1;       // a development build, which also never checks
    CONTAINER = 2;           // upgrade the image
    NO_SIGNING_KEY = 3;      // built without a key to verify releases with
    NOT_WRITABLE = 4;        // the directory of the program is not writable
  }
  string current_version = 1 [(google.api.field_behavior) = OUTPUT_ONLY];
  string latest_version  = 2 [(google.api.field_behavior) = OUTPUT_ONLY]; // "" if not known
  string release_url     = 3 [(google.api.field_behavior) = OUTPUT_ONLY];
  State state            = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  Blocker blocker        = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_check_time = 6 [(google.api.field_behavior) = OUTPUT_ONLY]; // that succeeded
  google.rpc.Status error = 7 [(google.api.field_behavior) = OUTPUT_ONLY]; // of the last check or installation
}

// CheckForSoftwareUpdate (#212) and InstallSoftwareUpdate (#213) have no parameters.
message CheckForSoftwareUpdateRequest {}
message InstallSoftwareUpdateRequest {}
```

| Method | HTTP |
|---|---|
| `GetSoftwareUpdate` | `GET /v1/softwareUpdate` |
| `CheckForSoftwareUpdate` | `POST /v1/softwareUpdate:check` |
| `InstallSoftwareUpdate` | `POST /v1/softwareUpdate:install` |

All three need `SERVER_MANAGE` and return `SoftwareUpdate`.

```json
{
  "currentVersion": "v0.2.0",
  "latestVersion": "v0.3.0",
  "releaseUrl": "https://github.com/ringmaster217/fractal/releases/tag/v0.3.0",
  "state": "WAITING_FOR_IDLE",
  "lastCheckTime": "2026-08-04T17:32:00Z"
}
```

**When it checks and installs.** The server checks when it starts and then every `updates.checkInterval`. With `installAutomatically` it downloads a newer release and installs it once no playback session is unended and no operation is running or waiting. It does not wait for transcoding: tasks of the built-in worker go back to the queue, and remote workers carry on through the restart. `:check` checks at once. `:install` installs the release that is available without waiting to be idle, returning before it has done so; it is `FAILED_PRECONDITION` if there is no newer release or `blocker` says the server cannot. The server never moves to an older release. A server started with `--auto-update=false` installs only on `:install`, whatever the setting says.

**Installing.** The database is first copied to `<data dir>/backups` (the last two are kept), since migrations only go forward. The new program takes the old one's place, which is kept beside it with `.old` added, and the server shuts down as usual and starts again with the same arguments. A release that fails to start is not rolled back automatically.

**Containers.** The container image never replaces its own program: it reports releases, and is upgraded by pulling a newer image.

**Workers** run the server's version rather than the newest release. A remote worker reads `serverInfo.version` before it registers and every 5 minutes; when that is another release, newer or older, it finishes its tasks, taking no new ones, replaces its program and starts again. `--auto-update=false` turns this off. A server that is not a release build leaves its workers as they are.

---

## 8. Transcoding

### 8.1 Model

```
TranscodeJob                          one playable item
  ├─ TranscodeTask (AUDIO_RENDITION)  one audio profile × one source audio stream
  ├─ TranscodeTask (AUDIO_RENDITION)  …
  ├─ TranscodeTask (RENDITION)        one video profile applied to that item
  ├─ TranscodeTask (RENDITION)        …
  ├─ TranscodeTask (TRANSCRIPTION)    Whisper transcription of that item
  ├─ TranscodeTask (TRICKPLAY)        thumbnail sheets for that item
  └─ TranscodeTask (MARKER_DETECTION) credits analysis + intro fingerprint
```

A job is the unit users think about; a task is the unit of scheduling, leasing, progress, failure, and retry.

Tasks are generalised with a `type` discriminator rather than a family of parallel job hierarchies — one for transcoding, one for transcription, one for trickplay, one for marker detection. Each type is a different program run over the same source file, producing a different artifact, under identical lease, progress, retry, cancellation, and pinning semantics. `AUDIO_RENDITION` in particular is why audio was worth pulling out of the video rung (§4.1): as its own task type it fans out over source streams independently of the ladder, and one job's audio is encoded once rather than once per rung.

Transcription shares everything that matters with a rendition task: the same source file, the same queue, the same worker pool, the same lease and retry semantics, the same progress reporting, the same cancellation. Splitting it into a parallel `TranscriptionJob` hierarchy would duplicate the entire execution plane to model one field's worth of difference. The names `TranscodeJob` and `TranscodeTask` are retained despite covering non-transcode work, because a more precise name would cost more in churn elsewhere than the imprecision costs in confusion here.

### 8.2 TranscodeJob

```proto
message TranscodeJob {
  string id = 1;
  oneof source {
    string movie_id   = 2 [(google.api.field_behavior) = IMMUTABLE];
    string episode_id = 3 [(google.api.field_behavior) = IMMUTABLE];
  }
  ItemSummary source_summary = 4 [(google.api.field_behavior) = OUTPUT_ONLY];

  // May mix VIDEO and AUDIO profiles (§7.8); each expands to its own tasks.
  repeated string profile_ids = 5 [(google.api.field_behavior) = IMMUTABLE];
  bool include_transcription    = 6  [(google.api.field_behavior) = IMMUTABLE];
  bool include_trickplay        = 24 [(google.api.field_behavior) = IMMUTABLE];
  bool include_marker_detection = 25 [(google.api.field_behavior) = IMMUTABLE];
  // Optional at creation. If set, used as-is (still subject to the same
  // enabled + state=OK check applied during automatic placement — an
  // explicit choice can still fail with FAILED_PRECONDITION if the named
  // location isn't usable). If unset, resolved synchronously by the
  // placement policy (§7.2.2) and returned already populated in the create
  // response — never left empty and never resolved later, unlike
  // pinned_worker_id below. Immutable once set, by either path.
  string storage_location_id  = 7 [(google.api.field_behavior) = IMMUTABLE];

  // A rough estimate of total rendition size, computed at creation from each
  // included profile's target bitrate (lowered as the source limits it, §8.5)
  // × source duration, plus a small constant for trickplay and transcript
  // output. Used to rank storage locations during placement (§7.2.2) and
  // contributes to that location's pending_bytes until the job leaves
  // QUEUED/RUNNING. Not a guarantee — PlaybackInfo.total_size_bytes (§4.1) is
  // the measured figure afterward.
  int64 estimated_output_bytes = 26 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Assigned automatically by the scheduler the first time a task of this
  // job is leased by a worker (§9.6.2) — an optimization, not a client
  // input. Empty until the job has been claimed once; never accepted in a
  // request body (§2.17).
  string pinned_worker_id = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  // Convenience: true iff the pinned worker is currently enabled and
  // heartbeating (IDLE or BUSY). Meaningless while pinned_worker_id is empty.
  bool   pinned_worker_online = 9 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum State {
    STATE_UNSPECIFIED = 0;
    QUEUED = 1; RUNNING = 2; SUCCEEDED = 3; FAILED = 4; CANCELLED = 5;
  }
  State state = 10 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 priority = 11;   // -100..100, mutable while QUEUED

  int32 progress_percent     = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 task_count           = 13 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 succeeded_task_count = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 failed_task_count    = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 skipped_task_count   = 16 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.rpc.Status error = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  string batch_id   = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  string creator_id = 19 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 20 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp start_time  = 21 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp end_time    = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message ItemSummary {
  enum ItemType { ITEM_TYPE_UNSPECIFIED = 0; MOVIE = 1; EPISODE = 2; TV_SHOW = 3; }  // TV_SHOW: watch states only
  ItemType item_type = 1;
  string title = 2;      // "Arrival" / "Breaking Bad"
  string subtitle = 3;   // "" / "S01E05 · Gray Matter"
  string tv_show_id = 4; int32 season_number = 5; int32 episode_number = 6;
  Image  poster = 7;     // queue UIs render artwork without a catalog lookup
  google.protobuf.Duration duration = 8;
  int64  source_size_bytes = 9;
}
```

`progress_percent` is a duration-weighted mean over non-skipped tasks, documented as an estimate. There is no `PARTIALLY_SUCCEEDED`: any failed task makes the job `FAILED`, and `:retry` re-runs only the failures, keeping "everything needing attention" a single-predicate filter.

```
QUEUED ──► RUNNING ──► SUCCEEDED
   │           │  └───► FAILED ──► QUEUED   (via :retry)
   └───────────┴─────► CANCELLED ──► QUEUED (via :retry)
```

**Pinning** (`pinned_worker_id`) is an optimization the scheduler applies on its own, never something a client requests. It exists because there is no shared filesystem (§9.7): once some worker has pulled a job's multi-gigabyte source to run its first task, the server pins the job to that worker so its remaining renditions and transcription task are preferentially routed there too and can reuse the local copy, instead of every task independently re-downloading the source. A pin is a preference, never a lock — §9.6.2 has the exact mechanics and §9.6.3 its lifecycle.

### 8.3 TranscodeTask

```proto
message TranscodeTask {
  string id     = 1;
  string job_id = 2 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum Type {
    TYPE_UNSPECIFIED = 0;
    RENDITION        = 1;   // encode one video profile
    TRANSCRIPTION    = 2;   // Whisper transcription
    AUDIO_RENDITION  = 3;   // encode one audio profile against one source stream
    TRICKPLAY        = 4;   // thumbnail sheets
    MARKER_DETECTION = 5;   // credits analysis and intro fingerprinting
  }
  Type type = 3 [(google.api.field_behavior) = OUTPUT_ONLY];

  // RENDITION and AUDIO_RENDITION.
  string profile_id = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  string profile_display_name = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  // A snapshot taken when the job is created, except for hardware_acceleration:
  // without an override on the profile, it is the server's setting as it is now
  // while the task is QUEUED, and is fixed when the task is leased.
  ProfileSpec profile_spec = 6 [(google.api.field_behavior) = OUTPUT_ONLY];

  // AUDIO_RENDITION only: the MediaSource.audio.stream_index this task encodes.
  // One task per (profile × selected stream), so a failed Japanese track does
  // not fail the English one.
  int32 source_audio_stream_index = 27 [(google.api.field_behavior) = OUTPUT_ONLY];

  // TRANSCRIPTION only. Also an immutable snapshot, so changing the server's
  // model setting mid-queue does not retroactively rewrite what a task will do.
  TranscriptionSpec transcription_spec = 7 [(google.api.field_behavior) = OUTPUT_ONLY];

  // TRICKPLAY / MARKER_DETECTION. Snapshots, for the same reason.
  TrickplaySpec trickplay_spec = 28 [(google.api.field_behavior) = OUTPUT_ONLY];
  MarkerDetectionSpec marker_detection_spec = 29 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum State {
    STATE_UNSPECIFIED = 0;
    QUEUED = 1; LEASED = 2; RUNNING = 3;
    SUCCEEDED = 4; FAILED = 5; CANCELLED = 6; SKIPPED = 7;
  }
  State  state = 8 [(google.api.field_behavior) = OUTPUT_ONLY];
  string skip_reason = 9 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Why a QUEUED task is not running: NO_MATCHING_WORKER, WORKERS_BUSY,
  // MODEL_UNAVAILABLE, STORAGE_UNAVAILABLE, WAITING_IN_QUEUE.
  string scheduling_reason = 10 [(google.api.field_behavior) = OUTPUT_ONLY];

  Progress progress = 11 [(google.api.field_behavior) = OUTPUT_ONLY];

  VideoRendition    rendition_output       = 12 [(google.api.field_behavior) = OUTPUT_ONLY];  // RENDITION
  TranscriptSummary transcript_output      = 13 [(google.api.field_behavior) = OUTPUT_ONLY];  // TRANSCRIPTION
  AudioRendition    audio_rendition_output = 30 [(google.api.field_behavior) = OUTPUT_ONLY];  // AUDIO_RENDITION
  TrickplaySet      trickplay_output       = 31 [(google.api.field_behavior) = OUTPUT_ONLY];  // TRICKPLAY
  MarkerDetectionSummary marker_output     = 32 [(google.api.field_behavior) = OUTPUT_ONLY];  // MARKER_DETECTION
  string output_path = 14 [(google.api.field_behavior) = OUTPUT_ONLY];

  string assigned_worker_id = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  string lease_id           = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp lease_expire_time = 17 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Which tier of §9.6.2 the current or most recent lease was dispatched
  // under. Retained after the lease ends, so "was this job's pin actually
  // doing anything?" is answerable without pulling lease history.
  enum DispatchTier {
    DISPATCH_TIER_UNSPECIFIED = 0;
    PINNED_OWN = 1;   // leased by the job's own pinned worker
    UNPINNED   = 2;   // job has no pin; any eligible worker
    ASSISTED   = 3;   // leased by a worker other than the job's pin, helping out
  }
  DispatchTier dispatch_tier = 18 [(google.api.field_behavior) = OUTPUT_ONLY];

  int32 attempt_count = 19 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 max_attempts  = 20;
  google.rpc.Status error = 21 [(google.api.field_behavior) = OUTPUT_ONLY];
  string log_path = 22 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp start_time  = 24 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp end_time    = 25 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 26 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message TranscriptionSpec {
  TranscriptionSettings.WhisperModel model = 1;
  string custom_model_id  = 2;
  string language_code    = 3;
  bool   word_timestamps  = 4;
  TranscriptionSettings.ComputeType compute_type = 5;
  bool   vad_filter = 6;
  int32  beam_size = 7;
  TranscriptionSettings.Device device = 8;
}

message TrickplaySpec {
  google.protobuf.Duration interval = 1;
  repeated int32 widths = 2;
  string image_format = 3;
  int32  jpeg_quality = 4;
  int32  tile_columns = 5; int32 tile_rows = 6;
}

message MarkerDetectionSpec {
  repeated Marker.Type detect_types = 1;
  double min_confidence = 2;
  google.protobuf.Duration min_intro_duration = 3;
  google.protobuf.Duration max_intro_duration = 4;
  // Compute and upload an audio fingerprint for cross-episode intro
  // correlation (§6.7.1). Meaningless for movies, so false there.
  bool emit_fingerprint = 5;
}

message MarkerDetectionSummary {
  int32 markers_created = 1;
  int32 markers_skipped_manual = 2;   // a MANUAL marker of that type already existed
  bool  fingerprint_emitted = 3;
  bool  intro_detection_pending = 4;  // fingerprint stored, no sibling to correlate yet
}

message Progress {
  int32 percent = 1;
  google.protobuf.Duration processed_duration = 2;
  google.protobuf.Duration total_duration = 3;
  double speed_factor = 4;        // 1.0 == realtime; meaningful for both task types
  double frames_per_second = 5;   // RENDITION only
  int64  output_size_bytes = 6;
  google.protobuf.Timestamp estimated_end_time = 7;
}

// The profile as it was when the task was created (§7.8).
message ProfileSpec {
  TranscodeProfile.Kind kind = 1;
  VideoEncodeSpec video = 2; // VIDEO only
  AudioEncodeSpec audio = 3; // AUDIO only
  AudioTrackSelection audio_tracks = 4; // AUDIO only
  PackagingSpec packaging = 5;
  bool skip_if_source_smaller = 6;
  TranscodeProfile.DynamicRangeHandling dynamic_range_handling = 7; // VIDEO only
  HardwareAccelerationSettings hardware_acceleration = 8; // override, else server setting
  map<string, string> worker_selector = 9;
  google.protobuf.Duration segment_duration = 10;
  bool skip_if_source_sdr = 11; // VIDEO only
  // The most this source justifies as an average; video's bitrates are lowered
  // to fit it (§8.5). VIDEO only. 0 = no limit.
  int64 source_bitrate_limit_bps = 12;
}

message TranscriptSummary {
  string language_code = 1;
  double language_confidence = 2;
  string model = 3;
  string engine_version = 4;
  google.protobuf.Duration duration = 5;
  int32 segment_count = 6;
  int32 word_count = 7;
  bool has_word_timestamps = 8;
  int64 size_bytes = 9;
}
```

`LEASED` sits between `QUEUED` and `RUNNING`: a worker holds the task but has not reported first progress. It exists so an operator can distinguish "no worker has taken this" from "a worker took it and then went silent" — the two have completely different remedies, and collapsing them into `RUNNING` makes a wedged worker invisible.

Transcription and rendition tasks within a job have **no ordering dependency** and run in parallel across workers. Alignment depends on the transcript, but alignment is a separate `Operation` triggered after the fact (§6.4), so the job graph stays a flat fan-out.

### 8.4 Methods

| Method | HTTP |
|---|---|
| `CreateTranscodeJob` | `POST /v1/transcodeJobs` |
| `BatchCreateTranscodeJobs` | `POST /v1/transcodeJobs:batchCreate` |
| `GetTranscodeJob` / `ListTranscodeJobs` | `GET /v1/transcodeJobs[/{transcodeJob}]` |
| `UpdateTranscodeJob` | `PATCH /v1/transcodeJobs/{transcodeJob}?updateMask=priority` |
| `DeleteTranscodeJob` | `DELETE /v1/transcodeJobs/{transcodeJob}` |
| `CancelTranscodeJob` / `RetryTranscodeJob` | `POST /v1/transcodeJobs/{transcodeJob}:cancel` / `:retry` |
| `PurgeTranscodeJobs` | `POST /v1/transcodeJobs:purge` |
| `GetTranscodeTask` / `ListTranscodeTasks` | `GET /v1/transcodeJobs/{transcodeJob}/tasks[/{task}]` |
| `CancelTranscodeTask` / `RetryTranscodeTask` | `POST /v1/transcodeJobs/{job}/tasks/{task}:cancel` / `:retry` |

All need `TRANSCODE_MANAGE`, and a job for an item of a library the caller cannot see is `NOT_FOUND`.

- **Priority** can change only while the job is `QUEUED`; nothing else of a job can.
- **Cancel** stops what has not finished: a job or task that is cancelled already stays so, and one that has finished is `FAILED_PRECONDITION` (violation `WRONG_STATE`, as for the next two).
- **Retry** takes a `FAILED` or `CANCELLED` job or task and queues what failed or was cancelled again, with its attempts counted afresh.
- **Delete** removes a job in any state, and a worker that holds one of its tasks loses the lease. **Purge** removes only finished jobs that match the filter. Neither touches renditions already made. Deleting an item deletes its jobs.
- **Lists.** Jobs filter and sort by `state`, `priority`, `progressPercent` and the times, and filter by `id`, `movieId`, `episodeId`, `batchId`, `creatorId`, `pinnedWorkerId` and `storageLocationId`; the newest come first unless told otherwise. Tasks filter by `id`, `type`, `state`, `profileId`, `assignedWorkerId` and `attemptCount`, and come in the order of their job.

### 8.5 Queueing

```json
POST /v1/transcodeJobs
{
  "movieId": "m_7f3kq9",
  "profileIds": ["1080p-h264", "720p-h264", "480p-h264", "aac-stereo"],
  "includeTranscription": true,
  "includeTrickplay": true,
  "includeMarkerDetection": true,
  "transcriptionOverride": { "model": "LARGE_V3", "wordTimestamps": true },
  "priority": 10,
  "requestId": "1b4e28ba-2fa1-11d2-883f-0016d3cca427"
}
```

```json
{
  "id": "j_p3k7", "state": "QUEUED", "taskCount": 8,
  "storageLocationId": "ssd-cache",
  "estimatedOutputBytes": "14201048576",
  "pinnedWorkerId": ""
}
```

No `storageLocationId` in the request: it is resolved by automatic placement (§7.2.2) and comes back already set. For a source with English and Japanese audio, eight tasks are created eagerly: three `RENDITION` (one per video profile), two `AUDIO_RENDITION` (`aac-stereo` × two selected source streams), one `TRANSCRIPTION`, one `TRICKPLAY`, one `MARKER_DETECTION` — all `QUEUED` and unpinned. Audio fan-out is computed at creation from the profile's `AudioTrackSelection` against the probed source, so `task_count` is known up front and the progress denominator never moves. `transcriptionOverride` snapshots into the task's `transcription_spec`. There is no field to request a worker pin — `pinnedWorkerId` stays empty until some worker leases one of these tasks, at which point the scheduler assigns it (§9.6.2); storage placement and worker pinning are resolved on entirely different timelines for exactly the reason given in §7.2.2.

A caller that wants a specific disk still can:

```json
{ "movieId": "m_7f3kq9", "profileIds": ["1080p-h264"], "storageLocationId": "archive-hdd" }
```

Convenience forms:

- `POST /v1/movies/{movie}:transcode` — same body minus the source.
- `POST /v1/movies/{movie}:transcribe` — a job containing only a transcription task.
- `POST /v1/transcodeJobs:batchCreate` — explicit list, atomic, max 1000 (AIP-233).
- `POST /v1/tvShows/{tvShow}:transcode`, `POST /v1/tvShows/{tvShow}/seasons/{season}:transcode`, `POST /v1/movies:transcode` — server-side fan-out with `skipExisting`, `seasonNumbers`, `filter`, `validateOnly`. Created jobs share a `batch_id`; the inline response caps at 100 and the full set is retrieved by `?filter=batchId = "…"`.

**What a job holds.**

- With no `profileIds` a job takes the default video and audio profiles, leaving out disabled ones. A disabled profile named in the request is `FAILED_PRECONDITION` (violation `PROFILE_DISABLED`), and an unknown one `INVALID_ARGUMENT`.
- A job's tasks are made, listed and leased in this order: the audio renditions, the video renditions from the smallest picture (width × height of the profile) to the largest, then transcription, trickplay and marker detection. An item can so be played as early as possible. Video profiles of one size keep the order they were named in; `profileIds` on the job is as requested.
- An `include…` flag left unset follows its `…_by_default` setting, and is off while the feature is disabled in settings. A flag set in the request wins.
- A profile with `skip_if_source_smaller` is `SKIPPED` (`SOURCE_SMALLER_THAN_PROFILE`) when the source is narrower and lower than the profile's box, so that a 1920×800 film still gets its 1080p rung. An audio profile's task is skipped likewise for each track with fewer channels than the profile's `channels`; 0 channels, on either side, skips nothing.
- A video profile with `skip_if_source_sdr` is `SKIPPED` (`SOURCE_NOT_HDR`) when the source is SDR.
- A rendition is not given more bits than the source justifies. Each video task carries `source_bitrate_limit_bps`: the source's video bitrate × the codec factor of the profile ÷ that of the source × 1.25 × s^1.5, and at least 100 kb/s. s is how much the picture is shrunk to fit the profile's box (1 if it is not), so a rung with fewer pixels than the source gets their share to the power of 0.75 and a ladder stays spaced. The codec factor is the bits needed for the same quality: H.264 1, HEVC and VP9 0.67, AV1 0.5, VC-1 and WMV3 1.2, MPEG-4 part 2 and older WMV 1.4, MPEG-2 2, any other 1. The source's video bitrate is the stream's, unless the file does not give it or gives more than the whole file averages; it is then the file's average less the audio bitrates it does give. Below 50 kb/s it counts as unknown and the limit is 0. Where the limit is lower than what the profile aims for (`bitrate_bps`; without one two thirds of `max_bitrate_bps`; without either a guess from the box), the worker lowers `bitrate_bps` and `max_bitrate_bps` by the same factor, and gives constant quality with no cap a cap of 1.5 × the limit. The task's `video` stays the profile's, so a limited rendition is not `STALE`. Audio is not limited.
- Commentary and descriptive tracks are known by their title. When `BY_LANGUAGE` matches no track, the default track is encoded, so that no rendition is silent.
- A request that leaves nothing to do is `FAILED_PRECONDITION` (violation `NOTHING_TO_DO`). A job whose tasks are all skipped is `SUCCEEDED` at once.
- Placement failures (§7.2.2) carry the violation `NO_STORAGE_LOCATION`, or `STORAGE_LOCATION_UNAVAILABLE` for a named or fixed location. A location that unfinished jobs are placed on cannot be deleted (`STORAGE_LOCATION_IN_USE`).

**Fan-outs** make all their jobs or none. An item with nothing to do gets none. `skipExisting` leaves out of each job what is already queued, running or made, and what would only be skipped. With `validateOnly` the response is what would be created; `batchId` then names nothing.

Fan-out requires server-side expansion rather than `batchCreate` because the client cannot enumerate the episode set atomically, and the set can change between the read and the write.

---

## 9. Transcode workers

### 9.1 Model and the two classes

The API server owns the queue and the scheduling policy. Workers pull leases and execute. The built-in worker registers through the same interface as a remote one, so there is exactly one execution path to test.

| | `PERSISTENT` | `EPHEMERAL` |
|---|---|---|
| Identity | Admin-defined name and ID, created up front | Server-assigned at registration |
| Credential | One registration token bound to that worker | Pool enrollment token, shared by all replicas |
| Instances per credential | **Exactly one live at a time** | Many, bounded by `pool.max_workers` |
| Resource lifetime | Permanent; survives disconnection as `OFFLINE` | Deleted after `registration_ttl` without heartbeat |
| Intended for | A NAS box, a GPU tower, a Mac mini under a desk | Kubernetes deployments, spot instances, autoscaled pools |
| Stats | Accumulate across restarts | Discarded with the worker; rolled up to the pool |

The distinction is fundamentally about **whether identity outlives the process**. A persistent worker is a machine an operator has opinions about: they named it, they want its labels stable so `worker_selector` targets it, they want to see it listed as `OFFLINE` when its host is down rather than silently vanishing, and they want its lifetime statistics. An ephemeral worker is an interchangeable unit of capacity, and listing forty dead pods from last Tuesday would be pure noise.

### 9.2 WorkerPool

```proto
message WorkerPool {
  string id = 1; string display_name = 2 [(google.api.field_behavior) = REQUIRED];
  bool   enabled = 3;

  // Returned in full exactly once, at create and at :rotateEnrollmentToken.
  string enrollment_token = 4 [(google.api.field_behavior) = OUTPUT_ONLY];
  string enrollment_token_prefix = 5 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp enrollment_token_expire_time = 6;

  int32 max_workers = 7;                       // 0 = unlimited
  google.protobuf.Duration registration_ttl = 8;
  map<string, string> default_labels = 9;      // applied to workers enrolling here
  int32 default_max_concurrent_tasks = 10;

  int32 active_worker_count = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  int32 lifetime_worker_count = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  WorkerStats aggregate_stats = 13 [(google.api.field_behavior) = OUTPUT_ONLY];

  // Capabilities reported by the most recent worker to enroll here, retained
  // after every replica is gone. A pool scaled to zero overnight would
  // otherwise erase its accelerators from /v1/transcodeCapabilities (§7.5).
  WorkerCapabilities last_known_capabilities = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_enrollment_time = 18 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 16 [(google.api.field_behavior) = OUTPUT_ONLY];
}
```

A pool exists so a Kubernetes deployment has exactly one secret to mount, one place to cap capacity, and one place to set the labels every replica inherits. Rolling the credential for an entire fleet is `:rotateEnrollmentToken` rather than N per-worker operations. There is no storage-access configuration on a pool — every replica talks to the server over HTTP regardless (§9.7).

| Method | HTTP |
|---|---|
| `CreateWorkerPool` | `POST /v1/workerPools?id=gpu-pool` |
| `GetWorkerPool` / `ListWorkerPools` | `GET /v1/workerPools[/{workerPool}]` |
| `UpdateWorkerPool` | `PATCH /v1/workerPools/{workerPool}` |
| `DeleteWorkerPool` | `DELETE /v1/workerPools/{workerPool}?force=true` |
| `RotateEnrollmentToken` | `POST /v1/workerPools/{workerPool}:rotateEnrollmentToken` |

Rotation accepts `graceSeconds`, during which the previous token still enrolls, so a rolling restart does not strand replicas. Deleting a pool with live workers requires `force=true` and drains them: they finish what they hold, are given nothing more, and expire once they stop calling.

### 9.3 Worker

```proto
message Worker {
  string id = 1 [(google.api.field_behavior) = IDENTIFIER];
  string display_name = 2;

  enum Class { CLASS_UNSPECIFIED = 0; PERSISTENT = 1; EPHEMERAL = 2; }
  Class  worker_class = 3 [(google.api.field_behavior) = IMMUTABLE];
  string pool_id = 4 [(google.api.field_behavior) = IMMUTABLE];   // EPHEMERAL only

  // True only for the server's own in-process worker (§9.7). It uses direct
  // disk I/O internally, but is otherwise an ordinary worker: it registers,
  // leases, and completes tasks through the same worker-plane methods.
  bool is_builtin_worker = 5 [(google.api.field_behavior) = OUTPUT_ONLY];

  enum State {
    STATE_UNSPECIFIED = 0;
    REGISTERING = 1;   // registered, no heartbeat yet
    IDLE = 2;          // connected, no leases
    BUSY = 3;          // holding at least one lease
    DRAINING = 4;      // finishing current leases, accepting no new ones
    OFFLINE = 5;       // heartbeat lapsed (PERSISTENT only; EPHEMERAL is deleted)
    DISABLED = 6;      // administratively excluded from scheduling
  }
  State state = 6 [(google.api.field_behavior) = OUTPUT_ONLY];
  bool  enabled = 7;

  WorkerCapabilities capabilities = 8 [(google.api.field_behavior) = OUTPUT_ONLY];  // self-reported
  map<string, string> labels = 9;
  int32 max_concurrent_tasks = 10;
  int32 active_task_count = 11 [(google.api.field_behavior) = OUTPUT_ONLY];
  repeated string active_lease_ids = 12 [(google.api.field_behavior) = OUTPUT_ONLY];
  // Jobs currently pinned to this worker (§9.6.2), regardless of state.
  int32 pinned_job_count = 13 [(google.api.field_behavior) = OUTPUT_ONLY];

  string version = 14 [(google.api.field_behavior) = OUTPUT_ONLY];
  string hostname = 15 [(google.api.field_behavior) = OUTPUT_ONLY];
  string ip_address = 16 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp register_time = 17 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp last_heartbeat_time = 18 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp expire_time = 19 [(google.api.field_behavior) = OUTPUT_ONLY];  // EPHEMERAL
  WorkerStats stats = 20 [(google.api.field_behavior) = OUTPUT_ONLY];

  google.protobuf.Timestamp create_time = 21 [(google.api.field_behavior) = OUTPUT_ONLY];
  google.protobuf.Timestamp update_time = 22 [(google.api.field_behavior) = OUTPUT_ONLY];
  string etag = 23 [(google.api.field_behavior) = OUTPUT_ONLY];
}

message WorkerCapabilities {
  repeated Accelerator accelerators = 1;
  repeated string video_encoders = 2;    // "libx264", "h264_nvenc", "libsvtav1"
  repeated string audio_encoders = 3;
  repeated string whisper_models = 4;    // locally present: "base", "large-v3"
  // Models the worker fetches when a task first needs one; empty when its
  // downloads are off.
  repeated string downloadable_whisper_models = 15;
  bool   supports_rendition = 5;
  bool   supports_transcription = 6;
  bool   supports_audio_rendition = 12;
  bool   supports_trickplay = 13;
  bool   supports_marker_detection = 14;
  int32  cpu_count = 7;
  int64  memory_bytes = 8;
  string platform = 9;                   // "linux/amd64"
  string ffmpeg_version = 10;
  string worker_version = 11;
}

message Accelerator {
  HardwareAccelerationSettings.Backend backend = 1;
  string device = 2;
  string name = 3;                       // "NVIDIA GeForce RTX 4070"
  repeated string encode_codecs = 4;
  repeated string decode_codecs = 5;
  int32  max_sessions = 6;
}

message WorkerStats {
  int64 tasks_succeeded = 1; int64 tasks_failed = 2; int64 leases_expired = 3;
  google.protobuf.Duration total_processing_time = 4;
  google.protobuf.Duration total_media_duration = 5;   // source seconds processed
  double average_speed_factor = 6;
  int64  bytes_written = 7;
}
```

Capabilities are **self-reported and advisory**. The server uses them for scheduling but never trusts them for authorization — a worker claiming NVENC it does not have gets tasks it will fail, which the retry path handles, and that is the whole consequence.

### 9.4 Administrative worker methods

| Method | HTTP | Notes |
|---|---|---|
| `CreatePersistentWorker` | `POST /v1/workers?id=w_gpu-tower` | Returns the worker plus its `registrationToken`, once |
| `GetWorker` / `ListWorkers` | `GET /v1/workers[/{worker}]` | |
| `UpdateWorker` | `PATCH /v1/workers/{worker}` | `display_name`, `labels`, `enabled`, `max_concurrent_tasks` |
| `DeleteWorker` | `DELETE /v1/workers/{worker}?force=true` | Requires drain or `force` |
| `RotateWorkerToken` | `POST /v1/workers/{worker}:rotateRegistrationToken` | `PERSISTENT` only |
| `DrainWorker` | `POST /v1/workers/{worker}:drain` | Admin or the worker itself |
| `ResumeWorker` | `POST /v1/workers/{worker}:resume` | Leaves `DRAINING`/`DISABLED` |
| `ListWorkerLeases` | `GET /v1/workers/{worker}/leases` | |

The worker's ID is exactly what `?id=` gives. A connected worker that has not drained can only be deleted with `force=true`. The built-in worker cannot be deleted; it is turned off in the settings.

`POST /v1/workers` accepts only `worker_class: PERSISTENT`. Ephemeral workers cannot be created administratively — they come into existence only by enrolling against a pool, which is the point of the class.

### 9.5 Worker-plane methods

Called by workers, authenticated with enrollment/registration tokens or worker tokens. Accepted **only** on these paths.

| Method | HTTP | Credential |
|---|---|---|
| `RegisterWorker` | `POST /v1/workers:register` | Registration or enrollment token, in body |
| `Heartbeat` | `POST /v1/workers/{worker}:heartbeat` | Worker token |
| `LeaseTask` | `POST /v1/workers/{worker}:leaseTask` | Worker token |
| `ExtendLease` | `POST /v1/workers/{worker}/leases/{lease}:extend` | Worker token |
| `CompleteLease` | `POST /v1/workers/{worker}/leases/{lease}:complete` | Worker token |
| `FailLease` | `POST /v1/workers/{worker}/leases/{lease}:fail` | Worker token |
| `ReleaseLease` | `POST /v1/workers/{worker}/leases/{lease}:release` | Worker token |
| `Deregister` | `POST /v1/workers/{worker}:deregister` | Worker token |

**Registration**

```json
POST /v1/workers:register
{
  "token": "wet_8f1a2b9c…",
  "workerClass": "EPHEMERAL",
  "displayName": "transcoder-7d9f4-x2k1",
  "hostname": "transcoder-7d9f4-x2k1",
  "capabilities": {
    "accelerators": [ { "backend": "NVENC", "device": "0", "name": "NVIDIA L4",
                        "encodeCodecs": ["h264","hevc","av1"], "maxSessions": 8 } ],
    "videoEncoders": ["libx264","libx265","h264_nvenc","hevc_nvenc"],
    "whisperModels": ["base","large-v3"],
    "downloadableWhisperModels": ["base","small","large-v3"],
    "supportsRendition": true, "supportsTranscription": true,
    "cpuCount": 16, "memoryBytes": "68719476736", "platform": "linux/amd64"
  },
  "maxConcurrentTasks": 2,
  "requestId": "…"
}
```

```json
{
  "worker": { "id": "w_e7d9f4x2", "workerClass": "EPHEMERAL", "poolId": "gpu-pool", "state": "REGISTERING" },
  "workerToken": "wtk_2f9a…",
  "workerTokenExpiresIn": "3600s",
  "heartbeatInterval": "15s",
  "leaseDuration": "60s",
  "leasePollTimeout": "30s"
}
```

**Single instance per persistent token.** Registering with a persistent worker's registration token while a live session exists returns `ALREADY_EXISTS`. If the incumbent's heartbeat has already lapsed, the new registration takes over silently, its leases are requeued (each counting as an attempt), and the old worker token is invalidated. `"takeover": true` forces takeover even against a live incumbent — necessary because a hard-killed process leaves a session the server still believes is healthy, and an operator restarting a worker should not have to wait out the heartbeat timeout. Takeover is logged.

For ephemeral enrollment, the pool's `max_workers` is enforced at registration with `RESOURCE_EXHAUSTED`, which a Kubernetes deployment surfaces as a crash-looping pod rather than silent over-provisioning. Replicas past their `registration_ttl` do not count. Enrolling in a disabled pool is `FAILED_PRECONDITION`, and an unknown or expired token `UNAUTHENTICATED`. A registration clears any drain left from the session before.

**Heartbeat** carries liveness, current state, held lease IDs, and any capability changes; it returns a possibly-rotated worker token, updated intervals, and server-side directives such as `drainRequested`. Piggybacking control on the heartbeat means a worker needs no inbound connectivity — important for workers behind NAT and for pods with no ingress.

A session lapses after three heartbeat intervals of silence: a persistent worker then shows `OFFLINE`, and an ephemeral one is deleted once `registration_ttl` has passed, its leases counting as attempts. The server does not hold the time it was itself down against a worker. A worker token lasts `auth.workerTokenLifetime`; a heartbeat hands out a new one when less than half of that remains, and the old one stays valid until it would have expired, so a lost response does not cut the worker off. `:deregister` returns anything still held to the queue without consuming an attempt.

**Leasing** is pull-based with long-polling. It fills each request with the tasks whose source the worker already holds, and otherwise by walking the three dispatch tiers defined in §9.6.2 — the worker's own pinned backlog, then unpinned work, then unclaimed tasks on jobs pinned to someone else:

```proto
message TaskLease {
  message Input {
    string url = 1;
    int64 size_bytes = 2;
    string source_path = 3; // informational only; never open it
    string source_id = 4; // opaque; tasks with the same one read the same bytes
  }
  message Output {
    string upload_url_prefix = 1;
    string expected_layout = 2;
  }
  string id = 1; // l_
  string worker_id = 2;
  string job_id = 3;
  string task_id = 4;
  TranscodeTask.DispatchTier dispatch_tier = 5;
  TranscodeTask task = 6;
  Input input = 7;
  Output output = 8;
  google.protobuf.Timestamp lease_expire_time = 9;
  google.protobuf.Duration heartbeat_interval = 10;
}
```

```json
POST /v1/workers/w_e7d9f4x2:leaseTask
{ "maxTasks": 1, "wait": "30s", "acceptTypes": ["RENDITION", "TRANSCRIPTION"],
  "heldSourceIds": ["m_8c1f.58201948160.1754300000000000"] }
```

Returns up to `maxTasks` leases (one if unset, at most 16), or an empty list after `wait` elapses; `wait` is capped at `leasePollTimeout`, and without it the call does not wait. Pull-based dispatch is chosen over push because it needs no inbound connectivity to the worker, it makes capacity self-regulating (a saturated worker simply stops asking), and it degrades correctly during a scale-up storm: fifty starting pods poll, they do not stampede a scheduler that has to track fifty sockets.

```json
{
  "leases": [{
    "id": "l_9f2a7c",
    "workerId": "w_e7d9f4x2",
    "jobId": "j_4kd82m",
    "taskId": "t_a1",
    "dispatchTier": "PINNED_OWN",
    "task": { "type": "RENDITION", "profileId": "1080p-h264", "profileSpec": { } },
    "input": {
      "url": "/v1/transcodeJobs/j_4kd82m/tasks/t_a1/input",
      "sizeBytes": "58201948160",
      "sourcePath": "/mnt/media/movies/Arrival (2016)/Arrival.2016.2160p.mkv",
      "sourceId": "m_8c1f.58201948160.1754300000000000"
    },
    "output": {
      "uploadUrlPrefix": "/v1/transcodeJobs/j_4kd82m/tasks/t_a1/output/",
      "expectedLayout": "1080p-h264/"
    },
    "leaseExpireTime": "2026-08-05T01:12:44Z",
    "heartbeatInterval": "15s"
  }]
}
```

`input.sourcePath` is informational only — useful for logging and display — and must never be treated as a locally accessible filesystem path. The worker's only sanctioned way to read source bytes is `input.url` (§9.7, §10.5). `dispatchTier` mirrors what is stored on the task afterward as `TranscodeTask.dispatch_tier`.

`input.sourceId` is an opaque name for the bytes of the source: tasks with the same one, whatever their jobs, read the same file, and a file that a scan finds changed gets a new one. `heldSourceIds` lists the sources a worker has on disk, wholly or in part, or is about to fetch for a task it holds; their tasks are given first (§9.6.2). It takes at most 64 IDs of at most 200 bytes, and an ID the server does not know is ignored.

**Lease lifecycle.** A lease expires at `leaseExpireTime` unless extended. `:extend` doubles as the progress report:

```json
POST /v1/workers/w_e7d9f4x2/leases/l_9f2a7c:extend
{ "progress": { "percent": 34, "processedDuration": "2366s", "speedFactor": 3.8,
                "framesPerSecond": 91.1, "outputSizeBytes": "1774063616" } }
```

Combining the two is deliberate: a worker that is making progress is by definition alive, and a separate keepalive could succeed while the encode is wedged. An expired lease returns `ABORTED`, the task is requeued with `attempt_count` incremented, and the worker must abandon its output — which is why output is written to a per-attempt staging prefix and only promoted at `:complete`.

A lease that is not held — expired, released, taken back, its task cancelled, or never given — is `ABORTED` on `:extend`, `:complete`, `:fail` and `:release`. `attempt_count` counts the attempts used up, by `:fail`, expiry or a lost worker; a task goes to `FAILED` when it reaches `max_attempts`. A lease may be extended `workers.maxLeaseExtensions` times (0 = unlimited); the next `:extend` takes the task back, using an attempt. Leases that were live when the server stopped get a full `leaseDuration` again when it starts.

`:complete` carries the output of the task's own type, and marks the task `SUCCEEDED`. It reports the produced rendition or transcript. `:fail` supplies a `google.rpc.Status` and a `retryable` flag; non-retryable failures (unsupported codec, corrupt source) skip remaining attempts. `:release` returns the task to the queue **without** consuming an attempt — the correct response to `SIGTERM` on a spot instance, where nothing went wrong and the work should simply move.

For a `RENDITION` or `AUDIO_RENDITION` task the output must have been finalized under the same lease (§10.5), else `:complete` is `FAILED_PRECONDITION`. `segmentDurations` lists every segment in order. The worker reports what only it can know (codec, size of the picture, frame rate, dynamic range, channels, sample rate); the server fills in the rest: profile, storage location, size, bitrate (from size and duration), and for audio the language, label and default flags of the source stream.

**Shutdown.** On `SIGTERM` a worker calls `:drain`, finishes or releases its leases, then `:deregister`. An ephemeral worker's resource is deleted at deregistration; a persistent one transitions to `OFFLINE`.

### 9.6 Scheduling

#### 9.6.1 Eligibility

A task is dispatchable to a worker only when all hold:

1. Worker is `IDLE` or `BUSY`, `enabled`, and below `max_concurrent_tasks`.
2. `worker_selector` on the profile (`RENDITION` only) is a subset of the worker's `labels`.
3. For `RENDITION`: the worker reports an encoder for the target codec; and, if the effective hardware mode is `REQUIRED`, an accelerator in `allowed_backends` supporting that codec. A profile with `dynamic_range_handling: PRESERVE` additionally requires an encoder that can carry the source's dynamic range.
4. For `TRANSCRIPTION`: `supports_transcription`, and the task's model is present in `whisper_models` or `downloadable_whisper_models`.
5. For `AUDIO_RENDITION`: `supports_audio_rendition` and the target audio encoder.
6. For `TRICKPLAY`: `supports_trickplay`. Effectively universal — it is one low-resolution decode pass — so it is a capability flag only so a specialised worker can opt out.
7. For `MARKER_DETECTION`: `supports_marker_detection`.
8. Granting the lease would exceed neither `max_concurrent_tasks` nor `max_concurrent_jobs` (§7.2). A task held back only by these caps reports `WAITING_IN_QUEUE`.

Eligibility is evaluated against **currently online** workers only. `/v1/transcodeCapabilities` (§7.5) reports stale capabilities so a UI can explain an unschedulable task, but a stale capability never makes a task dispatchable — an offline worker cannot take a lease.

Matching is on what the worker reports. A rendition needs an ffmpeg encoder for the codec (the profile's `encoder`, when it names one), and `supports_rendition`. The hardware mode is the one in the task's `profile_spec`, and counts as `DISABLED` for a codec left out of a non-empty `hardware_codecs`: `DISABLED` needs a software encoder, `REQUIRED` — like `PREFERRED` without `allow_software_fallback` — an allowed accelerator that encodes the codec, and `PREFERRED` takes either. For `PRESERVE` with an HDR source, hardware H.264 does not qualify, and Dolby Vision needs libx265 or SVT-AV1.

A task whose output goes to a storage location (all but `MARKER_DETECTION`) also waits while that location is disabled, not `OK`, or out of space beyond its reserve.

`scheduling_reason` is worked out when a `QUEUED` task is read, the first of these that applies: `STORAGE_UNAVAILABLE`; `MODEL_UNAVAILABLE`, when connected workers transcribe but none holds the model or can download it; `NO_MATCHING_WORKER`, when no connected, enabled worker that is not draining could run it; `WAITING_IN_QUEUE`, when the server's caps hold it back or a capable worker has a free slot; otherwise `WORKERS_BUSY`.

There is no filesystem-reachability check. Since every remote worker reaches every storage location identically over HTTP (§9.7), location is never an eligibility concern — only capability is.

#### 9.6.2 Job pinning and dispatch order

A `TranscodeJob` is pinned to a worker automatically, by the scheduler, the moment the first task belonging to that job is leased — never by a client, and there is no method that sets or requests one. Pinning exists specifically because there is no shared filesystem: once a worker has pulled a job's multi-gigabyte source to run one task, the server prefers to keep that job's remaining tasks — other renditions, the transcription task — on the same worker, so they reuse the local copy instead of each independently re-downloading the source. Because pinning is discovered from where the source already landed rather than decided in advance, there is nothing for a client to get right or wrong: it is a pure optimization, invisible unless you go looking at `pinned_worker_id`. A pin is also only ever a preference, never a lock — an idle worker may still help finish a pinned job it doesn't own, at the cost of paying for its own redundant download.

A pin is of one job, but several jobs may read one file. So before anything else, the server gives a worker the tasks whose source it says it holds (`heldSourceIds`, §9.5), whatever their job's pin or priority: a worker finishes what is queued for its file before it downloads another, even one with a job of a higher priority. Eligibility and the caps apply to these tasks as to any other, and they are ordered among themselves as below. The built-in worker reads sources in place, holds none, and so takes the queue in the order below alone.

Otherwise, every call to `:leaseTask` fills up to `maxTasks` by walking three tiers in order, applying eligibility (§9.6.1) within each and, within a tier, ordering by `priority desc, create_time asc` — the same order used for job dispatch generally:

| Tier | Candidate tasks |
|---|---|
| 1 — **Own pinned work** | Tasks belonging to jobs already pinned to the requesting worker |
| 2 — **Unpinned work** | Tasks belonging to jobs with no pin yet |
| 3 — **Assisted work** | `QUEUED` tasks belonging to jobs pinned to a *different* worker |

The task that establishes a job's pin is necessarily dispatched under Tier 2, since no pin exists yet at the moment that particular lease decision is made — granting it is what creates the pin, not a consequence of one already existing. Concretely: as part of the same transaction that moves a leased task to `LEASED`, the server sets the job's `pinned_worker_id` to the requesting worker, but **only if it is still empty** at that instant — a compare-and-set, not a plain write. This is what keeps the assignment correct when several workers poll `:leaseTask` concurrently against the same still-unpinned job: whichever lease grant commits first wins the pin, and any other concurrent grant for a different task of that same job simply finds the field already set and proceeds as ordinary Tier-2 or Tier-3 dispatch instead. Losing that race costs a worker nothing but the Tier-1 preference on that one task — never correctness.

`TranscodeTask.dispatch_tier` reflects this precisely: `UNPINNED` on the pin-establishing task itself, and `PINNED_OWN` or `ASSISTED` on every task of that job leased afterward, depending on whether the same worker or a different one claims it. A job whose profiles amount to a single task still gets pinned when that task is claimed — there is no locality benefit left to capture, but recording it costs nothing and keeps the invariant simple: `pinned_worker_id` becomes non-empty exactly when a worker has touched the job.

If a job ends up pinned to a worker that fails eligibility for some of its other tasks — say the pinned worker lacks the encoder for one rendition profile, or lacks the transcription model — those specific tasks simply never dispatch to it under Tier 1. They remain `QUEUED` and reach other eligible workers through Tier 3 instead, exactly as if the job had never been pinned for their purposes.

#### 9.6.3 Pin lifecycle

`pinned_worker_id` is entirely server-managed. No method sets, clears, or overrides it, and it is silently ignored if present in a request body, per the standard handling of `OUTPUT_ONLY` fields (§2.17). It starts empty at job creation and is written exactly once by the compare-and-set in §9.6.2 — but it does not necessarily stay fixed for the rest of the job's life.

Pinning to an `EPHEMERAL` worker happens routinely — whichever autoscaled pod happens to claim a job's first task ends up dedicated to the rest of it — but that worker's ID is permanently gone once it deregisters. Jobs pinned to an ephemeral worker are therefore automatically unpinned the moment that worker deregisters or its registration expires, both clearing the phantom reference and letting the job's remaining tasks establish a fresh pin with whichever worker claims the next one. Deleting a `PERSISTENT` worker (`DeleteWorker`) likewise clears any pins referencing it. A persistent worker merely going `OFFLINE` on a lapsed heartbeat does **not** clear the pin — it is expected to reconnect, and Tier 3 covers the gap until it does.

A pin survives `:retry`: if a job's failed tasks are retried, they retry against whatever pin the job already has, since the locality benefit — and possibly the worker's own cached copy of the source — is still worth preferring.

`GET /v1/transcodeJobs?filter=pinnedWorkerId = "w_gpu01"` lists a worker's current backlog; `Worker.pinned_job_count` surfaces the same count on the worker resource for admin UIs. Both are read-only windows onto a decision the scheduler already made, not controls.

Undispatchable tasks — no eligible worker at all, in any tier — stay `QUEUED` with a `scheduling_reason`, which is what makes "why is nothing running?" answerable from the API rather than from server logs.

### 9.7 Content transfer

Every remote worker reads source media and writes rendition and transcript output exclusively through the HTTP task-I/O endpoints in §10.5. There is no shared-filesystem worker mode.

This is a deliberate simplification, not an omission. A shared-filesystem mode requires the server and every remote worker to agree on mount points, permissions, and path syntax, and to tolerate a worker's writes becoming visible mid-transcode to anything else reading the same directory — the library scanner in particular, which would otherwise need to be taught to ignore in-progress renditions. That is exactly the class of bug that is easy to introduce and hard to reproduce, because it depends on two independently configured, independently operated systems staying in sync. Requiring HTTP for every remote worker removes the category entirely: the server is the sole writer of its own storage locations, and a worker's only view of media is the byte stream the API hands it — nothing to mismap, nothing to race.

The cost is explicit and accepted: source media is transferred once per worker that touches a job, and a worker's local disk temporarily holds a copy of whatever it is currently processing. Pinning and held sources (§9.6.2) exist to bound this cost — a worker downloads a source once and reuses its own local copy for every task that reads it. The copy is the worker's own: the server only learns of it from `heldSourceIds` when asked for work, and never tracks or manages it as a resource.

**The built-in worker is the one exception**, and it sits outside this concern rather than violating it: when `WorkerSettings.enable_builtin_worker` is `true`, the server runs a worker in its own process, and that worker reads and writes storage-location paths directly on the same disk the server itself uses. There is no second system to coordinate with, so there is nothing to get out of sync. It still registers, leases, extends, and completes tasks through the exact same worker-plane methods as any remote worker; it is visible in `ListWorkers` with `is_builtin_worker: true`; and it participates in pinning and tiering identically. Its ID is `w_builtin`, which no other worker may take, and it needs no token. It follows `WorkerSettings` as they change: turning it off releases what it holds.

---

## 10. Content delivery

Everything here returns bytes, not JSON, and is exempt from §2's JSON conventions.

### 10.1 DASH manifests and segments

```
GET  /v1/movies/{movie}/dash/manifest.mpd
GET  /v1/movies/{movie}/dash/{path=**}
GET  /v1/episodes/{episode}/dash/manifest.mpd
GET  /v1/episodes/{episode}/dash/{path=**}
HEAD (same paths)
```

On-disk layout under a storage location. The rendition directories are also the shape of `{path}`:

```
{storageLocation.path}/{itemId}/
├── 1080p-h264/{init.mp4, seg-00001.m4s, …}        video: {profile}/
├── 720p-h264/…
├── 480p-h264/…
├── aac-stereo-a1/{init.mp4, seg-00001.m4s, …}     audio: {profile}-a{streamIndex}/
├── aac-stereo-a2/…
├── trickplay/320/{sheet-0.jpg, sheet-1.jpg, …}    trickplay/{width}/; index.json is made on read
└── transcript/…
```

`{streamIndex}` is the rendition's `source_stream_index`. Subtitle originals are not here; they live in the server's data directory (§6.1). Because profile IDs name directories, `trickplay`, `transcript`, and `subtitles` are reserved (§7.8).

An item's jobs are placed independently (§7.2.2), so its output may sit on more than one storage location, each with its own `{itemId}/` directory. Each rendition records its own `storage_location_id` (§4.1) — the server tracks the same for trickplay sets and transcripts — and delivery resolves every file through that record. `PlaybackInfo.storage_location_id` reports only the newest rendition's location.

The manifest is served from **inside** the same `dash/` prefix as the segments it references, so every `SegmentTemplate` and `BaseURL` in the MPD uses plain relative URLs and resolves correctly whether the server is reached over localhost, a LAN IP, Tailscale, or a reverse-proxied hostname.

| Requirement | Detail |
|---|---|
| **Range requests** | `Accept-Ranges: bytes`, correct `206` with `Content-Range`, `416` on unsatisfiable. Mandatory — it is how `single_file_segments` works and how players seek |
| **Conditional requests** | `ETag` and `Last-Modified` everywhere; honour `If-None-Match` / `If-Modified-Since` with `304` |
| **Caching** | Segments and `init.mp4`: `private, max-age=31536000, immutable`, under URLs that carry `?v={revision}`. Manifest: `private, max-age=60, must-revalidate` |
| **Content types** | `.mpd` → `application/dash+xml`; `.m4s` → `video/iso.segment`; `.mp4` → `video/mp4`; `.vtt` → `text/vtt` |
| **CORS** | Configurable origins, `Access-Control-Expose-Headers: Content-Length, Content-Range, Date`, `OPTIONS` preflight. dash.js reads these |
| **Path safety** | `{path}` canonicalised and confined to the item's directory on the rendition's storage location; `..`, absolute paths, and symlink escapes rejected with `403` before disk access |
| **No directory listing** | A directory request returns `404`, never an index |

**The manifest is generated on read**, not stored. This is what makes a partially transcoded item playable — with three of five rungs done it advertises three `Representation` elements, and the fourth appears on the next fetch. It does more work still: it injects a text `AdaptationSet` per enabled subtitle track, with the track's `TimingAdjustment` already applied to the generated WebVTT, so changing a subtitle offset takes effect on the next manifest fetch with no reprocessing of anything.

It also assembles, on read:

- **Audio `AdaptationSet`s per language**, with `@lang`, a `Role` of `main`, `alternate`, `commentary`, or `description`, and `Label` from `display_label`. A set holds one source track in one codec and number of channels, so a language has more than one when it has a commentary, a second track, a second codec or a surround mix beside stereo, which are not interchangeable. Of a track's sets, fewer channels come first, so that a player that takes the first plays stereo. The role is `commentary` or `description` when the source track's title says so; otherwise the first track of a language, the default one before the others, is `main` and the rest are `alternate`. Because audio is produced independently of the video ladder (§4.1), every video `Representation` plays against every audio one, and a player switching language does not switch rung.
- **Video `AdaptationSet`s** by codec and dynamic range, since a player cannot switch across either: HDR before SDR, then AV1, HEVC, H.264.
- **Dynamic-range signalling** on video sets: correct `@codecs` strings, plus the `EssentialProperty` and `SupplementalProperty` descriptors for HDR10, HLG, and Dolby Vision. An SDR rung tonemapped from HDR is signalled as plain SDR — it *is* SDR — with the provenance available on `VideoRendition.tonemapped` for a UI that wants to say so.
- **An image `AdaptationSet` for trickplay** (§6.8) when a set exists, so players implementing DASH-IF trickplay get scrubber thumbnails with no client-side work.

Chapters and markers are deliberately **not** injected into the manifest. Both are small, both are mutable without reprocessing, and both are wanted by UI code that has the item resource in hand already — putting them in the MPD would mean re-fetching a manifest to notice that someone corrected an intro boundary.

**URLs carry a revision.** Re-encoding a `STALE` rung writes to the same paths, so without help a browser holding year-long `immutable` segments would play the old bytes. Each rendition and trickplay set has a revision that goes up when its files are replaced, and the manifest and trickplay `index.json` append `?v={revision}` to the URLs they emit (alongside `token` when there is one). Paths on disk and in routes do not change.

Segments are listed with `SegmentTemplate` and `SegmentTimeline`. A rendition made with `single_file_segments` is one `media.mp4`, listed with `SegmentList` byte ranges, and a manifest holding one declares the `isoff-main` profile rather than `isoff-live`.

`{path}` serves `{rendition}/init.mp4`, `{rendition}/media.mp4` and `{rendition}/seg-NNNNN.m4s`; anything else is `404`. A rendition on a storage location that cannot be reached is left out of the manifest, and when none can be the manifest is `503`.

Manifest generation also applies the caller's ACL: a manifest never advertises a rendition or subtitle the caller cannot fetch.

Requesting a manifest for an item with zero completed renditions returns `409 Conflict`.

### 10.2 Delivery authorization

Delivery accepts either `Authorization: Bearer <access token | API key>`, or `?token=<delivery token>` for clients that cannot set headers. Either way the request is attributed to a `PlaybackSession` (§5.6) — see below.

Delivery tokens are issued by `:createPlaybackSession`, whose request and response are given in §5.6.1. The token is scoped to one item, read-only, short-lived, rejected on every JSON endpoint and every other item, and **genuinely revocable**: revocation is `POST /v1/playbackSessions/{id}:terminate`. A leak exposes one title, not the library or the account, and only for at most as long as it takes someone to notice it in `ListPlaybackSessions`. The generated manifest propagates the token onto its relative segment, subtitle, and trickplay URLs when the request carried one, so the player needs no awareness of the scheme.

**Every media request belongs to a session.**

| Credential presented | Session |
|---|---|
| `?token=dt_…` | The session that token was issued for |
| Bearer + `X-Playback-Session: ps_…` | The named session, which must belong to the caller |
| Bearer alone | An `IMPLICIT` session created on first segment (§5.6.3) |

Each request updates that session's `last_activity_time`, `bytes_delivered`, `segment_count`, and observed `current_video_profile_id`. A request whose session is `TERMINATED`, `ENDED`, or `EXPIRED` returns a bare `401` — §10 endpoints carry no JSON envelope, so the reason is available from the session resource and from the `PLAYBACK_TERMINATED` event (§11.5), not from the failing byte request.

Two consequences worth stating: there is no unmetered path to the bytes, so concurrent-stream limits and bandwidth accounting cannot be sidestepped by a client that simply doesn't call `:createPlaybackSession`; and killing a stream is immediate at the next segment fetch — within one segment duration — rather than at token expiry hours later.

`PlaybackInfo.manifest_path` deliberately carries no token — embedding one would put an expiring secret inside every cached `Movie` response.

### 10.3 Subtitle delivery

```
GET /v1/movies/{movie}/dash/subtitles/{subtitle}.vtt      (referenced by the manifest)
GET /v1/movies/{movie}/subtitles/{subtitle}/content        (direct fetch)
```

Both serve WebVTT by default, converted on read from whatever format was ingested, with `TimingAdjustment` applied. `/content` additionally accepts:

- `format` — `WEBVTT` (default), `SRT`, `ORIGINAL`
- `applyTiming` — default `true`; `false` returns original cue times, which is what a subtitle editor wants
- `encoding` — always UTF-8 on output regardless of what was ingested

Serving with a `private, max-age=60` cache header rather than `immutable`: unlike segments, a subtitle's rendered bytes change whenever its offset does.

### 10.4 Transcripts, images, logs

```
GET /v1/movies/{movie}/transcript/content?format=JSON|VTT|SRT|TEXT
GET /v1/movies/{movie}/trickplay/{width}/index.json
GET /v1/movies/{movie}/trickplay/{width}/{sheet}.jpg
GET /v1/images/{image}?size=w342
GET /v1/exports/{export}/content
GET /v1/transcodeJobs/{job}/tasks/{task}/log
```

Trickplay sheets are `image/jpeg` or `image/webp`, `Cache-Control: private, max-age=31536000, immutable`, under URLs that carry `?v={revision}` (a sheet is rewritten only by a new task, which raises the set's revision, §10.1), and authorised exactly like segments — bearer or delivery token for the same item. `index.json` is `application/json`, cached `private, max-age=60, must-revalidate`, but is served under §10 rules, meaning a bare status and no error envelope, because the player fetching it is the same code that fetches sheets. An unknown `{width}` returns `404`; widths are not generated on demand, since a thumbnail set is a batch artifact and rendering one at request time would reintroduce exactly the on-read encoding §1.1.1 rejects.

Export archives are `application/zstd`, range-capable so a 200 MB archive resumes, authorised as `GetExport` (§7.10), and 404 once the export has expired.

Images: `size` accepts `w92`, `w154`, `w185`, `w342`, `w500`, `w780`, `w1280` and `original` (the default), and never enlarges; variants are generated on first request and cached. `Cache-Control: public, max-age=31536000, immutable` is safe because IDs are content-addressed. Images are served as JPEG, or PNG where transparency matters; there is no format negotiation in v1. No credential is needed while `image_cache.allow_anonymous_images` is on, which is the default, because `<img>` tags cannot set headers. With it off, the request needs a bearer or delivery token and otherwise gets a bare `401`, so a client fetches images with `fetch` and its token.

Task logs are `text/plain`, range-capable for tailing, and require `TRANSCODE_MANAGE`.

### 10.5 Worker task I/O

The sole transfer mechanism for every remote worker (§9.7) — there is no other sanctioned way for a worker to read source media or deliver output. Authenticated with a worker token, and authorized only for tasks the worker currently holds a live lease on.

```
GET /v1/transcodeJobs/{job}/tasks/{task}/input
POST /v1/transcodeJobs/{job}/tasks/{task}/output/{path=**}
POST /v1/transcodeJobs/{job}/tasks/{task}/output:finalize
```

`input` streams the source file with full range support, so a worker resumes an interrupted download rather than restarting a 58 GB transfer. A worker keeps a downloaded input for the other tasks with the same `input.sourceId`, of this job or another: it downloads it once, even for tasks that run together, and removes it once no task is reading it and another source has to be downloaded. It names what it keeps in `heldSourceIds` so that those tasks come to it first (§9.6.2). An `input.url` works only while its lease does, so a download cut short with its task is carried on under another task's URL. `POST` to `output/{path}` uploads one output file, is idempotent per path, and accepts `Content-MD5` for integrity. Uploads land in a per-attempt staging prefix; `:finalize` atomically promotes the staged set into place and is what makes a lease expiry mid-upload harmless — a requeued attempt cannot leave half-written segments where a player might find them.

Both are gated on lease liveness: once a lease expires or is released, further I/O for that task returns `ABORTED`, and a worker that lost its lease cannot corrupt the output of the worker that replaced it. A task that does not exist is `NOT_FOUND`.

An upload path is plain and relative — no `..`, no hidden or empty segments — and must be part of the output of the task's type:

| Task type | Files |
|---|---|
| `RENDITION`, `AUDIO_RENDITION` | `init.mp4` and `seg-00001.m4s`, `seg-00002.m4s`, …; or one `media.mp4` |
| `TRICKPLAY` | `{width}/sheet-{n}.jpg` or `.webp` |
| `TRANSCRIPTION` | `transcript.json` |

The response to an upload is `{ "path", "sizeBytes" }`. `:finalize` takes an optional `files` list (`path`, `sizeBytes`), which the staged set must then match exactly, and returns `{ "fileCount", "sizeBytes" }`. It refuses (`FAILED_PRECONDITION`) an incomplete set, such as a rendition with a gap in its segments. It gives the lease a fresh term, can be repeated under the same lease, and closes it to further uploads.

The path `task.log` is not output: it is the task's log, served by `GET …/log`, replaced by each upload and at most 8 MiB. Every task type may upload it. A task with no log is `NOT_FOUND` there.

---

## 11. Real-time events

### 11.1 Rationale

A transcode queue emits meaningful updates every few hundred milliseconds while running and nothing for hours while idle, so any fixed poll interval is simultaneously too slow for a progress bar and too chatty for an idle server. One WebSocket carries job and task progress, worker fleet changes, scan progress, catalog changes, watch-state sync, and settings changes.

Polling remains fully supported and is correct for scripts and CLI tools.

### 11.2 Connecting

```
POST /v1/events:createTicket        → { "ticket": "et_9f2a…", "expireTime": "…" }
GET  /v1/events:subscribe?ticket=et_9f2a…      (Upgrade: websocket)
```

Single-use, 60-second ticket, consumed at upgrade, inheriting the issuing user's permissions. Clients that can set headers connect with a bearer token directly. Optional query parameters: `topics` (initial subscriptions, saving a round trip) and `lastSequence` (resumption).

### 11.3 Frame format

```json
{
  "sequence": "1042",
  "time": "2026-08-04T17:31:02.412Z",
  "topic": "transcodeJobs/j_4kd82m",
  "type": "PROGRESS",
  "resourceType": "TranscodeTask",
  "resourceId": "t_a1",
  "payload": {
    "jobId": "j_4kd82m", "taskId": "t_a1", "taskType": "RENDITION",
    "state": "RUNNING", "workerId": "w_e7d9f4x2",
    "progress": { "percent": 34, "processedDuration": "2366s", "speedFactor": 3.8 },
    "jobProgressPercent": 11
  }
}
```

Client frames: `{ "action": "subscribe" | "unsubscribe" | "ping", "requestId": "…", "topics": [ … ] }`, each acknowledged with `ACK` or an AIP-193 `ERROR`.

### 11.4 Topics

| Topic | Emits |
|---|---|
| `transcodeJobs` | Job create/update/delete and terminal transitions |
| `transcodeJobs/{id}` | One job, including per-task `PROGRESS` |
| `transcodeTasks` | Task state transitions across all jobs, no progress spam |
| `workers` | Registration, deregistration, state and capability changes |
| `workers/{id}` | One worker, including lease churn |
| `workerPools/{id}` | Pool capacity and enrollment events |
| `libraries` / `libraries/{id}` | Library changes; scan lifecycle and `SCAN_PROGRESS` |
| `catalog`, `catalog/movies`, `catalog/tvShows` | Items added, updated, removed |
| `movies/{id}`, `episodes/{id}` | One item: playback state, subtitle tracks, transcript state, markers, trickplay |
| `users/{id}/watchStates` | Watch-state changes for that user, across devices |
| `users/{id}/playbackSessions` | That user's streams starting, pausing, ending, being terminated |
| `playbackSessions` | All sessions, server-wide. `SERVER_MANAGE` only — this is the "who is watching" dashboard feed |
| `imageCache`, `settings`, `storageLocations` | As named |
| `system` | Lifecycle, `EVENTS_DROPPED`, shutdown warnings |

`users/{id}/watchStates` is what makes multi-device resume feel correct: pausing on the TV updates the phone's position without the phone polling. Subscribing to another user's is `SERVER_MANAGE`-only.

Subscribing to a forbidden topic returns `ERROR`/`PERMISSION_DENIED` for that topic only; others in the frame still succeed. Permission changes force-unsubscribe affected topics mid-connection.

### 11.5 Event types

| Type | Meaning |
|---|---|
| `RESOURCE_CREATED` / `RESOURCE_UPDATED` | `payload` is the full resource |
| `RESOURCE_DELETED` | `payload` is `{ id }` |
| `PROGRESS` | Task progress; coalesced, lossy |
| `SCAN_PROGRESS` | Library scan progress; coalesced, lossy |
| `PLAYBACK_PROGRESS` | Playback session position and byte counters; coalesced at 1/s, lossy |
| `PLAYBACK_TERMINATED` | A session was killed. Reliable, never dropped, and carries `terminationReason` and `terminationMessage` so the affected client can say *why* it stopped instead of showing a network error |
| `ACK` / `ERROR` | Responses to client frames |
| `HEARTBEAT` | Every 30s |
| `EVENTS_DROPPED` | Backpressure or sequence-expiry marker |
| `SERVER_SHUTDOWN` | Graceful close warning |

The split between lossy and reliable types is the core of the design: progress is a sample worthless a second later and may be dropped freely; state transitions are facts the client's model depends on and are never dropped while the connection is healthy.

### 11.6 Delivery guarantees

Every frame carries a monotonic `sequence` scoped to the user. A bounded replay buffer (default 1000 events or 5 minutes) supports `?lastSequence=`. Reliable events replay; `PROGRESS` never does, because stale progress is worse than none. If the sequence has aged out, the server sends `EVENTS_DROPPED` with `SEQUENCE_EXPIRED` and the client resynchronises by re-listing.

Replay covers the topics named in `topics` on the reconnecting request, so a client resumes with both parameters. A `sequence` is larger than any the server issued before a restart, so an old one is recognised as expired.

The contract is **at-most-once with gap detection**. The client must be able to rebuild its state from REST at any time; the socket is an accelerator, never the source of truth.

### 11.7 Flow control

- **Coalescing.** At most one `PROGRESS` frame per task per second.
- **Backpressure.** Overflowing send buffers drop `PROGRESS` and `SCAN_PROGRESS` first; persistent overflow closes with `1013 Try Again Later` after an `EVENTS_DROPPED` frame. A slow client must never grow server memory without bound.
- **Keepalive.** Ping every 30s; two missed pongs closes the connection.
- **Limits.** Configurable maximum connections per user and per server.
- **Reconnection.** Exponential backoff with jitter, 1s to 60s.

### 11.8 What the socket is not

It is not a control channel, and it is explicitly **not** the worker transport. No client frame mutates state; mutations go through REST and arrive back as events. Workers use the §9.5 HTTP methods, not the socket — worker dispatch needs at-least-once semantics with leases and expiry, which is the opposite of the at-most-once, lossy-progress contract that makes the UI socket cheap. Running both over one mechanism would force one of them to adopt the other's costs.

---

## 12. Complete method index

213 methods, spanning identity, configuration, catalog, search, watch state and playback sessions, derived media, transcoding, workers, delivery, events, and operations.

### Identity (21)

| # | Method | HTTP |
|---|---|---|
| 1 | `GetServerInfo` | `GET /v1/serverInfo` |
| 2 | `Setup` | `POST /v1/auth:setup` |
| 3 | `SignIn` | `POST /v1/auth:signIn` |
| 4 | `Refresh` | `POST /v1/auth:refresh` |
| 5 | `SignOut` | `POST /v1/auth:signOut` |
| 6 | `SignOutAll` | `POST /v1/auth:signOutAll` |
| 7 | `CreateUser` | `POST /v1/users` |
| 8 | `GetUser` | `GET /v1/users/{user}` |
| 9 | `GetCurrentUser` | `GET /v1/users/me` |
| 10 | `ListUsers` | `GET /v1/users` |
| 11 | `UpdateUser` | `PATCH /v1/users/{user}` |
| 12 | `DeleteUser` | `DELETE /v1/users/{user}` |
| 13 | `ChangePassword` | `POST /v1/users/{user}:changePassword` |
| 14 | `SetUserAvatar` | `POST /v1/users/{user}:setAvatar` |
| 15 | `ListSessions` | `GET /v1/users/{user}/sessions` |
| 16 | `GetSession` | `GET /v1/users/{user}/sessions/{session}` |
| 17 | `DeleteSession` | `DELETE /v1/users/{user}/sessions/{session}` |
| 18 | `CreateApiKey` | `POST /v1/users/{user}/apiKeys` |
| 19 | `ListApiKeys` | `GET /v1/users/{user}/apiKeys` |
| 20 | `GetApiKey` | `GET /v1/users/{user}/apiKeys/{apiKey}` |
| 21 | `DeleteApiKey` | `DELETE /v1/users/{user}/apiKeys/{apiKey}` |

### Configuration, portability, and health (40)

| # | Method | HTTP |
|---|---|---|
| 22 | `GetSettings` | `GET /v1/settings` |
| 23 | `UpdateSettings` | `PATCH /v1/settings` |
| 24 | `GetTranscodeCapabilities` | `GET /v1/transcodeCapabilities` |
| 25 | `GetHealth` | `GET /v1/health` |
| 26 | `GetLiveness` | `GET /healthz` |
| 27 | `GetReadiness` | `GET /readyz` |
| 28 | `CreateLibrary` | `POST /v1/libraries` |
| 29 | `GetLibrary` | `GET /v1/libraries/{library}` |
| 30 | `ListLibraries` | `GET /v1/libraries` |
| 31 | `UpdateLibrary` | `PATCH /v1/libraries/{library}` |
| 32 | `DeleteLibrary` | `DELETE /v1/libraries/{library}` |
| 33 | `ScanLibrary` | `POST /v1/libraries/{library}:scan` |
| 34 | `CreateStorageLocation` | `POST /v1/storageLocations` |
| 35 | `GetStorageLocation` | `GET /v1/storageLocations/{storageLocation}` |
| 36 | `ListStorageLocations` | `GET /v1/storageLocations` |
| 37 | `UpdateStorageLocation` | `PATCH /v1/storageLocations/{storageLocation}` |
| 38 | `DeleteStorageLocation` | `DELETE /v1/storageLocations/{storageLocation}` |
| 39 | `CreateTranscodeProfile` | `POST /v1/transcodeProfiles` |
| 40 | `GetTranscodeProfile` | `GET /v1/transcodeProfiles/{transcodeProfile}` |
| 41 | `ListTranscodeProfiles` | `GET /v1/transcodeProfiles` |
| 42 | `UpdateTranscodeProfile` | `PATCH /v1/transcodeProfiles/{transcodeProfile}` |
| 43 | `DeleteTranscodeProfile` | `DELETE /v1/transcodeProfiles/{transcodeProfile}` |
| 44 | `BrowseFilesystem` | `GET /v1/filesystem:browse` |
| 45 | `CompleteFilesystemPath` | `GET /v1/filesystem:complete` |
| 46 | `ValidateFilesystemPath` | `GET /v1/filesystem:validate` |
| 47 | `ListFilesystemRoots` | `GET /v1/filesystem:listRoots` |
| 48 | `GetImageCacheStats` | `GET /v1/imageCache` |
| 49 | `WarmImageCache` | `POST /v1/imageCache:warm` |
| 50 | `PurgeImageCache` | `POST /v1/imageCache:purge` |
| 51 | `CreateExport` | `POST /v1/exports` |
| 52 | `GetExport` | `GET /v1/exports/{export}` |
| 53 | `ListExports` | `GET /v1/exports` |
| 54 | `DeleteExport` | `DELETE /v1/exports/{export}` |
| 55 | `ExportUserData` | `POST /v1/users/{user}:exportData` |
| 56 | `CreateImport` | `POST /v1/imports` |
| 57 | `GetImport` | `GET /v1/imports/{import}` |
| 58 | `ListImports` | `GET /v1/imports` |
| 211 | `GetSoftwareUpdate` | `GET /v1/softwareUpdate` |
| 212 | `CheckForSoftwareUpdate` | `POST /v1/softwareUpdate:check` |
| 213 | `InstallSoftwareUpdate` | `POST /v1/softwareUpdate:install` |

### Search and catalog (31)

| # | Method | HTTP |
|---|---|---|
| 59 | `Search` | `GET /v1:search` |
| 60 | `SearchSuggest` | `GET /v1:searchSuggest` |
| 61 | `GetMovie` | `GET /v1/movies/{movie}` |
| 62 | `ListMovies` | `GET /v1/movies` |
| 63 | `BatchGetMovies` | `GET /v1/movies:batchGet` |
| 64 | `UpdateMovie` | `PATCH /v1/movies/{movie}` |
| 65 | `DeleteMovie` | `DELETE /v1/movies/{movie}` |
| 66 | `RefreshMovieMetadata` | `POST /v1/movies/{movie}:refreshMetadata` |
| 67 | `SetMovieImage` | `POST /v1/movies/{movie}:setImage` |
| 68 | `DeleteMovieRenditions` | `POST /v1/movies/{movie}:deleteRenditions` |
| 69 | `GetTvShow` | `GET /v1/tvShows/{tvShow}` |
| 70 | `ListTvShows` | `GET /v1/tvShows` |
| 71 | `UpdateTvShow` | `PATCH /v1/tvShows/{tvShow}` |
| 72 | `DeleteTvShow` | `DELETE /v1/tvShows/{tvShow}` |
| 73 | `RefreshTvShowMetadata` | `POST /v1/tvShows/{tvShow}:refreshMetadata` |
| 74 | `SetTvShowImage` | `POST /v1/tvShows/{tvShow}:setImage` |
| 75 | `GetSeason` | `GET /v1/tvShows/{tvShow}/seasons/{season}` |
| 76 | `ListSeasons` | `GET /v1/tvShows/{tvShow}/seasons` |
| 77 | `UpdateSeason` | `PATCH /v1/tvShows/{tvShow}/seasons/{season}` |
| 78 | `SetSeasonImage` | `POST /v1/tvShows/{tvShow}/seasons/{season}:setImage` |
| 79 | `GetEpisode` | `GET /v1/tvShows/{tvShow}/seasons/{season}/episodes/{episode}` |
| 80 | `GetEpisode` (alias) | `GET /v1/episodes/{episode}` |
| 81 | `ListEpisodes` | `GET /v1/tvShows/{tvShow}/seasons/{season}/episodes` |
| 82 | `UpdateEpisode` | `PATCH /v1/…/episodes/{episode}` |
| 83 | `DeleteEpisode` | `DELETE /v1/…/episodes/{episode}` |
| 84 | `SetEpisodeImage` | `POST /v1/…/episodes/{episode}:setImage` |
| 85 | `DeleteEpisodeRenditions` | `POST /v1/episodes/{episode}:deleteRenditions` |
| 86 | `GetPerson` | `GET /v1/people/{person}` |
| 87 | `ListPeople` | `GET /v1/people` |
| 88 | `UpdatePerson` | `PATCH /v1/people/{person}` |
| 89 | `ListPersonCredits` | `GET /v1/people/{person}/credits` |

### Watch state and playback sessions (16)

| # | Method | HTTP |
|---|---|---|
| 90 | `GetWatchState` | `GET /v1/users/{user}/watchStates/{item}` |
| 91 | `ListWatchStates` | `GET /v1/users/{user}/watchStates` |
| 92 | `UpdateWatchState` | `PATCH /v1/users/{user}/watchStates/{item}` |
| 93 | `BatchUpdateWatchStates` | `POST /v1/users/{user}/watchStates:batchUpdate` |
| 94 | `DeleteWatchState` | `DELETE /v1/users/{user}/watchStates/{item}` |
| 95 | `MarkPlayed` | `POST /v1/users/{user}/watchStates/{item}:markPlayed` |
| 96 | `MarkUnplayed` | `POST /v1/users/{user}/watchStates/{item}:markUnplayed` |
| 97 | `BatchMarkPlayed` | `POST /v1/users/{user}/watchStates:markPlayed` |
| 98 | `BatchMarkUnplayed` | `POST /v1/users/{user}/watchStates:markUnplayed` |
| 99 | `ListContinueWatching` | `GET /v1/users/{user}/continueWatching` |
| 100 | `CreateMoviePlaybackSession` | `POST /v1/movies/{movie}:createPlaybackSession` |
| 101 | `CreateEpisodePlaybackSession` | `POST /v1/episodes/{episode}:createPlaybackSession` |
| 102 | `GetPlaybackSession` | `GET /v1/playbackSessions/{playbackSession}` |
| 103 | `ListPlaybackSessions` | `GET /v1/playbackSessions` |
| 104 | `UpdatePlaybackSession` | `PATCH /v1/playbackSessions/{playbackSession}` |
| 105 | `TerminatePlaybackSession` | `POST /v1/playbackSessions/{playbackSession}:terminate` |

### Derived media — subtitles, transcripts, markers, trickplay (43)

| # | Method | HTTP |
|---|---|---|
| 106 | `UploadSubtitleTrack` | `POST /v1/movies/{movie}/subtitles` |
| 107 | `GetSubtitleTrack` | `GET /v1/movies/{movie}/subtitles/{subtitle}` |
| 108 | `ListSubtitleTracks` | `GET /v1/movies/{movie}/subtitles` |
| 109 | `UpdateSubtitleTrack` | `PATCH /v1/movies/{movie}/subtitles/{subtitle}` |
| 110 | `DeleteSubtitleTrack` | `DELETE /v1/movies/{movie}/subtitles/{subtitle}` |
| 111 | `AutoAlignSubtitleTrack` | `POST /v1/movies/{movie}/subtitles/{subtitle}:autoAlign` |
| 112 | `ResetSubtitleTiming` | `POST /v1/movies/{movie}/subtitles/{subtitle}:resetTiming` |
| 113 | `ExtractEmbeddedSubtitles` | `POST /v1/movies/{movie}:extractEmbeddedSubtitles` |
| 114 | `GenerateSubtitlesFromTranscript` | `POST /v1/movies/{movie}:generateSubtitles` |
| 115 | `AlignSubtitles` | `POST /v1/movies/{movie}:alignSubtitles` |
| 116 | `GetTranscript` | `GET /v1/movies/{movie}/transcript` |
| 117 | `DeleteTranscript` | `DELETE /v1/movies/{movie}/transcript` |
| 118 | `CreateMarker` | `POST /v1/movies/{movie}/markers` |
| 119 | `GetMarker` | `GET /v1/movies/{movie}/markers/{marker}` |
| 120 | `ListMarkers` | `GET /v1/movies/{movie}/markers` |
| 121 | `UpdateMarker` | `PATCH /v1/movies/{movie}/markers/{marker}` |
| 122 | `DeleteMarker` | `DELETE /v1/movies/{movie}/markers/{marker}` |
| 123 | `DetectMarkers` | `POST /v1/movies/{movie}:detectMarkers` |
| 124 | `GetTrickplay` | `GET /v1/movies/{movie}/trickplay` |
| 125 | `GenerateTrickplay` | `POST /v1/movies/{movie}:generateTrickplay` |
| 126 | `DeleteTrickplay` | `DELETE /v1/movies/{movie}/trickplay` |
| 127–147 | *Identical set under* `/v1/episodes/{episode}` | |
| 148 | `DetectSeasonMarkers` | `POST /v1/tvShows/{tvShow}/seasons/{season}:detectMarkers` |

### Transcoding (15)

| # | Method | HTTP |
|---|---|---|
| 149 | `CreateTranscodeJob` | `POST /v1/transcodeJobs` |
| 150 | `BatchCreateTranscodeJobs` | `POST /v1/transcodeJobs:batchCreate` |
| 151 | `GetTranscodeJob` | `GET /v1/transcodeJobs/{transcodeJob}` |
| 152 | `ListTranscodeJobs` | `GET /v1/transcodeJobs` |
| 153 | `UpdateTranscodeJob` | `PATCH /v1/transcodeJobs/{transcodeJob}` |
| 154 | `DeleteTranscodeJob` | `DELETE /v1/transcodeJobs/{transcodeJob}` |
| 155 | `CancelTranscodeJob` | `POST /v1/transcodeJobs/{transcodeJob}:cancel` |
| 156 | `RetryTranscodeJob` | `POST /v1/transcodeJobs/{transcodeJob}:retry` |
| 157 | `PurgeTranscodeJobs` | `POST /v1/transcodeJobs:purge` |
| 158 | `GetTranscodeTask` | `GET /v1/transcodeJobs/{job}/tasks/{task}` |
| 159 | `ListTranscodeTasks` | `GET /v1/transcodeJobs/{job}/tasks` |
| 160 | `CancelTranscodeTask` | `POST /v1/transcodeJobs/{job}/tasks/{task}:cancel` |
| 161 | `RetryTranscodeTask` | `POST /v1/transcodeJobs/{job}/tasks/{task}:retry` |
| 162 | `TranscodeMovie` / `TranscodeMovies` | `POST /v1/movies/{movie}:transcode`, `POST /v1/movies:transcode` |
| 163 | `TranscodeTvShow` / `TranscodeSeason` / `TranscodeEpisode` / `Transcribe` | `POST …:transcode`, `POST …:transcribe` |

### Workers (21)

| # | Method | HTTP | Plane |
|---|---|---|---|
| 164 | `CreateWorkerPool` | `POST /v1/workerPools` | Admin |
| 165 | `GetWorkerPool` | `GET /v1/workerPools/{workerPool}` | Admin |
| 166 | `ListWorkerPools` | `GET /v1/workerPools` | Admin |
| 167 | `UpdateWorkerPool` | `PATCH /v1/workerPools/{workerPool}` | Admin |
| 168 | `DeleteWorkerPool` | `DELETE /v1/workerPools/{workerPool}` | Admin |
| 169 | `RotateEnrollmentToken` | `POST /v1/workerPools/{workerPool}:rotateEnrollmentToken` | Admin |
| 170 | `CreatePersistentWorker` | `POST /v1/workers` | Admin |
| 171 | `GetWorker` | `GET /v1/workers/{worker}` | Admin |
| 172 | `ListWorkers` | `GET /v1/workers` | Admin |
| 173 | `UpdateWorker` | `PATCH /v1/workers/{worker}` | Admin |
| 174 | `DeleteWorker` | `DELETE /v1/workers/{worker}` | Admin |
| 175 | `RotateWorkerToken` | `POST /v1/workers/{worker}:rotateRegistrationToken` | Admin |
| 176 | `DrainWorker` | `POST /v1/workers/{worker}:drain` | Admin or self |
| 177 | `ResumeWorker` | `POST /v1/workers/{worker}:resume` | Admin |
| 178 | `ListWorkerLeases` | `GET /v1/workers/{worker}/leases` | Admin |
| 179 | `RegisterWorker` | `POST /v1/workers:register` | Worker |
| 180 | `Heartbeat` | `POST /v1/workers/{worker}:heartbeat` | Worker |
| 181 | `LeaseTask` | `POST /v1/workers/{worker}:leaseTask` | Worker |
| 182 | `ExtendLease` | `POST /v1/workers/{worker}/leases/{lease}:extend` | Worker |
| 183 | `CompleteLease` / `FailLease` / `ReleaseLease` | `POST /v1/workers/{worker}/leases/{lease}:complete` / `:fail` / `:release` | Worker |
| 184 | `Deregister` | `POST /v1/workers/{worker}:deregister` | Worker |

### Delivery and events (22)

| # | Method | HTTP | Content type |
|---|---|---|---|
| 185 | `GetMovieManifest` | `GET /v1/movies/{movie}/dash/manifest.mpd` | `application/dash+xml` |
| 186 | `GetMovieSegment` | `GET /v1/movies/{movie}/dash/{path=**}` | `video/*`, `audio/*` |
| 187 | `GetMovieSubtitleVtt` | `GET /v1/movies/{movie}/dash/subtitles/{subtitle}.vtt` | `text/vtt` |
| 188 | `GetSubtitleContent` | `GET /v1/movies/{movie}/subtitles/{subtitle}/content` | `text/*` |
| 189 | `GetTranscriptContent` | `GET /v1/movies/{movie}/transcript/content` | `application/json`, `text/*` |
| 190 | `GetTrickplayIndex` | `GET /v1/movies/{movie}/trickplay/{width}/index.json` | `application/json` |
| 191 | `GetTrickplaySheet` | `GET /v1/movies/{movie}/trickplay/{width}/{sheet}.jpg` | `image/*` |
| 192–198 | *Identical set under* `/v1/episodes/{episode}` | | |
| 199 | `GetImage` | `GET /v1/images/{image}` | `image/*` |
| 200 | `GetExportContent` | `GET /v1/exports/{export}/content` | `application/zstd` |
| 201 | `GetTaskLog` | `GET /v1/transcodeJobs/{job}/tasks/{task}/log` | `text/plain` |
| 202 | `GetTaskInput` | `GET /v1/transcodeJobs/{job}/tasks/{task}/input` | `video/*` |
| 203 | `UploadTaskOutput` | `POST /v1/transcodeJobs/{job}/tasks/{task}/output/{path=**}` | `video/*`, `image/*` |
| 204 | `FinalizeTaskOutput` | `POST /v1/transcodeJobs/{job}/tasks/{task}/output:finalize` | JSON |
| 205 | `CreateEventTicket` | `POST /v1/events:createTicket` | JSON |
| 206 | `SubscribeEvents` | `GET /v1/events:subscribe` | WebSocket |

### Operations (4)

| # | Method | HTTP |
|---|---|---|
| 207 | `GetOperation` | `GET /v1/operations/{operation}` |
| 208 | `ListOperations` | `GET /v1/operations` |
| 209 | `CancelOperation` | `POST /v1/operations/{operation}:cancel` |
| 210 | `DeleteOperation` | `DELETE /v1/operations/{operation}` |

---
## 13. End-to-end walkthrough

**1. Bootstrap and configure**

```
GET   /healthz                                → 200 "ok"          (container is up)
GET   /readyz                                 → 200               (database ready)
GET   /v1/serverInfo                          → { "setupRequired": true, "apiVersion": "v1" }
POST  /v1/auth:setup                          → tokens, OWNER user
GET   /v1/filesystem:browse?path=/mnt
GET   /v1/filesystem:validate?path=/mnt/fast/transcodes&purpose=STORAGE_LOCATION
POST  /v1/storageLocations?id=ssd-cache
POST  /v1/storageLocations?id=archive-hdd
POST  /v1/transcodeProfiles?id=1440p-hevc          # a rung of one's own, beside the seeded profiles
PATCH /v1/settings?updateMask=tmdbApiKey,transcription.model,transcription.wordTimestamps
POST  /v1/libraries?id=tv-main
```

**2. Bring up capacity**

```
POST /v1/workers?id=w_gpu-tower          → registrationToken (persistent, one instance)
POST /v1/workerPools?id=k8s-pool         → enrollmentToken (mount as a k8s Secret)
GET  /v1/transcodeCapabilities           → what codecs, accelerators, whisper models exist
PATCH /v1/settings?updateMask=transcoding.hardwareAcceleration.mode,transcoding.hardwareAcceleration.allowedBackends,
      transcoding.hardwareAcceleration.hardwareCodecs,transcoding.hardwareAcceleration.allowSoftwareFallback
      { "transcoding": { "hardwareAcceleration": { "mode": "PREFERRED",
        "allowedBackends": ["NVENC"], "hardwareCodecs": ["H264"], "allowSoftwareFallback": true } } }
```

Each pod runs: `workers:register` → loop `{ :leaseTask (30s long-poll) → work → :extend → :complete }` → on `SIGTERM`, `:drain`, `:release` in-flight, `:deregister`.

**3. Scan and queue**

```
POST /v1/events:createTicket
GET  /v1/events:subscribe?ticket=…&topics=libraries/tv-main,transcodeJobs,workers
POST /v1/libraries/tv-main:scan
POST /v1/tvShows/tv_bb01:transcode
     { "priority": -10, "skipExisting": true, "includeTranscription": true,
       "includeTrickplay": true, "includeMarkerDetection": true }
     → { "batchId": "b_9xk2q1", "jobsCreated": 62 }
       # no storageLocationId given; each job placed independently (§7.2.2) —
       # early ones land on ssd-cache, later ones spill onto archive-hdd as
       # ssd-cache's effective_available_bytes is drawn down by the earlier jobs' pending_bytes

POST /v1/movies/m_9x2f01:transcode
     { "priority": 20, "profileIds": ["1080p-h264", "720p-h264", "aac-stereo"] }
     → { "id": "j_p3k7", "storageLocationId": "ssd-cache", "pinnedWorkerId": "", "taskCount": 6 }
       # 2 RENDITION + 2 AUDIO_RENDITION (en, ja) + 1 TRICKPLAY + 1 MARKER_DETECTION

# … a moment later, once the GPU tower has leased the first of j_p3k7's tasks:
GET /v1/transcodeJobs/j_p3k7
     → { "pinnedWorkerId": "w_gpu-tower", "pinnedWorkerOnline": true }
```

Every job here starts unpinned. The 62 season jobs spread across the GPU tower and the k8s pool as capacity allows, each pinning itself to whichever worker happens to claim its first task. The large 4K remux does the same: the moment the GPU tower leases its first rendition task, the scheduler pins `j_p3k7` to it, so the job's remaining three tasks download nothing extra — and if the tower is still working through the season's backlog when one of those tasks comes up, an idle pod in the pool can still claim it under Tier 3 rather than leaving it queued behind everything else.

**4. Subtitles**

```
POST  /v1/episodes/ep_2b91xc:extractEmbeddedSubtitles       → Operation, tracks appear
POST  /v1/episodes/ep_2b91xc/subtitles                      → multipart upload of a fan .srt
GET   /v1/episodes/ep_2b91xc/transcript                     → { "state": "SUCCEEDED", "model": "large-v3" }
POST  /v1/episodes/ep_2b91xc/subtitles/sub_9k2a:autoAlign
      { "apply": false }                                     → preview: offset -2.4s, confidence 0.92
POST  /v1/episodes/ep_2b91xc/subtitles/sub_9k2a:autoAlign
      { "apply": true }                                      → syncState: AUTO_ALIGNED
PATCH /v1/episodes/ep_2b91xc/subtitles/sub_9k2a?updateMask=timing.offset
      { "timing": { "offset": "-2.100s" } }                  → syncState: MANUAL
```

No re-encode at any point: the offset is applied when the manifest and WebVTT are generated.

**5. Markers and trickplay**

```
POST  /v1/tvShows/tv_bb01/seasons/1:detectMarkers    → 7 jobs, one MARKER_DETECTION task each
GET   /v1/episodes/ep_2b91xc/markers
      → [ { "id": "mk_1", "type": "INTRO", "startTime": "42s", "endTime": "91s",
            "source": "DETECTED", "confidence": 0.94 },
          { "id": "mk_2", "type": "CREDITS", "startTime": "2681s", "endTime": "2820s" } ]
PATCH /v1/episodes/ep_2b91xc/markers/mk_1?updateMask=endTime
      { "endTime": "93.5s" }                          → source stays DETECTED→MANUAL, never re-detected
GET   /v1/episodes/ep_2b91xc/trickplay
      → { "sets": [ { "width": 320, "interval": "10s", "sheetCount": 3,
                      "indexPath": "/v1/episodes/ep_2b91xc/trickplay/320/index.json" } ] }
```

The first episode analysed produces only a `CREDITS` marker and reports `introDetectionPending: true`; the intro appears once a second episode's fingerprint lands and the server correlates them.

**6. Play, resume, and stop a stream**

```
POST  /v1/episodes/ep_2b91xc:createPlaybackSession   → { session: ps_7a1f9c }, manifestUrl with ?token=…
GET   /v1/users/me/watchStates/ep_2b91xc             → position 1284s, subtitleTrackId sub_9k2a
PATCH /v1/users/me/watchStates/ep_2b91xc?updateMask=position&allowMissing=true
      { "position": "1350s", "playbackSessionId": "ps_7a1f9c" }   (every 10s, and on pause/seek/stop)
GET   /v1/users/me/continueWatching                  → in-progress episode, then NEXT_UP

# meanwhile, from an admin client:
GET   /v1/playbackSessions
      → [ { "id": "ps_7a1f9c", "userId": "u_k91xa2", "deviceName": "Living Room TV",
            "state": "PLAYING", "currentVideoProfileId": "1080p-h264",
            "currentBitrateBps": "5100000", "bytesDelivered": "1904672768" },
          { "id": "ps_c2b40e", "userId": "u_guest7", "state": "IDLE",
            "deviceName": "Unknown Android", "bytesDelivered": "62914560" } ]
POST  /v1/playbackSessions/ps_c2b40e:terminate
      { "reason": "ADMIN_TERMINATED", "message": "Please sign in on your own account." }
```

The phone subscribed to `users/u_k91xa2/watchStates` sees the TV's position update live; the terminated Android client gets a `PLAYBACK_TERMINATED` frame with the message, and its next segment request returns `401`.

**7. Find something**

```
GET /v1:search?query=cranston
    → PERSON Bryan Cranston · TV_SHOW Breaking Bad · MOVIE Trumbo · MOVIE Drive · …
GET /v1:search?query=breking%20bad&types=TV_SHOW
    → TV_SHOW Breaking Bad, queryInterpretation.corrected = true
GET /v1:searchSuggest?query=bre&limit=5
```

**8. Move to a new box**

```
POST /v1/exports { "scopes": ["SETTINGS","LIBRARIES","TRANSCODE_PROFILES",
                              "USERS","WATCH_STATES","SUBTITLES","MARKERS"] }   → Operation
GET  /v1/exports/ex_4a1c/content                                                → archive

# on the new server, after its first scan:
POST /v1/imports { "sourceUri": "…", "mode": "MERGE", "validateOnly": true }   → Operation
     # metadata: { "matched": 1841, "unmatched": 6, "unmatchedSamples": ["…/S03E11.mkv"] }
POST /v1/imports { "sourceUri": "…", "mode": "MERGE" }                         → Operation, response is the Import
```

Watch history reattaches by library-relative file path, so the new server's freshly minted IDs are irrelevant — which is the entire point of matching on path rather than on ID.

---

## 14. Deviations from the AIPs

| AIP | Deviation | Rationale |
|---|---|---|
| 122 | Resources use `id`, not `name` | Explicit project requirement |
| 122 | `/v1/episodes/{episode}` alias, sole address for subtitles, transcript, and dash sub-paths | A 3-segment parent prefix is unworkable as a media-delivery URL |
| 122 | `users/me` | Otherwise every client parses a JWT or round-trips sign-in before its first request |
| 122 | `WatchState.id` is the item's ID | Removes a lookup from the highest-frequency write in the system |
| 131 | Season IDs are the season number | Stable, unique within parent, far more readable |
| 133 | No `CreateMovie` / `CreateTvShow` / `CreateEpisode` / `CreateWatchState` | Catalog derives from scans; watch state upserts via `allowMissing` |
| 133 | `:transcode` fan-out creates N jobs from a custom method | The client cannot enumerate the episode set atomically |
| 133 | Ephemeral workers are created only by `workers:register`, never by `workers.create` | Identity that outlives no process should not be administratively creatable |
| 151 | Transcoding *and transcription* are job resources, not `Operation`s | Both are durable, queued, retryable, and user-audited. Subtitle alignment stays an `Operation` because it is seconds long and produces no lasting queue entry |
| 151 | `DeleteOperation` refuses an unfinished operation with `FAILED_PRECONDITION` rather than deleting it and leaving it running | A deleted record would leave work running with no handle to follow or cancel it, and nothing to record its result in. Cancel, then delete once done |
| 151 | `Operation` is our own message with `id`, not `google.longrunning.Operation` | Same reason as the `id` waiver above, and the Google Go type would pull gRPC into a server that has none |
| 121 | `/v1/auth`, `/v1/filesystem`, `/v1/events` are virtual resources with only custom methods | None is a thing the API owns. Modelling a filesystem as a collection would imply create/delete semantics that must never exist |
| 136 | Filesystem methods use `GET` | Genuinely safe and side-effect-free, which AIP-136 permits |
| 127 | §10 returns `application/dash+xml`, `video/*`, `text/vtt`, `image/*`, `text/plain` | Self-contained serving requirement; segregated into dedicated prefixes |
| 193 | §10 returns bare HTTP statuses with empty bodies | Media players and `<img>` tags cannot parse the JSON envelope |
| 193 | No `google.rpc.ErrorInfo` detail on errors | `status`, `message` and the typed details are what clients act on; adding it later is compatible |
| 134 | `updateMask` is required, and `*` is rejected | A full replacement would reset every field a client does not know about |
| 154 | No `etag` on `WatchState` | Two devices legitimately write the same item concurrently; `ABORTED` would produce retry loops over an unimportant conflict. §5.3 defines LWW plus stickiness rules instead |
| 233 | `:transcode` fan-out caps its inline response at 100 jobs | Unbounded response bodies; the full set is reachable by `batchId` |
| — | WebSocket at `/v1/events:subscribe` | Not an AIP pattern; at-most-once with gap detection, REST remains the source of truth |
| — | Query-string credentials on WebSocket upgrade and media delivery | Neither client type can set headers; mitigated by single-use 60s tickets and item-scoped read-only delivery tokens |
| — | Lease-based pull dispatch for workers | Needs at-least-once with expiry, the opposite of the event socket's contract. Pull needs no inbound connectivity and self-regulates under autoscaling |
| — | Three-tier, pin-aware lease dispatch (own pinned work → unpinned work → unclaimed work on jobs pinned elsewhere); pins are assigned automatically by the scheduler on first claim and are never a client input | Not an AIP pattern; ordinary scheduling policy layered on the lease queue. Automatic assignment keeps job-to-worker affinity a pure optimization with nothing for a client to decide or misconfigure, while remaining only a preference — never a lock — so it can never become a bottleneck |
| — | No shared-filesystem worker mode; every remote worker transfers over HTTP | Coordinating mount points, permissions, and path syntax across independently operated processes — and keeping the library scanner from seeing a worker's in-progress writes — is a chronic source of bugs. The in-process built-in worker is the sole exception, since it shares the server's own disk rather than coordinating with a separate one |
| — | `multipart/form-data` on subtitle upload | AIP has no media-upload story that fits a self-contained server; JSON-inline and `sourceUri` alternatives are provided under 2 MiB |
| 136 | `GET /v1:search` and `GET /v1:searchSuggest` are custom methods on the service root | Search spans collections by definition; scoping it under one of them would make `/v1/movies:search` returning a `Person` incoherent. `GET` because both are safe and side-effect-free |
| 132 | `:search` rejects `orderBy` | Relevance ordering is the method's entire purpose; accepting `orderBy` would silently produce neither relevance nor the requested order. Deterministic ordering is what `List` with a filter is for |
| 133 | `PlaybackSession` is created by `POST /v1/movies/{movie}:createPlaybackSession`, not `POST /v1/playbackSessions` | The item is the parameter that matters and the response's real payload is a scoped credential. A standard create would put the item in the body and hide that this call mints a token |
| 158 | `ListPlaybackSessions` defaults to a non-empty filter (active sessions) | "Who is watching right now" is the question in essentially every call; requiring a filter to get the obvious answer is a papercut, and the default is documented rather than implicit |
| 122, 127 | `/healthz` and `/readyz` are unversioned, outside `/v1`, plain-text or bare-JSON | They are literal strings in a Dockerfile and a Kubernetes probe, written by people who must never have to track an API version. `/healthz` deliberately checks nothing, so a slow database cannot cause a restart loop |
| — | Chapters embedded on `MediaSource`; markers a sub-collection | Chapters are immutable container metadata that arrive with the item anyway; markers are individually editable, carry provenance, and appear asynchronously after detection |
| — | Intro detection is correlated server-side from per-item fingerprints | An intro is only identifiable across episodes, and a job whose source is a *set* of items would break the one-job-one-item invariant that all of §8–§9 depends on |
| 151 | Export and import are `Operation`s, not job resources | Minutes at most, nothing to prioritise, nothing to retry from a queue — the §2.15 dividing line puts them on the `Operation` side |
| — | Import matches on library-relative file path, not on resource ID | A destination server assigns new IDs to everything, so ID-keyed import reconnects nothing. Path matching is what makes migration actually restore watch history |

---

## 15. Deliberately out of scope for v1

- **On-demand / just-in-time transcoding.** §1.1.1 gives the full argument. Reconsidering it would mean a session-scoped ephemeral rendition attached to `PlaybackSession`, a low-latency worker class colocated with storage, and a §10 that distinguishes immutable from generated segments — a second execution plane, not a feature.
- **Dialogue search.** `:search` (§4.6) indexes catalog metadata only. Searching subtitle and transcript text — "the episode where someone says this" — needs a separate positional index over content the server already has, and would extend `SearchResult` with a timecoded result type. Compatible future addition; the transcripts are already there.
- **Search relevance tuning as configuration.** Field weights and fuzziness thresholds are fixed (`SearchSettings` exposes only coarse switches). Exposing a scoring formula would freeze the ranker's internals into the API.
- **Long-term playback analytics.** `PlaybackSession` retains terminal sessions for a day (§5.6.2) so recent activity is inspectable. Per-title play counts over months, bandwidth reports, and per-user viewing dashboards are a different data model with different retention and privacy questions.
- **Manual chapter editing.** Chapters are read from the container (§6.6). Making them editable means a `Chapter` resource, provenance, and a merge rule against re-probing — all of which markers already have, and markers are the thing users actually want to correct.
- **Commercial and ad-break markers.** `Marker.Type.COMMERCIAL` exists in the enum, but nothing detects it; it is there because DVR is the obvious v2 feature that would need it and adding an enum value later is harmless while renumbering is not.
- **Playlists, collections, and smart filters.**
- **Image-based subtitle formats (`PGS`, `VOBSUB`) and OCR.** Only text-based formats are supported (§6.1); an uploaded image-based file is rejected at ingest, and `ExtractEmbeddedSubtitles` silently skips image-based streams it finds in a source container rather than creating unplayable tracks for them. Adding support later would mean OCR to produce cue text, extending `SubtitleTrack.Format`, and reintroducing a text/image distinction the model dropped deliberately — a compatible future addition, not a breaking one.
- **Subtitle translation.** Whisper's translate mode would fit as a third task type with no structural change.
- **Multiple versions of the same title** (director's cut, 4K + 1080p sources). `Movie.source` is singular; migrating to repeated `sources` with `is_primary` is a compatible addition.
- **OIDC / SSO / LDAP.** `ServerInfo.supported_auth_methods` is enumerated so new methods appear without a breaking change.
- **Two-factor authentication.** Would extend `auth:signIn` with a challenge step returning a partial-credential state.
- **Music and photos.**
- **Live TV, DVR, and tuners.**
- **Cross-server federation and shared libraries.**
- **Worker autoscaling signals.** The API exposes queue depth and `scheduling_reason` but publishes no scaling metric endpoint; a KEDA scaler would poll `ListTranscodeTasks` today. A dedicated metrics surface is the natural follow-on.
- **Manual job-to-worker pinning.** The scheduler assigns pins entirely on its own (§9.6.2); there is no way for an operator to force a job onto a specific worker before any task is claimed. An explicit override — a create-time hint, say — would be a natural extension, but is left out deliberately so pinning stays a pure optimization with nothing for a client to configure or get wrong.
- **Server-side ABR and per-user bitrate caps.** `UserPreferences.max_streaming_bitrate_bps` is a client hint; enforcing it means filtering `Representation` elements per request, which on-read manifest generation makes straightforward when wanted. Now that every stream has a `PlaybackSession` with observed `current_bitrate_bps`, the accounting half of this already exists — only the enforcement is missing.
- **Bandwidth throttling and quotas.** Sessions measure bytes; nothing limits them. A per-user monthly cap or a per-session rate limit is a natural extension of §5.6 and deliberately not attempted in v1, because a wrong throttle is indistinguishable from a broken server.
- **Importing from other media servers.** The import format (§7.10) is this server's own. Reading a Plex or Jellyfin database is a converter's job, and one that can be written entirely against the export format without further API surface.
- **Image format negotiation.** Images are served as JPEG or PNG (§10.4). Choosing AVIF or WebP from `Accept` would be a compatible addition.
- **Automatic client-compatibility negotiation.** Nothing tells the server what a given client or device can play, so there is no server-side "give this device the rung it supports". That is the same request-scoped manifest filtering the ABR item above describes.
