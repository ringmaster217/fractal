-- +goose Up
-- A storage location (spec 7.8). path is canonical. Health and free space are
-- kept in memory only.
CREATE TABLE storage_locations (
    id             TEXT PRIMARY KEY,
    display_name   TEXT NOT NULL DEFAULT '',
    path           TEXT NOT NULL UNIQUE,
    enabled        INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    is_default     INTEGER NOT NULL DEFAULT 0 CHECK (is_default IN (0, 1)),
    reserved_bytes INTEGER NOT NULL DEFAULT 0 CHECK (reserved_bytes >= 0),
    revision       INTEGER NOT NULL DEFAULT 1,
    create_time    INTEGER NOT NULL,
    update_time    INTEGER NOT NULL
) STRICT;

-- At most one location is the default.
CREATE UNIQUE INDEX storage_locations_one_default ON storage_locations (is_default) WHERE is_default = 1;
