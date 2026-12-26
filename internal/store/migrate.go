package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"time"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

var migrationName = regexp.MustCompile(`^([0-9]{4})_[a-z0-9_]+\.sql$`)

// MigrationStatus is how far Migrate has got.
type MigrationStatus struct {
	// Applied counts the migrations in the database, those of earlier runs
	// included, and Total those this program has.
	Applied, Total int
	Done, Failed   bool
}

// Migrate brings the database up to date. Each migration is applied in its own
// transaction, so a failure leaves the ones before it in place. A database made
// by a newer version of the program is refused.
func (db *DB) Migrate(ctx context.Context) error {
	files, err := fs.Sub(migrationFiles, "migrations")
	if err != nil {
		return err
	}
	return db.migrate(ctx, files)
}

// Migration is the status of Migrate. It is safe to call while Migrate runs.
func (db *DB) Migration() MigrationStatus {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.migration
}

func (db *DB) setMigration(update func(*MigrationStatus)) {
	db.mu.Lock()
	defer db.mu.Unlock()
	update(&db.migration)
}

// migrate applies the *.sql files at the root of files.
func (db *DB) migrate(ctx context.Context, files fs.FS) (err error) {
	defer func() {
		db.setMigration(func(s *MigrationStatus) { s.Done, s.Failed = err == nil, err != nil })
	}()

	names, err := migrationNames(files)
	if err != nil {
		return err
	}
	db.setMigration(func(s *MigrationStatus) { *s = MigrationStatus{Total: len(names)} })

	// One connection for the whole run, with foreign keys off: a migration that
	// rebuilds a table drops the old one, which would cascade to the rows that
	// refer to it. The pragma does nothing inside a transaction, so it comes
	// first.
	conn, err := db.write.Conn(ctx)
	if err != nil {
		return err
	}
	// The connection is thrown away rather than switched back, so that no later
	// write can run without foreign keys. The pool opens another.
	defer func() {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY, name TEXT NOT NULL, apply_time INTEGER NOT NULL) STRICT`); err != nil {
		return err
	}

	applied, err := appliedMigrations(ctx, conn)
	if err != nil {
		return err
	}
	for version, name := range applied {
		if version > len(names) {
			return fmt.Errorf("database was created by a newer version of fractal (it has migration %s)", name)
		}
		if names[version-1] != name {
			return fmt.Errorf("database has migration %s where this program has %s", name, names[version-1])
		}
	}
	db.setMigration(func(s *MigrationStatus) { s.Applied = len(applied) })

	for i, name := range names {
		version := i + 1
		if _, ok := applied[version]; ok {
			continue
		}
		script, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		if err := applyMigration(ctx, conn, version, name, string(script)); err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		db.setMigration(func(s *MigrationStatus) { s.Applied++ })
	}
	return nil
}

// migrationNames returns the migrations in order. They are named NNNN_name.sql
// and numbered from 1 without gaps.
func migrationNames(files fs.FS) ([]string, error) {
	// Sorted by name, and so by number.
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return nil, err
	}
	for i, name := range names {
		m := migrationName.FindStringSubmatch(name)
		if m == nil {
			return nil, fmt.Errorf("migration %s is not named NNNN_name.sql", name)
		}
		if n, err := strconv.Atoi(m[1]); err != nil || n != i+1 {
			return nil, fmt.Errorf("migration %s should be number %d", name, i+1)
		}
	}
	return names, nil
}

func appliedMigrations(ctx context.Context, q Querier) (map[int]string, error) {
	rows, err := q.QueryContext(ctx, "SELECT version, name FROM schema_migrations")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	applied := map[int]string{}
	for rows.Next() {
		var version int
		var name string
		if err := rows.Scan(&version, &name); err != nil {
			return nil, err
		}
		applied[version] = name
	}
	return applied, rows.Err()
}

func applyMigration(ctx context.Context, conn *sql.Conn, version int, name, script string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Another process may have applied it since the list was read.
	var other string
	switch err := tx.QueryRowContext(ctx, "SELECT name FROM schema_migrations WHERE version = ?", version).Scan(&other); {
	case err == nil && other == name:
		return nil
	case err == nil:
		return fmt.Errorf("database has migration %s in its place", other)
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}

	if _, err := tx.ExecContext(ctx, script); err != nil {
		return err
	}
	if err := checkForeignKeys(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version, name, apply_time) VALUES (?, ?, ?)",
		version, name, time.Now().UnixMicro()); err != nil {
		return err
	}
	return tx.Commit()
}

// checkForeignKeys finds rows that refer to nothing, which SQLite does not
// reject while foreign keys are off.
func checkForeignKeys(ctx context.Context, q Querier) error {
	rows, err := q.QueryContext(ctx, "PRAGMA foreign_key_check")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var table, parent string
		var rowid sql.NullInt64
		var index int
		if err := rows.Scan(&table, &rowid, &parent, &index); err != nil {
			return err
		}
		return fmt.Errorf("leaves rows of %s referring to missing rows of %s", table, parent)
	}
	return rows.Err()
}
