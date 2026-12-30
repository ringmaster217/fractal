-- +goose Up
-- One encoded output of an item: a video rung, or one audio stream as one audio
-- profile encodes it.
CREATE TABLE renditions (
    item_id             TEXT NOT NULL REFERENCES items (id) ON DELETE CASCADE,
    profile_id          TEXT NOT NULL,
    stream_index        INTEGER NOT NULL,  -- of the source; 0 for video
    kind                INTEGER NOT NULL,  -- as transcode_tasks.type: 1 video, 3 audio
    storage_location_id TEXT NOT NULL,
    path                TEXT NOT NULL,     -- the directory, below the location
    revision            INTEGER NOT NULL,  -- goes up when the files are replaced
    size_bytes          INTEGER NOT NULL,
    info                TEXT NOT NULL CHECK (json_valid(info)),              -- protojson VideoRendition or AudioRendition
    segment_durations   TEXT NOT NULL CHECK (json_valid(segment_durations)), -- microseconds, in order
    spec                TEXT NOT NULL CHECK (json_valid(spec)),              -- protojson ProfileSpec it was made from
    source_size         INTEGER NOT NULL,  -- of the file it was made from
    source_mtime        INTEGER NOT NULL,
    create_time         INTEGER NOT NULL,
    PRIMARY KEY (item_id, profile_id, stream_index)
) STRICT;
CREATE INDEX renditions_location ON renditions (storage_location_id);
CREATE INDEX renditions_profile ON renditions (profile_id);
