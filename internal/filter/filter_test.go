package filter_test

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fractal/internal/filter"
	// Registers the "sqlite" driver and filter.FoldFunc.
	_ "github.com/ringmaster217/fractal/internal/store"
)

var schema = &filter.Schema{
	Fields: map[string]filter.Field{
		"title":            {Column: "m.title", Type: filter.String, Sortable: true, NotNull: true},
		"releaseDate":      {Column: "m.release_date", Type: filter.Date, Sortable: true},
		"genres":           {Column: "g.value", Type: filter.String, List: &filter.List{From: "json_each(m.genres) AS g"}},
		"cast.personId":    {Column: "c.person_id", Type: filter.String, List: &filter.List{From: "cast_ AS c", Where: "c.movie_id = m.id", Member: true}},
		"userState.played": {Column: "coalesce(w.played, 0)", Type: filter.Bool, NotNull: true, Sortable: true},
		"priority":         {Column: "m.priority", Type: filter.Int, Sortable: true, NotNull: true},
		"createTime":       {Column: "m.create_time", Type: filter.Timestamp, Sortable: true},
		"runtime":          {Column: "m.runtime", Type: filter.Duration, Sortable: true},
		"score":            {Column: "m.score", Type: filter.Float, Sortable: true},
	},
	Key:          []string{"m.id"},
	DefaultOrder: "title",
}

