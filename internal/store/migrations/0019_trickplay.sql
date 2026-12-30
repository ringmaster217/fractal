-- +goose Up
-- One set of thumbnail sheets of an item: those of one width. The sheets are
-- {path}{width}/sheet-{index}.{jpg,webp} below the storage location.
CREATE TABLE trickplay_sets (
    item_id             TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    width               INTEGER NOT NULL,
    storage_location_id TEXT NOT NULL,
    path                TEXT NOT NULL,     -- the directory holding the widths
    revision            INTEGER NOT NULL,  -- goes up when the files are replaced
    height              INTEGER NOT NULL,
    interval_us         INTEGER NOT NULL,
    tile_columns        INTEGER NOT NULL,
    tile_rows           INTEGER NOT NULL,
    thumbnail_count     INTEGER NOT NULL,
    sheet_count         INTEGER NOT NULL,
    image_format        TEXT NOT NULL,     -- "jpeg" or "webp"
    size_bytes          INTEGER NOT NULL,
    source_size         INTEGER NOT NULL,  -- of the file it was made from
    source_mtime        INTEGER NOT NULL,
    task_id             TEXT NOT NULL,
    create_time         INTEGER NOT NULL,
    PRIMARY KEY (item_id, width)
) STRICT;
CREATE INDEX trickplay_location ON trickplay_sets (storage_location_id);
