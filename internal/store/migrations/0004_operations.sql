-- +goose Up
-- A long-running operation (spec 2.15). metadata, error and response are binary
-- protobuf: a google.protobuf.Any, a google.rpc.Status and an Any.
CREATE TABLE operations (
    id          TEXT PRIMARY KEY,                                -- op_
    user_id     TEXT REFERENCES users (id) ON DELETE SET NULL,   -- who started it; NULL = the server
    metadata    BLOB NOT NULL,
    done        INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0, 1)),
    error       BLOB,
    response    BLOB,
    create_time INTEGER NOT NULL,
    update_time INTEGER NOT NULL,
    end_time    INTEGER,                                         -- set with done
    CHECK ((done = 0 AND error IS NULL AND response IS NULL AND end_time IS NULL)
        OR (done = 1 AND end_time IS NOT NULL AND ((error IS NULL) <> (response IS NULL))))
) STRICT;
CREATE INDEX operations_created ON operations (create_time DESC, id);
CREATE INDEX operations_user ON operations (user_id, create_time DESC, id);
CREATE INDEX operations_done ON operations (done, end_time);
