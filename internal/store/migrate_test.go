package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// scripts makes migrations from name and script pairs.
func scripts(pairs ...string) fstest.MapFS {
	files := fstest.MapFS{}
	for i := 0; i < len(pairs); i += 2 {
		files[pairs[i]] = &fstest.MapFile{Data: []byte(pairs[i+1])}
	}
	return files
}

const (
	createA = "CREATE TABLE a (v INTEGER) STRICT;"
	createB = "CREATE TABLE b (v INTEGER) STRICT;"
	// Runs for ever.
	endless = "CREATE TABLE slow AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) AS c FROM n;"
)

func tables(t *testing.T, db *DB) string {
	t.Helper()
	return one[string](t, db.Reader(), `SELECT coalesce(group_concat(name, ' ' ORDER BY name), '')
		FROM sqlite_schema WHERE type = 'table' AND name <> 'schema_migrations'`)
}

func TestMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	total := 0
	for range 2 { // the second time there is nothing to do
		db := open(t, path)
		if got := db.Migration(); got != (MigrationStatus{}) {
			t.Errorf("before: %+v", got)
		}
		if err := db.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := db.Migration()
		total = got.Total
		if total == 0 || got != (MigrationStatus{Applied: total, Total: total, Done: true}) {
			t.Errorf("after: %+v", got)
		}
		if n := one[int](t, db.Reader(), "SELECT count(*) FROM schema_migrations"); n != total {
			t.Errorf("%d migrations recorded, want %d", n, total)
		}
		must(t, db, "INSERT OR REPLACE INTO server_meta VALUES ('k', 'v')")
	}
}

func TestMigrateRefuses(t *testing.T) {
	db := newDB(t)
	if err := db.migrate(t.Context(), scripts("0001_a.sql", createA, "0002_b.sql", createB)); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, message string
		files         fstest.MapFS
	}{
		{"older program", "newer version", scripts("0001_a.sql", createA)},
		{"renamed", "0002_b.sql", scripts("0001_a.sql", createA, "0002_c.sql", createB, "0003_d.sql", "CREATE TABLE d (v INTEGER);")},
		{"gap", "should be number 2", scripts("0001_a.sql", createA, "0003_b.sql", createB)},
		{"bad name", "NNNN_name.sql", scripts("0001_a.sql", createA, "2_b.sql", createB)},
	} {
		err := db.migrate(t.Context(), test.files)
		if err == nil || !strings.Contains(err.Error(), test.message) {
			t.Errorf("%s: %v", test.name, err)
		}
		if got := db.Migration(); got.Done || !got.Failed {
			t.Errorf("%s: %+v", test.name, got)
		}
	}
	if got := tables(t, db); got != "a b" {
		t.Errorf("tables = %q", got)
	}
}

func TestMigrateFailure(t *testing.T) {
	db := newDB(t)
	files := scripts("0001_a.sql", createA, "0002_b.sql", createB+" INSERT INTO nowhere VALUES (1);", "0003_c.sql", "CREATE TABLE c (v INTEGER);")
	err := db.migrate(t.Context(), files)
	if err == nil || !strings.Contains(err.Error(), "0002_b.sql") {
		t.Fatalf("migrate = %v", err)
	}
	if got := db.Migration(); got != (MigrationStatus{Applied: 1, Total: 3, Failed: true}) {
		t.Errorf("status = %+v", got)
	}
	if got := tables(t, db); got != "a" {
		t.Errorf("tables = %q", got)
	}
	// Once mended it carries on from there.
	files["0002_b.sql"].Data = []byte(createB)
	if err := db.migrate(t.Context(), files); err != nil {
		t.Fatal(err)
	}
	if got := db.Migration(); got != (MigrationStatus{Applied: 3, Total: 3, Done: true}) {
		t.Errorf("status = %+v", got)
	}
}

func TestMigrateStatusAndCancel(t *testing.T) {
	db := newDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- db.migrate(ctx, scripts("0001_a.sql", createA, "0002_slow.sql", createB+endless, "0003_c.sql", "CREATE TABLE c (v INTEGER);"))
	}()

	deadline := time.After(10 * time.Second)
	for db.Migration().Applied < 1 {
		select {
		case err := <-done:
			t.Fatalf("migrate ended: %v", err)
		case <-deadline:
			t.Fatal("timed out")
		case <-time.After(time.Millisecond):
		}
	}
	if got := db.Migration(); got != (MigrationStatus{Applied: 1, Total: 3}) {
		t.Errorf("during: %+v", got)
	}
	if err := db.Ping(t.Context()); err != nil {
		t.Errorf("Ping during a migration: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a cancelled migration succeeded")
		}
	case <-deadline:
		t.Fatal("cancelling did not stop the migration")
	}
	if got := db.Migration(); got != (MigrationStatus{Applied: 1, Total: 3, Failed: true}) {
		t.Errorf("after: %+v", got)
	}
	// The writer works again, with foreign keys on.
	must(t, db, "INSERT INTO a VALUES (1)")
	checkForeignKeysOn(t, db)
	if got := tables(t, db); got != "a" {
		t.Errorf("tables = %q", got)
	}
}

func checkForeignKeysOn(t *testing.T, db *DB) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if got := one[int](t, tx, "PRAGMA foreign_keys"); got != 1 {
			t.Errorf("foreign_keys = %d", got)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMigrateForeignKeys(t *testing.T) {
	db := newDB(t)
	first := `CREATE TABLE p (id INTEGER PRIMARY KEY) STRICT;
		CREATE TABLE c (p INTEGER REFERENCES p ON DELETE CASCADE) STRICT;
		INSERT INTO p VALUES (1);
		INSERT INTO c VALUES (1);`
	// The usual way to change a table that SQLite cannot alter.
	rebuild := `CREATE TABLE p2 (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT '') STRICT;
		INSERT INTO p2 (id) SELECT id FROM p;
		DROP TABLE p;
		ALTER TABLE p2 RENAME TO p;`
	files := scripts("0001_a.sql", first, "0002_rebuild.sql", rebuild)
	if err := db.migrate(t.Context(), files); err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM c"); n != 1 {
		t.Errorf("%d child rows left, want 1", n)
	}
	checkForeignKeysOn(t, db)

	files["0003_orphan.sql"] = &fstest.MapFile{Data: []byte("DELETE FROM p;")}
	err := db.migrate(t.Context(), files)
	if err == nil || !strings.Contains(err.Error(), "rows of c referring to missing rows of p") {
		t.Fatalf("migrate = %v", err)
	}
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM p"); n != 1 {
		t.Errorf("%d parent rows left, want 1", n)
	}
	checkForeignKeysOn(t, db)
}

// Two processes may start on one database.
func TestMigrateTwice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	first, second := open(t, path), open(t, path)
	files := scripts("0001_a.sql", createA, "0002_b.sql", createB)
	done := make(chan error, 2)
	for _, db := range []*DB{first, second} {
		go func() { done <- db.migrate(t.Context(), files) }()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	if n := one[int](t, first.Reader(), "SELECT count(*) FROM schema_migrations"); n != 2 {
		t.Errorf("%d migrations recorded", n)
	}
}