func db(t testing.TB) *sql.DB {
	d, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "x.db")+"?_pragma=journal_mode(WAL)&_pragma=synchronous(OFF)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	exec(t, d, `create table m(id text primary key, title text not null, release_date text, genres text, priority integer not null, create_time integer, runtime integer, score real) strict;
	create table cast_(movie_id text not null, person_id text not null) strict;
	create table w(movie_id text primary key, played integer not null) strict;
	create table canary(x integer) strict; insert into canary values (1);`)
	return d
}

func exec(t testing.TB, d *sql.DB, q string, args ...any) {
	if _, err := d.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

const from = " FROM m LEFT JOIN w ON w.movie_id = m.id "

func ids(t testing.TB, d *sql.DB, q string, args ...any) []string {
	rows, err := d.QueryContext(t.Context(), q, args...)
	if err != nil {
		t.Fatalf("%s %v: %v", q, args, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s %v: %v", q, args, err)
	}
	return out
}

func TestSemantics(t *testing.T) {
	d := db(t)
	exec(t, d, `insert into m values('a','Alien','1979-05-25','["Horror","Science Fiction"]',5,1000000,7000000000,8.5);
	insert into m values('b','Blade Runner','1982-06-25','["Science Fiction"]',0,2000000,NULL,NULL);
	insert into m values('c','École',NULL,NULL,-3,NULL,90000000,7);
	insert into cast_ values('a','p1'),('a','p2'),('b','p2');
	insert into w values('a',1);`)
	for expr, want := range map[string]string{
		``: "abc",
		`releaseDate >= "1980-01-01" AND genres:"Science Fiction"`: "b",
		`genres:"science fiction"`:                                 "ab",
		`userState.played = false`:                                 "bc",
		`user_state.played != false`:                               "a",
		`cast.personId = "p1"`:                                     "a",
		`cast.personId != "p1"`:                                    "bc",
		`NOT cast.personId = p2`:                                   "c",
		`title:"ÉCO"`:                                              "c",
		`title = "alien"`:                                          "",
		`title:''`:                                                 "abc",
		`NOT releaseDate < "1980-01-01"`:                           "bc",
		`releaseDate != "1979-05-25"`:                              "bc",
		`runtime > 90s`:                                            "a",
		`runtime = "90s"`:                                          "c",
		`priority > -1`:                                            "ab",
		`score >= 7 AND score < 8`:                                 "c",
		`createTime = "1970-01-01T00:00:01Z"`:                      "a",
		`title = Alien OR title = "Blade Runner" AND priority = 0`: "b",
		`(title = Alien) OR (title = "École" AND priority = -3)`:   "ac",
		`NOT(title = Alien)`: "bc",
	} {
		c, err := schema.Filter(expr)
		if err != nil {
			t.Errorf("%s: %v", expr, err)
			continue
		}
		q := "SELECT m.id" + from
		if c.Text != "" {
			q += "WHERE " + c.Text
		}
		if got := strings.Join(ids(t, d, q+" ORDER BY m.id", c.Args...), ""); got != want {
			t.Errorf("%s: got %q want %q (%s)", expr, got, want, c.Text)
		}
	}
	for _, bad := range []string{`x = 1`, `title`, `title =`, `= 1`, `title = a title = b`, `title = a and title = b`,
		`title = a AND`, `(title = a`, `title = a)`, `NOT NOT title = a`, `-title = a`, `genres = Horror`, `priority:1`,
		`userState.played > false`, `priority = x`, `releaseDate = 2020`, `createTime > 2020-01-01T00:00:00Z`,
		`title = "a`, `title = "\n"`, `title = *`, `title ! a`, `cast:p1`, `cast.name = a`, `f(title) = a`, `title = AND`,
		strings.Repeat("(", 40) + "priority=1" + strings.Repeat(")", 40), strings.Repeat("priority=1 OR ", 100) + "priority=1", "title = \"\x00\"", "title=\xff"} {
		if _, err := schema.Filter(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPaging(t *testing.T) {
	d := db(t)
	r := rand.New(rand.NewPCG(1, 2))
	n := 0
	insert := func() {
		n++
		pick := func(v ...any) any { return v[r.IntN(len(v))] }
		exec(t, d, "insert into m values(?,?,?,NULL,?,?,?,?)", fmt.Sprintf("m%05d", r.IntN(100000)*100+n%100),
			pick("a", "b", "c", "é"), pick(nil, "2000-01-01", "2001-01-01"), r.IntN(3),
			pick(nil, int64(1)<<60, int64(1)<<60+1), pick(nil, 5, 6), pick(nil, 1.0, 1.5, 0.1))
	}
	for range 150 {
		insert()
	}
	orders := []string{"", "title", "title desc", "releaseDate", "releaseDate desc", "priority desc, createTime asc", "createTime desc", "runtime, score desc", "score desc, releaseDate", "userState.played desc, title"}
	for _, ob := range orders {
		o, err := schema.Order(ob)
		if err != nil {
			t.Fatal(err)
		}
		before := ids(t, d, "SELECT m.id"+from+o.Clause())
		var got []string
		var cur filter.Cursor
		for page := 0; ; page++ {
			after, err := o.After(cur)
			if err != nil {
				t.Fatal(err)
			}
			q := "SELECT m.id, " + strings.Join(o.Columns(), ", ") + from
			if after.Text != "" {
				q += "WHERE " + after.Text + " "
			}
			rows, err := d.QueryContext(t.Context(), q+o.Clause()+" LIMIT 7", after.Args...)
			if err != nil {
				t.Fatal(q, err)
			}
			count := 0
			var last []any
			for rows.Next() {
				var id string
				vals := make([]any, len(o.Columns()))
				dest := []any{&id}
				for i := range vals {
					dest = append(dest, &vals[i])
				}
				if err := rows.Scan(dest...); err != nil {
					t.Fatal(err)
				}
				got = append(got, id)
				last = vals
				count++
			}
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			if count < 7 {
				break
			}
			data, err := json.Marshal(filter.NewCursor(last))
			if err != nil {
				t.Fatal(err)
			}
			cur = filter.Cursor{}
			if err := json.Unmarshal(data, &cur); err != nil {
				t.Fatal(err)
			}
			if page < 10 {
				insert()
				insert()
			}
		}
		seen := map[string]bool{}
		for _, id := range got {
			if seen[id] {
				t.Errorf("%q: %s twice", ob, id)
			}
			seen[id] = true
		}
		// Every row that existed at the start is seen, in its order.
		filtered := slices.DeleteFunc(slices.Clone(got), func(s string) bool { return !slices.Contains(before, s) })
		if !slices.Equal(filtered, before) {
			t.Errorf("%q: missed or reordered rows: %d of %d", ob, len(filtered), len(before))
		}
	}
}

var sqlToken = regexp.MustCompile(`[A-Za-z0-9_]+|'[^']*'|\S`)

// vocabulary is every token a compiled statement may hold: the schema's own SQL
// and the words and signs that the compiler adds. Anything else came from the
// input.
var vocabulary = func() map[string]bool {
	texts := []string{"AND OR NOT IS NULL EXISTS SELECT 1 0 FROM WHERE ORDER BY DESC instr", filter.FoldFunc, "( ) ? = < > , ."}
	for _, f := range schema.Fields {
		texts = append(texts, f.Column, f.SortColumn)
		if f.List != nil {
			texts = append(texts, f.List.From, f.List.Where)
		}
	}
	texts = append(texts, schema.Key...)
	out := map[string]bool{}
	for _, t := range texts {
		for _, token := range sqlToken.FindAllString(t, -1) {
			out[token] = true
		}
	}
	return out
}()

func checkVocabulary(t testing.TB, input, text string) {
	t.Helper()
	for _, token := range sqlToken.FindAllString(text, -1) {
		if !vocabulary[token] {
			t.Fatalf("%q put %q in the statement: %s", input, token, text)
		}
	}
}

func FuzzFilter(f *testing.F) {
	for _, s := range []string{`releaseDate >= "2020-01-01" AND genres:"Science Fiction"`, `userState.played = false`, `cast.personId = "p"`,
		`title = "'; DROP TABLE canary; --"`, `NOT (title:a OR priority<3) AND runtime>=90s`, `title = a') OR 1=1 --`} {
		f.Add(s)
	}
	d := db(f)
	exec(f, d, `insert into m values('a','x','2000-01-01','["g"]',1,1,1,1.0); insert into cast_ values('a','p'); insert into m(id,title,priority) values('b','y',2)`)
	d.SetMaxOpenConns(1)
	exec(f, d, "pragma query_only=1")
	f.Fuzz(func(t *testing.T, expr string) {
		c, err := schema.Filter(expr)
		if err != nil || c.Text == "" {
			return
		}
		checkVocabulary(t, expr, c.Text)
		if strings.Count(c.Text, "?") != len(c.Args) {
			t.Fatalf("placeholders: %s %v", c.Text, c.Args)
		}
		all := len(ids(t, d, "SELECT m.id"+from))
		yes := len(ids(t, d, "SELECT m.id"+from+"WHERE "+c.Text, c.Args...))
		no := len(ids(t, d, "SELECT m.id"+from+"WHERE NOT ("+c.Text+")", c.Args...))
		if yes+no != all {
			t.Fatalf("not two-valued: %q: %d+%d != %d (%s)", expr, yes, no, all, c.Text)
		}
	})
}

func FuzzValue(f *testing.F) {
	f.Add("'; DROP TABLE canary; --")
	f.Add("é%_*\\")
	d := db(f)
	d.SetMaxOpenConns(1)
	// Every way of comparing with text.
	comparisons := []string{"title =", "title !=", "title :", "title <", "title >=", "genres:", "cast.personId =", "cast.personId !=", "cast.personId:"}
	f.Fuzz(func(t *testing.T, v string) {
		quoted := `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
		for _, comparison := range comparisons {
			c, err := schema.Filter(comparison + quoted)
			if err != nil {
				return // not valid text, or too long
			}
			plain, err := schema.Filter(comparison + "x")
			if err != nil {
				t.Fatal(err)
			}
			want := v
			if strings.HasSuffix(comparison, ":") {
				want = filter.Fold(v)
			}
			// The value becomes one argument, and the statement does not
			// depend on it.
			if c.Text != plain.Text || len(c.Args) != 1 || c.Args[0] != want {
				t.Fatalf("%s %q -> %s %q", comparison, v, c.Text, c.Args)
			}
			ids(t, d, "SELECT m.id"+from+"WHERE "+c.Text, c.Args...)
		}
		c, err := schema.Filter("title = " + quoted)
		if err != nil {
			return
		}
		tx, err := d.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(t.Context(), "insert into m(id,title,priority) values('v',?,0)", v); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := tx.QueryRowContext(t.Context(), "select count(*)"+from+"where "+c.Text, c.Args...).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%q: %d %v", v, n, err)
		}
	})
}

func FuzzCursor(f *testing.F) {
	f.Add(`["a",1]`, "title desc")
	f.Add(`[null,null,null]`, "releaseDate, score desc")
	d := db(f)
	f.Fuzz(func(t *testing.T, data, orderBy string) {
		o, err := schema.Order(orderBy)
		if err != nil {
			return
		}
		checkVocabulary(t, orderBy, o.Clause())
		var c filter.Cursor
		if json.Unmarshal([]byte(data), &c) != nil {
			return
		}
		after, err := o.After(c)
		if err != nil || after.Text == "" {
			return
		}
		checkVocabulary(t, data, after.Text)
		ids(t, d, "SELECT m.id"+from+"WHERE "+after.Text+" "+o.Clause(), after.Args...)
	})
}
