-- +goose Up

-- value is the protojson Export; the columns beside it are what lists filter
-- and sort by.
CREATE TABLE exports (
    id          TEXT PRIMARY KEY,                        -- ex_
    value       TEXT NOT NULL CHECK (json_valid(value)),
    state       INTEGER NOT NULL,
    created_by  TEXT NOT NULL,
    subject     TEXT NOT NULL DEFAULT '',                -- the user of an export of one's data
    create_time INTEGER NOT NULL,
    expire_time INTEGER
) STRICT;
CREATE INDEX exports_created ON exports (create_time, id);

CREATE TABLE imports (
    id          TEXT PRIMARY KEY,                        -- im_
    value       TEXT NOT NULL CHECK (json_valid(value)), -- the protojson Import
    state       INTEGER NOT NULL,
    created_by  TEXT NOT NULL,
    create_time INTEGER NOT NULL
) STRICT;
CREATE INDEX imports_created ON imports (create_time, id);
