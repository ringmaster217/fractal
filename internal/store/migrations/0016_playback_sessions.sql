-- +goose Up
-- A stream being watched, and for a day afterwards one that was. item_id has no
-- foreign key: a session outlives its item, terminated, until it is cleared.
CREATE TABLE playback_sessions (
    id                  TEXT PRIMARY KEY,                       -- ps_
    user_id             TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    auth_session_id     TEXT NOT NULL,                          -- or '' with an API key
    api_key_id          TEXT NOT NULL,
    item_id             TEXT NOT NULL,
    item_kind           INTEGER NOT NULL,                       -- as items.kind
    library_id          TEXT NOT NULL,
    summary             TEXT NOT NULL CHECK (json_valid(summary)), -- protojson ItemSummary, as it was
    state               INTEGER NOT NULL,
    origin              INTEGER NOT NULL,
    device_name         TEXT NOT NULL,
    device_id           TEXT NOT NULL,
    client_name         TEXT NOT NULL,
    client_version      TEXT NOT NULL,
    ip_address          TEXT NOT NULL,
    user_agent          TEXT NOT NULL,
    position            INTEGER NOT NULL DEFAULT 0,
    duration            INTEGER NOT NULL,
    audio_language_code TEXT NOT NULL DEFAULT '',
    subtitle_track_id   TEXT NOT NULL DEFAULT '',
    subtitles_enabled   INTEGER NOT NULL DEFAULT 0,
    video_profile_id    TEXT NOT NULL DEFAULT '',
    bitrate_bps         INTEGER NOT NULL DEFAULT 0,
    bytes_delivered     INTEGER NOT NULL DEFAULT 0,
    segment_count       INTEGER NOT NULL DEFAULT 0,
    token_hash          BLOB,                                   -- NULL for an implicit session
    token_prefix        TEXT NOT NULL DEFAULT '',
    termination_reason  INTEGER NOT NULL DEFAULT 0,
    terminated_by       TEXT NOT NULL DEFAULT '',
    termination_message TEXT NOT NULL DEFAULT '',
    start_time          INTEGER NOT NULL,
    last_activity_time  INTEGER NOT NULL,
    expire_time         INTEGER NOT NULL,
    end_time            INTEGER,
    update_time         INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX playback_sessions_token ON playback_sessions (token_hash) WHERE token_hash IS NOT NULL;
CREATE INDEX playback_sessions_user ON playback_sessions (user_id, state);
CREATE INDEX playback_sessions_item ON playback_sessions (item_id);
CREATE INDEX playback_sessions_state ON playback_sessions (state, last_activity_time);
