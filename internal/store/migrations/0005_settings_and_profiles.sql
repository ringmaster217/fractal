-- +goose Up
-- The Settings singleton (spec 7.1). value is protojson of Settings without
-- server_name (kept in server_meta), the TMDB key, etag and update_time.
-- The TMDB key is a secret and is kept apart, so that the JSON can be logged,
-- diffed or exported without it: an export must leave tmdb_api_key out.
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
