package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/ringmaster217/fractal/internal/filter"
)

// Filters that use ":" call filter.FoldFunc. Functions are registered for the
// whole process, and registering one twice panics, so nothing else may.
func init() {
	sqlite.MustRegisterDeterministicScalarFunction(filter.FoldFunc, 1,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			if s, ok := args[0].(string); ok {
				return filter.Fold(s), nil
			}
			return nil, nil
		})
}

// DB is the database: one connection that writes and a pool that only reads.
type DB struct {
	write, read *sql.DB
	// migrateDSN opens the connection Migrate uses, which has foreign keys off:
	// a migration that rebuilds a table drops the old one, which would cascade
	// to the rows that refer to it.
	migrateDSN string

	mu        sync.Mutex
	migration MigrationStatus
}

// Querier runs queries: *sql.DB, *sql.Tx and *sql.Conn.
type Querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// uriPath is the path of the file URI for an absolute path. C:\x has to be
// written file:///C:/x, or SQLite reads the drive as a host.
func uriPath(path string) string {
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

// Open opens the database file at path, creating it if there is none. It does
// not migrate it.
func Open(ctx context.Context, path string) (*DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// Created here so that only the owner can read it: it will hold password
	// hashes. SQLite takes an empty file for an empty database, and gives the
	// WAL files the same mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	pragmas := []string{
		"busy_timeout(5000)",
		"journal_mode(WAL)",
		// A revoked token must not come back after a power failure.
		"synchronous(FULL)",
	}
	with := func(extra ...string) []string { return slices.Concat(pragmas, extra) }
	writeParams := url.Values{"_pragma": with("foreign_keys(1)"), "_txlock": {"immediate"}}
	readParams := url.Values{"_pragma": with("foreign_keys(1)", "query_only(1)")}
	migrateParams := url.Values{"_pragma": with("foreign_keys(0)"), "_txlock": {"immediate"}}
	// The path is escaped, so that "?", "#" and "%" in it are not syntax.
	dsn := func(params url.Values) string {
		u := url.URL{Scheme: "file", Path: uriPath(path), RawQuery: params.Encode()}
		return u.String()
	}

	write, err := sql.Open("sqlite", dsn(writeParams))
	if err != nil {
		return nil, err
	}
	write.SetMaxOpenConns(1)
	write.SetMaxIdleConns(1)

	// The writer goes first, as it is what turns WAL on. Some file systems
	// refuse it without an error.
	var mode string
	if err := write.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return nil, errors.Join(err, write.Close())
	}
	if mode != "wal" {
		return nil, errors.Join(fmt.Errorf("write-ahead logging is not available here (journal mode %q)", mode), write.Close())
	}

	read, err := sql.Open("sqlite", dsn(readParams))
	if err != nil {
		return nil, errors.Join(err, write.Close())
	}
	readers := max(4, runtime.NumCPU())
	read.SetMaxOpenConns(readers)
	read.SetMaxIdleConns(readers)
	return &DB{write: write, read: read, migrateDSN: dsn(migrateParams)}, nil
}

// Close closes the database.
func (db *DB) Close() error {
	return errors.Join(db.read.Close(), db.write.Close())
}

// Backup writes a compact copy of the database to path, which must not exist.
// It can be taken while the database is in use. The copy holds what the
// database holds, password hashes too, and only the owner can read it.
func (db *DB) Backup(ctx context.Context, path string) error {
	// SQLite fills an empty file, and keeps its mode.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if _, err := db.write.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}

// Ping checks that the database can be read.
func (db *DB) Ping(ctx context.Context) error {
	var one int
	return db.read.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

// Reader runs reads of a single statement. Use Read when several statements
// must see the same data.
func (db *DB) Reader() Querier { return db.read }

// Read calls fn with a transaction that sees one snapshot and cannot write. It
// returns fn's error unchanged.
func (db *DB) Read(ctx context.Context, fn func(*sql.Tx) error) error {
	return transact(ctx, db.read, fn)
}

// Write calls fn in a transaction that is committed if fn returns nil and
// rolled back if it returns an error or panics. It returns fn's error
// unchanged. Writes run one at a time: fn must use only tx, as calling Write
// inside fn blocks until ctx ends.
func (db *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	return transact(ctx, db.write, fn)
}

func transact(ctx context.Context, pool *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Does nothing after a commit.
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// IsUniqueViolation reports whether err is a primary key or unique constraint
// failing.
func IsUniqueViolation(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) &&
		(e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE || e.Code() == sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY)
}

// IsForeignKeyViolation reports whether err is a foreign key constraint
// failing.
func IsForeignKeyViolation(err error) bool {
	var e *sqlite.Error
	return errors.As(err, &e) && e.Code() == sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY
}
