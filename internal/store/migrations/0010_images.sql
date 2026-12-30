-- +goose Up
-- The stored bytes of an image, addressed by their hash. Downloaded ones are a
-- cache that may be dropped; uploaded ones are kept.
CREATE TABLE image_files (
    id             TEXT PRIMARY KEY,           -- img_ and the hash of the bytes
    format         TEXT NOT NULL CHECK (format IN ('jpg', 'png')),
    width          INTEGER NOT NULL,
    height         INTEGER NOT NULL,
    size_bytes     INTEGER NOT NULL,
    variant_bytes  INTEGER NOT NULL DEFAULT 0, -- of the resized copies on disk
    blurhash       TEXT NOT NULL,
    dominant_color TEXT NOT NULL,
    uploaded       INTEGER NOT NULL CHECK (uploaded IN (0, 1)),
    access_time    INTEGER NOT NULL,
    create_time    INTEGER NOT NULL
) STRICT;

-- An image to be downloaded. Its id, a hash of the URL, serves until the bytes
-- are there, and after.
CREATE TABLE image_sources (
    id           TEXT PRIMARY KEY,
    source_uri   TEXT NOT NULL UNIQUE,
    file_id      TEXT REFERENCES image_files (id) ON DELETE SET NULL,
    content_id   TEXT NOT NULL DEFAULT '',    -- the hash of what it last gave, kept when the file is dropped
    state        INTEGER NOT NULL DEFAULT 1,  -- Image.CacheState
    error        BLOB,                        -- binary google.rpc.Status
    width        INTEGER NOT NULL DEFAULT 0,  -- as the provider says
    height       INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX image_sources_file ON image_sources (file_id);
CREATE INDEX image_sources_content ON image_sources (content_id);

-- The images of a title, season, person or user: one of each type is selected,
-- and the others are alternates. owner is an ID, or "{show}/{season}".
CREATE TABLE image_uses (
    owner     TEXT NOT NULL,
    type      INTEGER NOT NULL,                -- Image.Type
    source_id TEXT REFERENCES image_sources (id) ON DELETE CASCADE,
    file_id   TEXT REFERENCES image_files (id) ON DELETE CASCADE, -- an upload
    selected  INTEGER NOT NULL DEFAULT 0 CHECK (selected IN (0, 1)),
    language  TEXT NOT NULL DEFAULT '',
    position  INTEGER NOT NULL DEFAULT 0,
    CHECK ((source_id IS NULL) != (file_id IS NULL))
) STRICT;
CREATE INDEX image_uses_owner ON image_uses (owner, type);
CREATE INDEX image_uses_source ON image_uses (source_id);
CREATE INDEX image_uses_file ON image_uses (file_id);

-- The types for which someone chose the image, or chose to have none: a
-- metadata lookup does not change their selection.
CREATE TABLE image_choices (
    owner TEXT NOT NULL,
    type  INTEGER NOT NULL,
    PRIMARY KEY (owner, type)
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER items_images AFTER DELETE ON items BEGIN
    DELETE FROM image_uses WHERE owner = OLD.id;
    DELETE FROM image_choices WHERE owner = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER tv_shows_images AFTER DELETE ON tv_shows BEGIN
    DELETE FROM image_uses WHERE owner = OLD.id;
    DELETE FROM image_choices WHERE owner = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER seasons_images AFTER DELETE ON seasons BEGIN
    DELETE FROM image_uses WHERE owner = OLD.tv_show_id || '/' || OLD.season_number;
    DELETE FROM image_choices WHERE owner = OLD.tv_show_id || '/' || OLD.season_number;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER people_images AFTER DELETE ON people BEGIN
    DELETE FROM image_uses WHERE owner = OLD.id;
    DELETE FROM image_choices WHERE owner = OLD.id;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER users_images AFTER DELETE ON users BEGIN
    DELETE FROM image_uses WHERE owner = OLD.id;
END;
-- +goose StatementEnd
