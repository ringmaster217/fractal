-- +goose Up
-- A transcode job (spec 8.2): one item. Its state and counts are derived from
-- its tasks and stored, so that lists can filter and sort by them.
CREATE TABLE transcode_jobs (
    id                       TEXT PRIMARY KEY,               -- j_
    item_id                  TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    item_kind                INTEGER NOT NULL,                -- as items.kind
    library_id               TEXT NOT NULL,
    profile_ids              TEXT NOT NULL CHECK (json_valid(profile_ids)),
    include_transcription    INTEGER NOT NULL,
    include_trickplay        INTEGER NOT NULL,
    include_marker_detection INTEGER NOT NULL,
    storage_location_id      TEXT NOT NULL,
    estimated_output_bytes   INTEGER NOT NULL,
    priority                 INTEGER NOT NULL,
    state                    INTEGER NOT NULL,
    cancelled                INTEGER NOT NULL DEFAULT 0,
    pinned_worker_id         TEXT NOT NULL DEFAULT '',
    progress_percent         INTEGER NOT NULL DEFAULT 0,
    task_count               INTEGER NOT NULL DEFAULT 0,
    succeeded_count          INTEGER NOT NULL DEFAULT 0,
    failed_count             INTEGER NOT NULL DEFAULT 0,
    skipped_count            INTEGER NOT NULL DEFAULT 0,
    error                    BLOB,                            -- binary google.rpc.Status
    batch_id                 TEXT NOT NULL DEFAULT '',
    creator_id               TEXT NOT NULL,
    create_time              INTEGER NOT NULL,
    start_time               INTEGER,
    end_time                 INTEGER,
    update_time              INTEGER NOT NULL
) STRICT;
CREATE INDEX transcode_jobs_item ON transcode_jobs (item_id);
CREATE INDEX transcode_jobs_state ON transcode_jobs (state, storage_location_id);
CREATE INDEX transcode_jobs_batch ON transcode_jobs (batch_id);
CREATE INDEX transcode_jobs_created ON transcode_jobs (create_time);

CREATE TABLE transcode_tasks (
    id                TEXT PRIMARY KEY,                       -- t_
    job_id            TEXT NOT NULL REFERENCES transcode_jobs (id) ON DELETE CASCADE,
    position          INTEGER NOT NULL,
    type              INTEGER NOT NULL,
    profile_id        TEXT NOT NULL DEFAULT '',
    profile_name      TEXT NOT NULL DEFAULT '',
    stream_index      INTEGER NOT NULL DEFAULT 0,
    spec              TEXT NOT NULL CHECK (json_valid(spec)),     -- protojson TranscodeTask: the spec fields
    result            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(result)), -- the same: output fields
    progress          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(progress)), -- protojson Progress
    progress_percent  INTEGER NOT NULL DEFAULT 0,
    output_path       TEXT NOT NULL DEFAULT '',               -- below the storage location
    state             INTEGER NOT NULL,
    skip_reason       TEXT NOT NULL DEFAULT '',
    assigned_worker_id TEXT NOT NULL DEFAULT '',
    lease_id          TEXT NOT NULL DEFAULT '',
    lease_expire_time INTEGER,
    dispatch_tier     INTEGER NOT NULL DEFAULT 0,
    attempt_count     INTEGER NOT NULL DEFAULT 0,
    max_attempts      INTEGER NOT NULL,
    error             BLOB,
    log_path          TEXT NOT NULL DEFAULT '',
    create_time       INTEGER NOT NULL,
    start_time        INTEGER,
    end_time          INTEGER,
    update_time       INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX transcode_tasks_job ON transcode_tasks (job_id, position);
CREATE INDEX transcode_tasks_state ON transcode_tasks (state);

-- Results remembered by request_id (spec 2.13), written with what they created.
CREATE TABLE request_replays (
    scope       TEXT NOT NULL,       -- the caller
    method      TEXT NOT NULL,       -- the request message
    request_id  TEXT NOT NULL,
    fingerprint BLOB NOT NULL,
    response    BLOB NOT NULL,
    create_time INTEGER NOT NULL,
    PRIMARY KEY (scope, method, request_id)
) STRICT;
CREATE INDEX request_replays_created ON request_replays (create_time);
