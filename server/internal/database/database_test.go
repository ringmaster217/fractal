package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func openTest(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func versions(t *testing.T, db *sql.DB) []int {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var vs []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		vs = append(vs, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return vs
}

func tableExists(t *testing.T, db *sql.DB, name string) bool {
	t.Helper()
	var n int
	err := db.QueryRowContext(t.Context(),
		`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fractal.db")

	db := openTest(t, path)
	if _, err := db.ExecContext(t.Context(), `CREATE TABLE notes (body TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO notes (body) VALUES ('hello')`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db = openTest(t, path)
	defer db.Close()
	var body string
	if err := db.QueryRowContext(t.Context(), `SELECT body FROM notes`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	if body != "hello" {
		t.Errorf("body = %q, want %q", body, "hello")
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fractal.db")
	embeddedMigrations, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}

	db := openTest(t, path)
	first := versions(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if len(first) != len(embeddedMigrations) {
		t.Fatalf("recorded versions %v, want one per embedded migration (%d)", first, len(embeddedMigrations))
	}

	db = openTest(t, path)
	defer db.Close()
	if second := versions(t, db); !reflect.DeepEqual(first, second) {
		t.Errorf("versions after reopen = %v, want %v", second, first)
	}
}

func TestBaselineVersion(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "fractal.db"))
	defer db.Close()
	if got := versions(t, db); !reflect.DeepEqual(got, []int{1}) {
		t.Errorf("versions = %v, want [1]", got)
	}
}

func TestConnectionSettings(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "fractal.db"))
	defer db.Close()
	// Hold several connections at once so the pragmas are checked on more
	// than one pooled connection.
	var conns []*sql.Conn
	for range 3 {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		for pragma, want := range map[string]string{
			"journal_mode": "wal",
			"foreign_keys": "1",
			"busy_timeout": "5000",
		} {
			var got string
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("conn %d: PRAGMA %s = %q, want %q", i, pragma, got, want)
			}
		}
	}
	for _, c := range conns {
		c.Close()
	}
}

func TestFailedMigrationRollsBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fractal.db")
	migrations := fstest.MapFS{
		"0001_first.sql":  {Data: []byte(`CREATE TABLE first (id INTEGER);`)},
		"0002_broken.sql": {Data: []byte("CREATE TABLE broken (id INTEGER);\nTHIS IS NOT SQL;")},
		"0003_later.sql":  {Data: []byte(`CREATE TABLE later (id INTEGER);`)},
	}

	_, err := open(t.Context(), path, migrations)
	if err == nil {
		t.Fatal("open succeeded, want error")
	}
	if !strings.Contains(err.Error(), "0002_broken.sql") {
		t.Errorf("error %q does not name 0002_broken.sql", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("error %q does not name the path", err)
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if tableExists(t, db, "broken") {
		t.Error("table from the failed migration exists")
	}
	if tableExists(t, db, "later") {
		t.Error("migration after the failed one ran")
	}
	if !tableExists(t, db, "first") {
		t.Error("table from the first migration is missing")
	}
	if got := versions(t, db); !reflect.DeepEqual(got, []int{1}) {
		t.Errorf("versions = %v, want [1]", got)
	}
}

func TestMigrationOrder(t *testing.T) {
	// 0010 only inserts a row if 9 ran first, and "0010_c.sql" sorts before
	// "9_b.sql" as a string, so both rows appear only in numeric order.
	migrations := fstest.MapFS{
		"0010_c.sql": {Data: []byte(`INSERT INTO log (step) SELECT 'c' FROM log WHERE step = 'b';`)},
		"0001_a.sql": {Data: []byte(`CREATE TABLE log (seq INTEGER PRIMARY KEY, step TEXT);`)},
		"9_b.sql":    {Data: []byte(`INSERT INTO log (step) VALUES ('b');`)},
	}
	db, err := open(t.Context(), filepath.Join(t.TempDir(), "fractal.db"), migrations)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rows, err := db.QueryContext(t.Context(), `SELECT step FROM log ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var steps []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		steps = append(steps, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := []string{"b", "c"}; !reflect.DeepEqual(steps, want) {
		t.Errorf("steps = %v, want %v", steps, want)
	}
	if got := versions(t, db); !reflect.DeepEqual(got, []int{1, 9, 10}) {
		t.Errorf("versions = %v, want [1 9 10]", got)
	}
}

func TestMigrationValidation(t *testing.T) {
	for name, migrations := range map[string]fstest.MapFS{
		"malformed name": {
			"0001_ok.sql":  {Data: []byte(`SELECT 1;`)},
			"bad-name.sql": {Data: []byte(`SELECT 1;`)},
		},
		"duplicate version": {
			"0001_one.sql": {Data: []byte(`SELECT 1;`)},
			"1_again.sql":  {Data: []byte(`SELECT 1;`)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			db, err := open(t.Context(), filepath.Join(t.TempDir(), "fractal.db"), migrations)
			if err == nil {
				db.Close()
				t.Fatal("open succeeded, want error")
			}
		})
	}
}

func TestCreatesMissingDirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b", "fractal.db")
	db := openTest(t, path)
	defer db.Close()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database file: %v", err)
	}
}
