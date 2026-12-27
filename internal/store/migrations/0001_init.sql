-- +goose Up
-- Facts about this server, such as the server_id of ServerInfo.
CREATE TABLE server_meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;
