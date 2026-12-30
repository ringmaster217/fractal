-- +goose Up
-- How much of an item can be played: a PlaybackInfo.State, 1 until it has
-- renditions.
ALTER TABLE items ADD COLUMN playback_state INTEGER NOT NULL DEFAULT 1;

CREATE TABLE people (
    id                   TEXT PRIMARY KEY,   -- p_
    name                 TEXT NOT NULL,
    sort_name            TEXT NOT NULL DEFAULT '',
    biography            TEXT NOT NULL DEFAULT '',
    birth_date           TEXT,
    death_date           TEXT,
    birth_place          TEXT NOT NULL DEFAULT '',
    known_for_department TEXT NOT NULL DEFAULT '',
    tmdb_id              INTEGER NOT NULL DEFAULT 0,
    imdb_id              TEXT NOT NULL DEFAULT '',
    create_time          INTEGER NOT NULL,
    update_time          INTEGER NOT NULL
) STRICT;
CREATE INDEX people_tmdb ON people (tmdb_id) WHERE tmdb_id > 0;
CREATE INDEX people_sort ON people (sort_name COLLATE NOCASE, id);

-- A part someone had in a movie or episode (item_id), a show (tv_show_id), or
-- a season of one (tv_show_id and season_number).
CREATE TABLE credits (
    credit_id     TEXT PRIMARY KEY,
    person_id     TEXT NOT NULL REFERENCES people (id) ON DELETE CASCADE,
    item_id       TEXT REFERENCES items (id) ON DELETE CASCADE,
    tv_show_id    TEXT REFERENCES tv_shows (id) ON DELETE CASCADE,
    season_number INTEGER,
    credit_type   INTEGER NOT NULL CHECK (credit_type IN (1, 2)),  -- 1 cast, 2 crew
    character     TEXT NOT NULL DEFAULT '',
    job           TEXT NOT NULL DEFAULT '',
    department    TEXT NOT NULL DEFAULT '',
    credit_order  INTEGER NOT NULL DEFAULT 0,
    CHECK ((item_id IS NULL) != (tv_show_id IS NULL)),
    FOREIGN KEY (tv_show_id, season_number) REFERENCES seasons (tv_show_id, season_number) ON DELETE CASCADE
) STRICT;
CREATE INDEX credits_person ON credits (person_id);
CREATE INDEX credits_item ON credits (item_id);
CREATE INDEX credits_show ON credits (tv_show_id, season_number);

CREATE INDEX movies_sort ON movies (sort_title COLLATE NOCASE, id);
