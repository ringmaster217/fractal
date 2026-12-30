-- +goose Up
-- A library (spec 7.7). directories are canonical paths.
CREATE TABLE libraries (
    id                     TEXT PRIMARY KEY,
    display_name           TEXT NOT NULL,
    content_type           INTEGER NOT NULL CHECK (content_type IN (1, 2)),
    directories            TEXT NOT NULL CHECK (json_valid(directories)),
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    metadata_language      TEXT NOT NULL DEFAULT '',
    scan_state             INTEGER NOT NULL DEFAULT 1,
    last_scan_time         INTEGER,
    last_scan_operation_id TEXT NOT NULL DEFAULT '',
    last_scan_error        BLOB,                                -- binary google.rpc.Status
    revision               INTEGER NOT NULL DEFAULT 1,
    create_time            INTEGER NOT NULL,
    update_time            INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX libraries_id_nocase ON libraries (id COLLATE NOCASE);

-- What a movie and an episode have in common: the source file. Other tables
-- (renditions, watch states, subtitles) refer to this one.
CREATE TABLE items (
    id            TEXT PRIMARY KEY,                              -- m_ or ep_
    kind          INTEGER NOT NULL CHECK (kind IN (1, 2)),       -- 1 movie, 2 episode
    library_id    TEXT NOT NULL REFERENCES libraries (id) ON DELETE CASCADE,
    file_path     TEXT NOT NULL,
    file_size     INTEGER NOT NULL,
    file_mtime    INTEGER NOT NULL,
    source        TEXT NOT NULL CHECK (json_valid(source)),     -- protojson MediaSource
    duration      INTEGER NOT NULL DEFAULT 0,                   -- microseconds
    missing_since INTEGER,                                      -- set while the file is gone
    revision      INTEGER NOT NULL DEFAULT 1,
    create_time   INTEGER NOT NULL,
    update_time   INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX items_path ON items (library_id, file_path);
CREATE INDEX items_created ON items (create_time);

CREATE TABLE movies (
    id              TEXT PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    scan_key        TEXT NOT NULL,           -- the parsed title and year, to find the movie again
    scan_title      TEXT NOT NULL,
    scan_year       INTEGER NOT NULL DEFAULT 0,
    title           TEXT NOT NULL,
    sort_title      TEXT NOT NULL DEFAULT '',
    original_title  TEXT NOT NULL DEFAULT '',
    overview        TEXT NOT NULL DEFAULT '',
    tagline         TEXT NOT NULL DEFAULT '',
    release_date    TEXT,
    runtime         INTEGER,
    genres          TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(genres)),
    studios         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(studios)),
    content_rating  TEXT NOT NULL DEFAULT '',
    tmdb_id         INTEGER NOT NULL DEFAULT 0,
    imdb_id         TEXT NOT NULL DEFAULT '',
    metadata_state  INTEGER NOT NULL DEFAULT 1,
    metadata_locked INTEGER NOT NULL DEFAULT 0 CHECK (metadata_locked IN (0, 1))
) STRICT;

CREATE TABLE tv_shows (
    id              TEXT PRIMARY KEY,        -- tv_
    library_id      TEXT NOT NULL REFERENCES libraries (id) ON DELETE CASCADE,
    scan_key        TEXT NOT NULL,
    scan_title      TEXT NOT NULL,
    scan_year       INTEGER NOT NULL DEFAULT 0,
    title           TEXT NOT NULL,
    sort_title      TEXT NOT NULL DEFAULT '',
    overview        TEXT NOT NULL DEFAULT '',
    first_air_date  TEXT,
    last_air_date   TEXT,
    status          INTEGER NOT NULL DEFAULT 0,
    genres          TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(genres)),
    networks        TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(networks)),
    content_rating  TEXT NOT NULL DEFAULT '',
    tmdb_id         INTEGER NOT NULL DEFAULT 0,
    tvdb_id         TEXT NOT NULL DEFAULT '',
    metadata_state  INTEGER NOT NULL DEFAULT 1,
    metadata_locked INTEGER NOT NULL DEFAULT 0 CHECK (metadata_locked IN (0, 1)),
    revision        INTEGER NOT NULL DEFAULT 1,
    create_time     INTEGER NOT NULL,
    update_time     INTEGER NOT NULL
) STRICT;
CREATE UNIQUE INDEX tv_shows_scan_key ON tv_shows (library_id, scan_key);

CREATE TABLE seasons (
    tv_show_id      TEXT NOT NULL REFERENCES tv_shows (id) ON DELETE CASCADE,
    season_number   INTEGER NOT NULL,
    title           TEXT NOT NULL DEFAULT '',
    overview        TEXT NOT NULL DEFAULT '',
    air_date        TEXT,
    tmdb_id         INTEGER NOT NULL DEFAULT 0,
    metadata_locked INTEGER NOT NULL DEFAULT 0 CHECK (metadata_locked IN (0, 1)),
    revision        INTEGER NOT NULL DEFAULT 1,
    create_time     INTEGER NOT NULL,
    update_time     INTEGER NOT NULL,
    PRIMARY KEY (tv_show_id, season_number)
) STRICT;

CREATE TABLE episodes (
    id                 TEXT PRIMARY KEY REFERENCES items (id) ON DELETE CASCADE,
    tv_show_id         TEXT NOT NULL REFERENCES tv_shows (id) ON DELETE CASCADE,
    season_number      INTEGER NOT NULL,
    episode_number     INTEGER NOT NULL,
    end_episode_number INTEGER NOT NULL DEFAULT 0,
    title              TEXT NOT NULL DEFAULT '',
    overview           TEXT NOT NULL DEFAULT '',
    air_date           TEXT,
    runtime            INTEGER,
    tmdb_id            INTEGER NOT NULL DEFAULT 0,
    metadata_state     INTEGER NOT NULL DEFAULT 1,
    metadata_locked    INTEGER NOT NULL DEFAULT 0 CHECK (metadata_locked IN (0, 1))
) STRICT;
CREATE INDEX episodes_show ON episodes (tv_show_id, season_number, episode_number, id);

-- Files that could not be probed, so that they are tried again only once they
-- change.
CREATE TABLE unreadable_files (
    library_id TEXT NOT NULL REFERENCES libraries (id) ON DELETE CASCADE,
    file_path  TEXT NOT NULL,
    file_size  INTEGER NOT NULL,
    file_mtime INTEGER NOT NULL,
    PRIMARY KEY (library_id, file_path)
) STRICT;
