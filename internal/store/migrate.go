package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// MigrationStatus is how far Migrate has got.
type MigrationStatus struct {
	// Applied counts the migrations in the database, those of earlier runs
	// included, and Total those this program has.
	Applied, Total int
	Done, Failed   bool
}

// Migrate brings the database up to date with goose. Each migration is applied
// in its own transaction, so a failure leaves the ones before it in place. A
// database made by a newer version of the program is refused.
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
	db.setMigration(func(s *MigrationStatus) { *s = MigrationStatus{} })
	defer func() {
		db.setMigration(func(s *MigrationStatus) { s.Done, s.Failed = err == nil, err != nil })
	}()

	pool, err := sql.Open("sqlite", db.migrateDSN)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pool.Close()) }()
	pool.SetMaxOpenConns(1)

	versions, err := database.NewStore(database.DialectSQLite3, goose.DefaultTablename)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectCustom, pool, files,
		goose.WithStore(checkedStore{versions}),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return err
	}
	sources := provider.ListSources()
	appliedUpTo := func(version int64) int {
		return len(slices.DeleteFunc(slices.Clone(sources), func(s *goose.Source) bool { return s.Version > version }))
	}
	db.setMigration(func(s *MigrationStatus) { s.Total = len(sources) })

	// goose ignores versions it has no file for, so this has to be checked here.
	current, latest, err := provider.GetVersions(ctx)
	if err != nil {
		return err
	}
	if current > latest {
		return fmt.Errorf("database was created by a newer version of fractal (it has migration %d)", current)
	}
	db.setMigration(func(s *MigrationStatus) { s.Applied = appliedUpTo(current) })

	// One at a time, so that the status shows progress.
	for {
		result, err := provider.UpByOne(ctx)
		var partial *goose.PartialError
		switch {
		case errors.Is(err, goose.ErrNoNextVersion):
			db.setMigration(func(s *MigrationStatus) { s.Applied = s.Total })
			return nil
		case errors.As(err, &partial):
			// It also fails if another process applied it first.
			failed := partial.Failed.Source
			if v, verr := provider.GetDBVersion(ctx); verr == nil && v >= failed.Version {
				continue
			}
			return fmt.Errorf("migration %s: %w", failed.Path, partial.Err)
		case err != nil:
			return err
		}
		db.setMigration(func(s *MigrationStatus) { s.Applied = appliedUpTo(result.Source.Version) })
	}
}

// checkedStore is goose's record of applied migrations, which refuses to add one
// that leaves broken references. goose adds it in the transaction that ran the
// migration, so the refusal rolls the migration back.
type checkedStore struct{ database.Store }

func (s checkedStore) Insert(ctx context.Context, conn database.DBTxConn, req database.InsertRequest) error {
	if err := checkForeignKeys(ctx, conn); err != nil {
		return err
	}
	return s.Store.Insert(ctx, conn, req)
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
