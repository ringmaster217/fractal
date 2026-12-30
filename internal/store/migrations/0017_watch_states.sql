-- +goose Up
-- What a user has watched of a movie or episode, or that they like a show.
CREATE TABLE watch_states (
    user_id             TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    item_id             TEXT REFERENCES items (id) ON DELETE CASCADE,
    tv_show_id          TEXT REFERENCES tv_shows (id) ON DELETE CASCADE,
    position            INTEGER NOT NULL DEFAULT 0,             -- microseconds
    played              INTEGER NOT NULL DEFAULT 0 CHECK (played IN (0, 1)),
    play_count          INTEGER NOT NULL DEFAULT 0,
    counted             INTEGER NOT NULL DEFAULT 0 CHECK (counted IN (0, 1)), -- this viewing is in play_count
    favorite            INTEGER NOT NULL DEFAULT 0 CHECK (favorite IN (0, 1)),
    audio_language_code TEXT NOT NULL DEFAULT '',
    subtitle_track_id   TEXT NOT NULL DEFAULT '',
    subtitles_enabled   INTEGER NOT NULL DEFAULT 0 CHECK (subtitles_enabled IN (0, 1)),
    last_profile_id     TEXT NOT NULL DEFAULT '',
    last_device_id      TEXT NOT NULL DEFAULT '',
    last_device_name    TEXT NOT NULL DEFAULT '',
    first_played_time   INTEGER,
    last_played_time    INTEGER,
    played_time         INTEGER,
    update_time         INTEGER NOT NULL,
    CHECK ((item_id IS NULL) != (tv_show_id IS NULL))
) STRICT;
CREATE UNIQUE INDEX watch_states_item ON watch_states (user_id, item_id) WHERE item_id IS NOT NULL;
CREATE UNIQUE INDEX watch_states_show ON watch_states (user_id, tv_show_id) WHERE tv_show_id IS NOT NULL;
CREATE INDEX watch_states_played ON watch_states (user_id, last_played_time);
CREATE INDEX watch_states_of_item ON watch_states (item_id);
CREATE INDEX watch_states_of_show ON watch_states (tv_show_id);
