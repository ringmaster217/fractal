-- +goose Up
-- A long-lived user-plane credential (spec 3.6). Only the hash of the secret is kept.
CREATE TABLE api_keys (
    id             TEXT PRIMARY KEY,                       -- ak_
    user_id        TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    display_name   TEXT NOT NULL,
    permissions    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(permissions)), -- Permission names; [] = all of the owner's
    prefix         TEXT NOT NULL,                          -- first 12 characters of the secret
    secret_hash    TEXT NOT NULL UNIQUE,                   -- hex SHA-256 of the secret
    expire_time    INTEGER,                                -- NULL = never
    last_used_time INTEGER,
    create_time    INTEGER NOT NULL
) STRICT;
CREATE INDEX api_keys_user ON api_keys (user_id, create_time, id);
CREATE INDEX sessions_user_created ON sessions (user_id, create_time, id);
