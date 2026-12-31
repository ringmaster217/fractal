package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
)

// open returns a database that has not been migrated.
func open(t testing.TB, path string) *DB {
	t.Helper()
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func newDB(t testing.TB) *DB {
	t.Helper()
	return open(t, filepath.Join(t.TempDir(), "fractal.db"))
}

// run executes a statement in its own write transaction.
func run(t testing.TB, db *DB, query string, args ...any) error {
	t.Helper()
	return db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	})
}

func must(t testing.TB, db *DB, query string, args ...any) {
	t.Helper()
	if err := run(t, db, query, args...); err != nil {
		t.Fatal(err)
	}
}

func one[T any](t testing.TB, q Querier, query string, args ...any) T {
	t.Helper()
	var v T
	if err := q.QueryRowContext(t.Context(), query, args...).Scan(&v); err != nil {
		t.Fatal(query, err)
	}
	return v
}

func TestOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a b ?mode=memory #1 %41")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "x?y#z.db")
	db := open(t, path)
	must(t, db, "CREATE TABLE x (v INTEGER) STRICT")
	must(t, db, "INSERT INTO x VALUES (1)")

	for _, name := range []string{path, path + "-wal"} {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %o", name, info.Mode().Perm())
		}
	}
	if err := db.Ping(t.Context()); err != nil {
		t.Error(err)
	}
	if got := one[int](t, db.Reader(), "SELECT v FROM x"); got != 1 {
		t.Errorf("v = %d", got)
	}
	// The pragmas, on the writer and on a reader.
	check := func(tx *sql.Tx) error {
		for pragma, want := range map[string]string{"journal_mode": "wal", "foreign_keys": "1", "synchronous": "2", "busy_timeout": "5000"} {
			if got := one[string](t, tx, "PRAGMA "+pragma); got != want {
				t.Errorf("%s = %s, want %s", pragma, got, want)
			}
		}
		return nil
	}
	if err := errors.Join(db.Write(t.Context(), check), db.Read(t.Context(), check)); err != nil {
		t.Error(err)
	}
}

func TestOpenFails(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "junk.db")
	if err := os.WriteFile(junk, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, junk, filepath.Join(dir, "missing", "x.db")} {
		if db, err := Open(t.Context(), path); err == nil {
			t.Errorf("opened %s", path)
			_ = db.Close()
		}
	}
}

func TestWrite(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE x (v INTEGER PRIMARY KEY) STRICT")
	insert := func(tx *sql.Tx) {
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO x VALUES (1)"); err != nil {
			t.Fatal(err)
		}
	}

	want := apierr.NotFound("gone")
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		insert(tx)
		return want
	})
	if err != error(want) { //nolint:errorlint // identity is what is tested
		t.Errorf("Write = %v, want fn's error unchanged", err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no panic")
			}
		}()
		_ = db.Write(t.Context(), func(tx *sql.Tx) error {
			insert(tx)
			panic("boom")
		})
	}()
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM x"); n != 0 {
		t.Errorf("%d rows were not rolled back", n)
	}

	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			// Reads, then writes: without BEGIN IMMEDIATE and a single writer
			// this would fail as busy.
			err := db.Write(t.Context(), func(tx *sql.Tx) error {
				var n int
				if err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM x").Scan(&n); err != nil {
					return err
				}
				_, err := tx.ExecContext(t.Context(), "INSERT INTO x VALUES (?)", n)
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM x"); n != 50 {
		t.Errorf("%d rows, want 50", n)
	}
}

func TestWriteAfterCancel(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE x (v INTEGER) STRICT")
	for i := range 20 {
		ctx, cancel := context.WithCancel(t.Context())
		err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO x VALUES (?)", i); err != nil {
				return err
			}
			cancel()
			return nil
		})
		if err == nil {
			t.Fatal("a cancelled write was committed")
		}
		must(t, db, "INSERT INTO x VALUES (-1)")
	}
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM x WHERE v >= 0"); n != 0 {
		t.Errorf("%d cancelled rows were kept", n)
	}
}

