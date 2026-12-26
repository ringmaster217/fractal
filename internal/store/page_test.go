package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
)

var pageSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"title":       {Column: "i.title", Type: filter.String, Sortable: true, NotNull: true},
		"releaseDate": {Column: "i.release_date", Type: filter.Date, Sortable: true},
		"score":       {Column: "i.score", Type: filter.Float, Sortable: true},
		"priority":    {Column: "i.priority", Type: filter.Int, Sortable: true, NotNull: true},
		"played":      {Column: "coalesce(w.played, 0)", Type: filter.Bool, Sortable: true, NotNull: true},
	},
	Key:          []string{"i.id"},
	DefaultOrder: "title",
}

func pageQuery(t *testing.T, orderBy string, where ...filter.SQL) Query {
	t.Helper()
	order, err := pageSchema.Order(orderBy)
	if err != nil {
		t.Fatal(err)
	}
	return Query{
		Select: filter.SQL{Text: "i.id, ? || i.id", Args: []any{"#"}},
		From:   filter.SQL{Text: "i LEFT JOIN w ON w.item = i.id AND w.user = ?", Args: []any{"me"}},
		Where:  where,
		Order:  order,
	}
}

func scanID(row Scanner) (string, error) {
	var id, tagged string
	err := row.Scan(&id, &tagged)
	if tagged != "#"+id {
		return "", fmt.Errorf("columns %q %q", id, tagged)
	}
	return id, err
}

