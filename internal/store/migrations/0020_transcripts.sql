-- +goose Up
-- The transcript of an item: at most one. Its text is
-- {path}transcript.json below the storage location.
CREATE TABLE transcripts (
    item_id             TEXT PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    storage_location_id TEXT NOT NULL,
    path                TEXT NOT NULL,
    revision            INTEGER NOT NULL,  -- goes up when the file is replaced
    language_code       TEXT NOT NULL,
    language_confidence REAL NOT NULL,
    model               TEXT NOT NULL,
    engine_version      TEXT NOT NULL,
    duration_us         INTEGER NOT NULL,  -- of the source
    segment_count       INTEGER NOT NULL,
    word_count          INTEGER NOT NULL,
    size_bytes          INTEGER NOT NULL,
    source_size         INTEGER NOT NULL,  -- of the file it was made from
    source_mtime        INTEGER NOT NULL,
    task_id             TEXT NOT NULL,
    queued_time         INTEGER NOT NULL,  -- when the task was created
    create_time         INTEGER NOT NULL
) STRICT;
CREATE INDEX transcripts_location ON transcripts (storage_location_id);
