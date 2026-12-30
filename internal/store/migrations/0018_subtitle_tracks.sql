-- +goose Up
-- Servable subtitle tracks (spec 6.1). The file as it was ingested is kept in
-- the data directory, under the track's ID; timing is applied when it is read.
CREATE TABLE subtitle_tracks (
    id                  TEXT PRIMARY KEY,        -- sub_
    item_id             TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    language_code       TEXT NOT NULL,
    display_label       TEXT NOT NULL,           -- '' = made from the language and flags
    format              INTEGER NOT NULL,
    origin              INTEGER NOT NULL,
    source_stream_index INTEGER NOT NULL DEFAULT 0,  -- EMBEDDED
    source_file_path    TEXT NOT NULL DEFAULT '',    -- SIDECAR
    -- The file the track came out of, the sidecar or the video, as it was then.
    source_size         INTEGER NOT NULL DEFAULT 0,
    source_mtime        INTEGER NOT NULL DEFAULT 0,
    uploaded_by_user_id TEXT NOT NULL DEFAULT '',
    is_forced           INTEGER NOT NULL DEFAULT 0 CHECK (is_forced IN (0, 1)),
    is_hearing_impaired INTEGER NOT NULL DEFAULT 0 CHECK (is_hearing_impaired IN (0, 1)),
    is_default          INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    enabled             INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    offset_us           INTEGER NOT NULL DEFAULT 0,
    rate_factor         REAL NOT NULL DEFAULT 1,
    anchor_us           INTEGER NOT NULL DEFAULT 0,
    sync_state          INTEGER NOT NULL DEFAULT 1,
    last_alignment      BLOB,                    -- binary AlignmentResult
    cue_count           INTEGER NOT NULL,
    size_bytes          INTEGER NOT NULL,
    character_encoding  TEXT NOT NULL,
    first_cue_us        INTEGER NOT NULL,
    last_cue_us         INTEGER NOT NULL,
    revision            INTEGER NOT NULL DEFAULT 1,
    create_time         INTEGER NOT NULL,
    update_time         INTEGER NOT NULL
) STRICT;
CREATE INDEX subtitle_tracks_item ON subtitle_tracks (item_id, create_time);

-- Streams and sidecar files that a scan is not to make a track of again: those
-- whose track was deleted, and those that could not be read.
CREATE TABLE dismissed_subtitles (
    item_id             TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    origin              INTEGER NOT NULL,
    source_stream_index INTEGER NOT NULL DEFAULT 0,
    source_file_path    TEXT NOT NULL DEFAULT '',
    source_size         INTEGER NOT NULL DEFAULT 0,
    source_mtime        INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (item_id, origin, source_stream_index, source_file_path)
) STRICT;
