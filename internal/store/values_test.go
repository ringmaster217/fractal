package store

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/type/date"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/filter"
)

func TestIDs(t *testing.T) {
	seen := map[string]bool{}
	for range 10000 {
		id := NewID(PrefixTvShow)
		random, ok := strings.CutPrefix(id, "tv_")
		if !ok || len(random) != 16 || random != strings.ToLower(random) || !ValidID(id) {
			t.Fatalf("NewID = %q", id)
		}
		if seen[id] {
			t.Fatalf("%q twice", id)
		}
		seen[id] = true
	}
	for id, want := range map[string]bool{
		"a": true, "ssd-cache": true, "1080p-h264": true, strings.Repeat("a", 63): true,
		"": false, "-": false, "_a": false, "a b": false, "a/b": false, "a.b": false, "é": false,
		"a\n": false, strings.Repeat("a", 64): false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %t", id, !want)
		}
	}
}

func TestValues(t *testing.T) {
	ts := timestamppb.New(time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC))
	d := durationpb.New(-2500 * time.Millisecond)
	day := &date.Date{Year: 2001, Month: 2, Day: 3}
	for _, pair := range [][2]proto.Message{
		{Timestamp(Micros(ts)), ts},
		{Duration(DurationMicros(d)), d},
		{Date(DateString(day)), day},
	} {
		if !proto.Equal(pair[0], pair[1]) {
			t.Errorf("got %v, want %v", pair[0], pair[1])
		}
	}
	if Timestamp(Micros(nil)) != nil || Duration(DurationMicros(nil)) != nil || Date(DateString(nil)) != nil {
		t.Error("nil did not stay nil")
	}
	for _, partial := range []*date.Date{{Month: 2, Day: 3}, {Year: 2001, Day: 3}, {Year: 2001, Month: 2}} {
		if got := DateString(partial); got.Valid {
			t.Errorf("DateString(%v) = %q", partial, got.String)
		}
	}
	if Date(sql.NullString{String: "nonsense", Valid: true}) != nil {
		t.Error("parsed nonsense")
	}
}

// Filter literals compile to the stored forms.
func TestValuesMatchFilters(t *testing.T) {
	db := newDB(t)
	must(t, db, "CREATE TABLE x (at INTEGER, length INTEGER, day TEXT) STRICT")
	must(t, db, "INSERT INTO x VALUES (?, ?, ?)",
		Micros(timestamppb.New(time.Date(2026, 3, 4, 5, 6, 7, 500000000, time.UTC))),
		DurationMicros(durationpb.New(90*time.Second)),
		DateString(&date.Date{Year: 2001, Month: 2, Day: 3}))
	schema := &filter.Schema{Fields: map[string]filter.Field{
		"at":     {Column: "at", Type: filter.Timestamp},
		"length": {Column: "length", Type: filter.Duration},
		"day":    {Column: "day", Type: filter.Date},
	}}
	cond, err := schema.Filter(`at = "2026-03-04T06:06:07.5+01:00" AND length = 90s AND day = 2001-02-03`)
	if err != nil {
		t.Fatal(err)
	}
	if n := one[int](t, db.Reader(), "SELECT count(*) FROM x WHERE "+cond.Text, cond.Args...); n != 1 {
		t.Errorf("%d rows match %s %v", n, cond.Text, cond.Args)
	}
}
