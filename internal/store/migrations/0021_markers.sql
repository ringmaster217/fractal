-- +goose Up
-- Labelled ranges of an item that a player offers to skip (spec 6.7).
CREATE TABLE markers (
    id          TEXT PRIMARY KEY,                  -- mk_
    item_id     TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    type        INTEGER NOT NULL,
    start_us    INTEGER NOT NULL,
    end_us      INTEGER NOT NULL,
    skip_to_us  INTEGER,                           -- NULL = the end
    source      INTEGER NOT NULL,
    confidence  REAL NOT NULL DEFAULT 0,           -- DETECTED only
    task_id     TEXT NOT NULL DEFAULT '',
    enabled     INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    revision    INTEGER NOT NULL DEFAULT 1,
    create_time INTEGER NOT NULL,
    update_time INTEGER NOT NULL
) STRICT;
CREATE INDEX markers_item ON markers (item_id, start_us);

-- What detection has read of an item's file, and the fingerprints of an
-- episode's sound, which are compared across its season.
CREATE TABLE marker_analyses (
    item_id       TEXT PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    source_size   INTEGER NOT NULL,
    source_mtime  INTEGER NOT NULL,
    task_id       TEXT NOT NULL,
    head          BLOB,                            -- the fingerprint of the start
    tail          BLOB,                            -- and of the end
    tail_start_us INTEGER NOT NULL DEFAULT 0,
    create_time   INTEGER NOT NULL
) STRICT;

-- Markers that a person deleted, which are not to be made again.
CREATE TABLE dismissed_markers (
    item_id      TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    type         INTEGER NOT NULL,
    start_us     INTEGER NOT NULL,
    end_us       INTEGER NOT NULL,
    source_size  INTEGER NOT NULL,
    source_mtime INTEGER NOT NULL,
    PRIMARY KEY (item_id, type, start_us, end_us)
) STRICT;