func TestFailedCommit(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE p (id INTEGER PRIMARY KEY) STRICT")
	must(t, db, "CREATE TABLE c (p INTEGER REFERENCES p DEFERRABLE INITIALLY DEFERRED) STRICT")
	// The constraint is only checked by COMMIT, which must not leave the
	// writer inside the transaction.
	if err := run(t, db, "INSERT INTO c VALUES (7)"); !IsForeignKeyViolation(err) {
		t.Fatalf("Write = %v", err)
	}
	must(t, db, "INSERT INTO p VALUES (7)")
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM c"); n != 0 {
		t.Errorf("%d rows in c", n)
	}
}

func TestRead(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE x (v INTEGER) STRICT")
	err := db.Read(t.Context(), func(tx *sql.Tx) error {
		count := func() int { return one[int](t, tx, "SELECT count(*) FROM x") }
		if n := count(); n != 0 {
			t.Errorf("count = %d", n)
		}
		must(t, db, "INSERT INTO x VALUES (1)") // not blocked by the reader
		if n := count(); n != 0 {
			t.Errorf("count = %d, want the snapshot", n)
		}
		if _, err := tx.ExecContext(t.Context(), "INSERT INTO x VALUES (2)"); err == nil {
			t.Error("a read transaction wrote")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.read.ExecContext(t.Context(), "DELETE FROM x"); err == nil {
		t.Error("the read pool wrote")
	}
	want := apierr.NotFound("gone")
	err = db.Read(t.Context(), func(*sql.Tx) error { return want })
	if err != error(want) { //nolint:errorlint // identity is what is tested
		t.Errorf("Read = %v", err)
	}
}

// Probes must be answered while a long migration holds the writer.
func TestReadDuringWrite(t *testing.T) {
	db := newDB(t)
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), "CREATE TABLE x (v INTEGER) STRICT"); err != nil {
			return err
		}
		return db.Ping(t.Context())
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestFoldFunction(t *testing.T) {
	db := newDB(t)
	for in, want := range map[string]string{"ÉCOLE": "école", "Straße": "straße"} {
		if got := one[string](t, db.Reader(), "SELECT "+filter.FoldFunc+"(?)", in); got != want {
			t.Errorf("fold(%q) = %q, want %q", in, got, want)
		}
	}
	for _, expr := range []string{"NULL", "1"} {
		got := one[sql.NullString](t, db.Reader(), "SELECT "+filter.FoldFunc+"("+expr+")")
		if got.Valid {
			t.Errorf("fold(%s) = %q, want NULL", expr, got.String)
		}
	}
}

func TestViolations(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE p (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE) STRICT")
	must(t, db, "CREATE TABLE c (p TEXT NOT NULL REFERENCES p) STRICT")
	must(t, db, "INSERT INTO p VALUES ('a', 'x')")
	for _, test := range []struct {
		query           string
		unique, foreign bool
	}{
		{"INSERT INTO p VALUES ('a', 'y')", true, false},
		{"INSERT INTO p VALUES ('b', 'x')", true, false},
		{"INSERT INTO c VALUES ('nope')", false, true},
		{"INSERT INTO c VALUES (NULL)", false, false},
	} {
		err := run(t, db, test.query)
		if err == nil || IsUniqueViolation(err) != test.unique || IsForeignKeyViolation(err) != test.foreign {
			t.Errorf("%s: %v, unique %t, foreign key %t", test.query, err, IsUniqueViolation(err), IsForeignKeyViolation(err))
		}
	}
	if IsUniqueViolation(nil) || IsForeignKeyViolation(errors.New("other")) {
		t.Error("matched an unrelated error")
	}
}

func TestURIPath(t *testing.T) {
	for in, want := range map[string]string{"/data/f.db": "/data/f.db", "C:/data/f.db": "/C:/data/f.db"} {
		if got := uriPath(in); got != want {
			t.Errorf("uriPath(%q) = %q, want %q", in, got, want)
		}
	}
}