// walk reads all pages, passing each cursor through JSON as a page token does.
func walk(t *testing.T, db *DB, query Query, size int, between func(page int)) []string {
	t.Helper()
	var all []string
	var after filter.Cursor
	for page := 0; ; page++ {
		var items []string
		var next *filter.Cursor
		err := db.Read(t.Context(), func(tx *sql.Tx) (err error) {
			items, next, err = Page(t.Context(), tx, query, after, size, scanID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, items...)
		if next == nil {
			return all
		}
		if len(items) != size {
			t.Fatalf("page %d has %d of %d items and a next page", page, len(items), size)
		}
		data, err := json.Marshal(next)
		if err != nil {
			t.Fatal(err)
		}
		after = filter.Cursor{}
		if err := json.Unmarshal(data, &after); err != nil {
			t.Fatal(err)
		}
		if between != nil {
			between(page)
		}
		if page > 1000 {
			t.Fatal("paging does not end")
		}
	}
}

func pageDB(t *testing.T) (*DB, func()) {
	t.Helper()
	db := newDB(t)
	must(t, db, "CREATE TABLE i (id TEXT PRIMARY KEY, title TEXT NOT NULL, release_date TEXT, score REAL, priority INTEGER NOT NULL) STRICT")
	must(t, db, "CREATE TABLE w (item TEXT NOT NULL, user TEXT NOT NULL, played INTEGER NOT NULL) STRICT")
	r := rand.New(rand.NewPCG(1, 2))
	n := 0
	return db, func() {
		n++
		pick := func(v ...any) any { return v[r.IntN(len(v))] }
		// The IDs are in random order, so new rows land anywhere among ties.
		id := fmt.Sprintf("m%05d-%d", r.IntN(100000), n)
		must(t, db, "INSERT INTO i VALUES (?, ?, ?, ?, ?)", id, pick("a", "b", "B", "é", ""),
			pick(nil, "2000-01-01", "2001-01-01"), pick(nil, 7.0, 7.5, 0.1), r.IntN(3))
		if r.IntN(2) == 0 {
			must(t, db, "INSERT INTO w VALUES (?, 'me', ?)", id, r.IntN(2))
		}
	}
}

// Every row present at the start is returned once and in order, however many
// are inserted between pages.
func TestPage(t *testing.T) {
	for _, orderBy := range []string{"", "title desc", "releaseDate", "releaseDate desc", "score desc, releaseDate", "priority desc, score", "played desc, title"} {
		db, insert := pageDB(t)
		for range 40 {
			insert()
		}
		query := pageQuery(t, orderBy)
		for _, size := range []int{1, 7} {
			before := walk(t, db, query, 1000, nil)
			got := walk(t, db, query, size, func(page int) {
				if page < 10 {
					insert()
					insert()
				}
			})
			seen := map[string]bool{}
			for _, id := range got {
				if seen[id] {
					t.Errorf("%q: %s twice", orderBy, id)
				}
				seen[id] = true
			}
			kept := slices.DeleteFunc(slices.Clone(got), func(id string) bool { return !slices.Contains(before, id) })
			if !slices.Equal(kept, before) {
				t.Errorf("%q, pages of %d: missed or reordered rows (%d of %d)", orderBy, size, len(kept), len(before))
			}
		}
	}
}

func TestPageBounds(t *testing.T) {
	db, insert := pageDB(t)
	for _, want := range []int{0, 1, 2, 3, 4} {
		if want > 0 {
			insert()
		}
		// A full last page has no next page.
		if got := walk(t, db, pageQuery(t, ""), 2, nil); len(got) != want {
			t.Errorf("got %d rows, want %d", len(got), want)
		}
	}
}

func TestPageWhere(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE i (id TEXT PRIMARY KEY, title TEXT NOT NULL, release_date TEXT, score REAL, priority INTEGER NOT NULL) STRICT")
	must(t, db, "CREATE TABLE w (item TEXT NOT NULL, user TEXT NOT NULL, played INTEGER NOT NULL) STRICT")
	must(t, db, `INSERT INTO i (id, title, priority) VALUES ('a', 'x', 1), ('b', 'x', 2), ('c', 'y', 1), ('d', 'y', 2)`)
	must(t, db, `INSERT INTO w VALUES ('a', 'me', 1), ('a', 'you', 0), ('c', 'you', 1)`)

	// An OR in one condition cannot get round another.
	access := filter.SQL{Text: "i.priority = ?", Args: []any{1}}
	either := filter.SQL{Text: "i.title = ? OR i.title = ?", Args: []any{"x", "y"}}
	query := pageQuery(t, "", access, filter.SQL{}, either)
	if got := walk(t, db, query, 1, nil); !slices.Equal(got, []string{"a", "c"}) {
		t.Errorf("got %v", got)
	}
	n, err := Count(t.Context(), db.Reader(), query)
	if err != nil || n != 2 {
		t.Errorf("Count = %d, %v", n, err)
	}
	n, err = Count(t.Context(), db.Reader(), pageQuery(t, ""))
	if err != nil || n != 4 {
		t.Errorf("Count without conditions = %d, %v", n, err)
	}
}

func TestPageErrors(t *testing.T) {
	db, insert := pageDB(t)
	insert()
	query := pageQuery(t, "")
	invalid := func(err error, c code.Code) bool {
		var e *apierr.Error
		return errors.As(err, &e) && e.Code == c
	}
	_, _, err := Page(t.Context(), db.Reader(), query, filter.NewCursor([]any{"a"}), 1, scanID)
	if !invalid(err, code.Code_INVALID_ARGUMENT) {
		t.Errorf("cursor of another ordering: %v", err)
	}
	_, _, err = Page(t.Context(), db.Reader(), query, filter.Cursor{}, 0, scanID)
	if !invalid(err, code.Code_INTERNAL) {
		t.Errorf("size 0: %v", err)
	}
	want := errors.New("scan failed")
	_, _, err = Page(t.Context(), db.Reader(), query, filter.Cursor{}, 1, func(Scanner) (string, error) { return "", want })
	if !errors.Is(err, want) {
		t.Errorf("failing scan: %v", err)
	}
}

// A first column that is indexed must be sought to, not scanned.
func TestPageUsesIndex(t *testing.T) {
	db, _ := pageDB(t)
	must(t, db, "CREATE INDEX i_release ON i (release_date, id)")
	order, err := pageSchema.Order("releaseDate")
	if err != nil {
		t.Fatal(err)
	}
	cond, err := order.After(filter.NewCursor([]any{"2000-01-01", "m"}))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Reader().QueryContext(t.Context(),
		"EXPLAIN QUERY PLAN SELECT i.id FROM i WHERE "+cond.Text+" "+order.Clause()+" LIMIT 5", cond.Args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan += detail + "; "
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if want := "SEARCH i USING COVERING INDEX i_release (release_date>?); "; plan != want {
		t.Errorf("plan = %q, want %q", plan, want)
	}
}
