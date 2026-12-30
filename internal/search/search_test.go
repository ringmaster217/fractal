package search

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter/filtertest"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

func TestSpecFilters(t *testing.T) {
	for _, example := range filtertest.SpecExamples(t, "search") {
		if _, err := Filters(example.Filter); err != nil {
			t.Errorf("%s: %v", example.Filter, err)
		}
	}
}

func TestWords(t *testing.T) {
	for text, want := range map[string]string{
		"The Expanse":            "the expanse",
		"Amélie":                 "amelie",
		"Ocean's Eleven":         "oceans eleven",
		"Spider-Man: No Way":     "spider man spiderman no way",
		"Marvel's S.H.I.E.L.D.":  "marvels s h i e l d shield",
		"Law & Order":            "law and order",
		"Ærø, Łódź & straße":     "aero lodz and strasse",
		"ルパン三世 ガ":                "ルパン三世 ガ",
		"'quoted' rock'n'roll  ": "quoted rocknroll",
		"…":                      "",
	} {
		if got := strings.Join(words(text), " "); got != want {
			t.Errorf("words(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"breaking", "breaking", 0}, {"braeking", "breaking", 1}, {"breking", "breaking", 1}, {"brakeing", "breaking", 2},
		{"cat", "dog", 3}, {"", "ab", 2},
	} {
		if got := distance([]rune(c.a), []rune(c.b), 2); got != min(c.want, 3) {
			t.Errorf("distance(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
	for term, want := range map[string]int{"abc": 0, "abcd": 1, "abcdefg": 1, "abcdefgh": 2, "20101": 0} {
		if got := fuzzyBudget(term, 2); got != want {
			t.Errorf("budget of %q: %d, want %d", term, got, want)
		}
	}
}

func TestHighlight(t *testing.T) {
	matched := map[string]bool{"spiderman": true, "amelie": true, "b": true}
	for text, want := range map[string]string{
		"Spider-Man returns": "<em>Spider-Man</em> returns",
		"Amélie <b>":         "<em>Amélie</em> &lt;<em>b</em>&gt;",
		"nothing":            "",
	} {
		if got := highlight(text, matched, false); got != want {
			t.Errorf("highlight(%q) = %q, want %q", text, got, want)
		}
	}
}

// Suggestions on 20,000 items come in under 50 ms (plan.md task 35).
func TestSuggestSpeed(t *testing.T) {
	db := storetest.Open(t)
	r := rand.New(rand.NewPCG(1, 2))
	var vocabulary []string
	for range 8000 {
		w := make([]byte, 3+r.IntN(8))
		for i := range w {
			w[i] = "aeioubcdfghklmnprstvw"[r.IntN(21)]
		}
		vocabulary = append(vocabulary, string(w))
	}
	text := func(n int) string {
		out := []string{"The"}
		for range n {
			// Some words are far more common than others, as in real titles.
			out = append(out, vocabulary[int(r.ExpFloat64()*300)%len(vocabulary)])
		}
		return strings.Join(out, " ")
	}
	// The race detector makes this many times slower, so there it is only run,
	// on fewer.
	items := 20000
	if raceEnabled {
		items = 2000
	}
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		exec := func(query string, args ...any) {
			if _, err := tx.ExecContext(t.Context(), query, args...); err != nil {
				t.Fatal(err)
			}
		}
		exec(`INSERT INTO libraries (id, display_name, content_type, directories, create_time, update_time)
			VALUES ('films', 'Films', 1, '["/films"]', 1, 1)`)
		for i := range items {
			id := fmt.Sprintf("m_%05d", i)
			title := text(1 + r.IntN(3))
			exec(`INSERT INTO items (id, kind, library_id, file_path, file_size, file_mtime, source, create_time, update_time)
				VALUES (?, 1, 'films', ?, 1, 1, '{}', 1, 1)`, id, "/films/"+title+" "+id+".mkv")
			exec(`INSERT INTO movies (id, scan_key, scan_title, title, sort_title, overview) VALUES (?, ?, ?, ?, ?, ?)`,
				id, id, title, title, title, text(40))
			person := fmt.Sprintf("p_%05d", i)
			exec("INSERT INTO people (id, name, create_time, update_time) VALUES (?, ?, 1, 1)", person, text(2))
			exec("INSERT INTO credits (credit_id, person_id, item_id, credit_type) VALUES (?, ?, ?, 1)", "c"+id, person, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s := New(Options{DB: db})
	start := time.Now()
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Logf("indexed in %v", time.Since(start))

	queries := []string{"t", "th", "the", "a", "the " + vocabulary[0][:1], vocabulary[1][:2], vocabulary[2], "the " + vocabulary[3][:3]}
	var slowest time.Duration
	for _, q := range queries {
		var times []time.Duration
		for range 5 {
			start := time.Now()
			res, err := s.Suggest(t.Context(), catalog.Everything, q, 0)
			if err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(start))
			if q == "the" && len(res.Suggestions) != 10 {
				t.Errorf("%q: %d suggestions", q, len(res.Suggestions))
			}
		}
		slices.Sort(times)
		t.Logf("%q: %v", q, times[2])
		slowest = max(slowest, times[2])
	}
	if slowest > 50*time.Millisecond && !raceEnabled {
		t.Errorf("slowest suggestion took %v", slowest)
	}
	// Applying a change is quick too.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE movies SET title = 'Quite Different' WHERE id = 'm_00007'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if err := s.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Logf("a change applied in %v", time.Since(start))
}
