-- +goose Up
CREATE TABLE users (
    id                     TEXT PRIMARY KEY,                 -- u_
    username               TEXT NOT NULL,
    username_key           TEXT NOT NULL UNIQUE,             -- filter.Fold(username)
    display_name           TEXT NOT NULL DEFAULT '',
    email                  TEXT NOT NULL DEFAULT '',
    password_hash          TEXT NOT NULL,                    -- Argon2id PHC string
    role                   INTEGER NOT NULL CHECK (role BETWEEN 1 AND 4),
    permission_overrides   TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(permission_overrides)),
    library_ids            TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(library_ids)),
    enabled                INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    preferences            TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(preferences)), -- protojson UserPreferences
    max_concurrent_streams INTEGER NOT NULL DEFAULT 0,
    last_sign_in_time      INTEGER,
    password_update_time   INTEGER NOT NULL,
    create_time            INTEGER NOT NULL,
    update_time            INTEGER NOT NULL
) STRICT;
-- At most one OWNER, whatever the code does.
CREATE UNIQUE INDEX users_one_owner ON users (role) WHERE role = 1;

-- One refresh-token family (spec 3.5). Revoking a session deletes its row.
CREATE TABLE sessions (
    id               TEXT PRIMARY KEY,                       -- s_
    user_id          TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    device_name      TEXT NOT NULL DEFAULT '',
    device_id        TEXT NOT NULL DEFAULT '',
    ip_address       TEXT NOT NULL DEFAULT '',
    user_agent       TEXT NOT NULL DEFAULT '',
    create_time      INTEGER NOT NULL,
    last_active_time INTEGER NOT NULL,
    expire_time      INTEGER NOT NULL
) STRICT;
CREATE INDEX sessions_user ON sessions (user_id, id);

-- Every refresh token a session has been given, kept after use so that reuse
-- can be recognised.
CREATE TABLE refresh_tokens (
    token_hash  TEXT PRIMARY KEY,                            -- hex SHA-256 of the token
    session_id  TEXT NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    create_time INTEGER NOT NULL,
    expire_time INTEGER NOT NULL,
    used_time   INTEGER                                      -- set when rotated
) STRICT;
CREATE INDEX refresh_tokens_session ON refresh_tokens (session_id);

INSERT INTO server_meta (key, value) VALUES ('server_id', lower(hex(randomblob(10))));
