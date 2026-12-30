-- +goose Up
-- A pool of ephemeral workers (spec 9.2). Tokens are kept as hashes.
CREATE TABLE worker_pools (
    id                  TEXT PRIMARY KEY,
    display_name        TEXT NOT NULL,
    enabled             INTEGER NOT NULL,
    token_hash          TEXT NOT NULL,
    token_prefix        TEXT NOT NULL,
    token_expire_time   INTEGER,
    old_token_hash      TEXT NOT NULL DEFAULT '',   -- enrolls until old_expire_time, after a rotation
    old_expire_time     INTEGER NOT NULL DEFAULT 0,
    max_workers         INTEGER NOT NULL,
    registration_ttl    INTEGER NOT NULL,           -- microseconds; 0 = the setting
    default_labels      TEXT NOT NULL CHECK (json_valid(default_labels)),
    default_max_tasks   INTEGER NOT NULL,
    lifetime_workers    INTEGER NOT NULL DEFAULT 0,
    stats               TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(stats)),  -- of the workers that are gone
    capabilities        TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(capabilities)), -- last reported by any
    last_enrollment_time INTEGER,
    last_seen_time      INTEGER,
    revision            INTEGER NOT NULL DEFAULT 1,
    create_time         INTEGER NOT NULL,
    update_time         INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX worker_pools_id_nocase ON worker_pools (id COLLATE NOCASE);

-- A worker (spec 9.3). pool_id has no foreign key: the workers of a deleted
-- pool drain and go.
CREATE TABLE workers (
    id                    TEXT PRIMARY KEY,
    display_name          TEXT NOT NULL,
    class                 INTEGER NOT NULL CHECK (class IN (1, 2)),  -- 1 persistent, 2 ephemeral
    pool_id               TEXT NOT NULL DEFAULT '',
    builtin               INTEGER NOT NULL DEFAULT 0,
    enabled               INTEGER NOT NULL DEFAULT 1,
    registration_hash     TEXT NOT NULL DEFAULT '',
    old_registration_hash TEXT NOT NULL DEFAULT '',
    old_expire_time       INTEGER NOT NULL DEFAULT 0,
    token_hash            TEXT NOT NULL DEFAULT '',   -- the session's worker token
    token_expire_time     INTEGER NOT NULL DEFAULT 0,
    previous_token_hash   TEXT NOT NULL DEFAULT '',   -- good until it expires
    previous_expire_time  INTEGER NOT NULL DEFAULT 0,
    registered            INTEGER NOT NULL DEFAULT 0, -- it has a session
    draining              INTEGER NOT NULL DEFAULT 0,
    state                 INTEGER NOT NULL,
    capabilities          TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(capabilities)),
    labels                TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(labels)),
    admin_max_tasks       INTEGER NOT NULL DEFAULT 0,
    reported_max_tasks    INTEGER NOT NULL DEFAULT 0,
    version               TEXT NOT NULL DEFAULT '',
    hostname              TEXT NOT NULL DEFAULT '',
    ip_address            TEXT NOT NULL DEFAULT '',
    stats                 TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(stats)),
    register_time         INTEGER,
    last_heartbeat_time   INTEGER,
    revision              INTEGER NOT NULL DEFAULT 1,
    create_time           INTEGER NOT NULL,
    update_time           INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX workers_id_nocase ON workers (id COLLATE NOCASE);
CREATE INDEX workers_token ON workers (token_hash);
CREATE INDEX transcode_tasks_worker ON transcode_tasks (assigned_worker_id);
