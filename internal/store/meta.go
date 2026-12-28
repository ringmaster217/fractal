package store

import (
	"context"
	"database/sql"
	"errors"
)

// Keys of the server_meta table.
const (
	// MetaServerID is the stable, public ID of this server (ServerInfo.server_id).
	MetaServerID = "server_id"
	// MetaServerName is the only copy of the server's name. Setup writes it and
	// ServerInfo reads it. The Settings task must make Settings.server_name read
	// and write this value (or migrate it into its own row), not add a second
	// copy.
	MetaServerName = "server_name"
	// MetaTokenSigningKey is the base64 key that signs access tokens. It is a
	// secret: an export must never include it.
	MetaTokenSigningKey = "token_signing_key"
)

// GetMeta returns the value of a server_meta key.
func GetMeta(ctx context.Context, q Querier, key string) (value string, ok bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT value FROM server_meta WHERE key = ?", key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetMeta sets a server_meta key, replacing any value.
func SetMeta(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO server_meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value",
		key, value)
	return err
}

// InsertMetaIfAbsent sets a server_meta key unless it already has a value.
func InsertMetaIfAbsent(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO server_meta (key, value) VALUES (?, ?)", key, value)
	return err
}
