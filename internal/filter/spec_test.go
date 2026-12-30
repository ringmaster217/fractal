package filter_test

import (
	"database/sql"
	"errors"
	"maps"
	"slices"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
	"github.com/ringmaster217/fractal/internal/filter/filtertest"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

// The schemas here stand in for those of the list methods, over tables of
// their own (x_…). They are not binding: see package filtertest.

// standIn is the schema of one resource and the tables it reads.
type standIn struct {
	schema *filter.Schema
	id     string // the column that identifies a row
	from   filter.SQL
}

// The caller, whom "me" names.
const caller = "u_me"

func standIns() map[string]standIn {
	movies := standIn{
		schema: &filter.Schema{
			Fields: map[string]filter.Field{
				"title":            {Column: "m.title", Type: filter.String, Sortable: true, NotNull: true},
				"releaseDate":      {Column: "m.release_date", Type: filter.Date, Sortable: true},
				"genres":           {Column: "g.value", Type: filter.String, List: &filter.List{From: "json_each(m.genres) AS g"}},
				"userState.played": {Column: "coalesce(w.played, 0)", Type: filter.Bool, NotNull: true},
				"cast.personId":    {Column: "c.person_id", Type: filter.String, List: &filter.List{From: "x_movie_cast AS c", Where: "c.movie_id = m.id", Member: true}},
			},
			Key: []string{"m.id"},
		},
		id: "m.id",
		from: filter.SQL{
			Text: "x_movies AS m LEFT JOIN x_watch_states AS w ON w.item_id = m.id AND w.user_id = ?",
			Args: []any{caller},
		},
	}
	return map[string]standIn{
		"movies": movies,
		"search": movies,
		"batchMarkPlayed": {
			schema: &filter.Schema{
				Fields: map[string]filter.Field{
					"episode.airDate": {Column: "e.air_date", Type: filter.Date, Sortable: true},
				},
				Key: []string{"e.id"},
			},
			id:   "e.id",
			from: filter.SQL{Text: "x_episodes AS e"},
		},
		"transcodeJobs": {
			schema: &filter.Schema{
				Fields: map[string]filter.Field{
					"state":          {Column: "j.state", Type: filter.Enum, Enum: fractalv1.TranscodeJob_State(0).Descriptor(), Sortable: true, NotNull: true},
					"batchId":        {Column: "j.batch_id", Type: filter.String},
					"pinnedWorkerId": {Column: "j.pinned_worker_id", Type: filter.String},
				},
				Key: []string{"j.id"},
			},
			id:   "j.id",
			from: filter.SQL{Text: "x_jobs AS j"},
		},
		"transcodeTasks": {
			schema: &filter.Schema{
				Fields: map[string]filter.Field{
					"type":  {Column: "t.type", Type: filter.Enum, Enum: fractalv1.TranscodeTask_Type(0).Descriptor()},
					"state": {Column: "t.state", Type: filter.Enum, Enum: fractalv1.TranscodeTask_State(0).Descriptor()},
				},
				Key: []string{"t.id"},
			},
			id:   "t.id",
			from: filter.SQL{Text: "x_tasks AS t"},
		},
		"workers": {
			schema: &filter.Schema{
				Fields: map[string]filter.Field{
					"state": {Column: "w.state", Type: filter.Enum, Enum: fractalv1.Worker_State(0).Descriptor()},
					"capabilities.accelerators.backend": {
						Column: "a.value ->> '$.backend'",
						Type:   filter.EnumName,
						Enum:   fractalv1.HardwareAccelerationSettings_Backend(0).Descriptor(),
						List:   &filter.List{From: "json_each(w.capabilities, '$.accelerators') AS a", Member: true},
					},
				},
				Key: []string{"w.id"},
			},
			id:   "w.id",
			from: filter.SQL{Text: "x_workers AS w"},
		},
		"playbackSessions": {
			schema: &filter.Schema{
				Fields: map[string]filter.Field{
					"state": {Column: "p.state", Type: filter.Enum, Enum: fractalv1.PlaybackSession_State(0).Descriptor()},
					"userId": {Column: "p.user_id", Type: filter.String, Rewrite: func(s string) string {
						if s == "me" {
							return caller
						}
						return s
					}},
					"movieId": {Column: "p.movie_id", Type: filter.String},
				},
				Key: []string{"p.id"},
			},
			id:   "p.id",
			from: filter.SQL{Text: "x_playback_sessions AS p"},
		},
	}
}

const standInTables = `
CREATE TABLE x_movies (id TEXT PRIMARY KEY, title TEXT NOT NULL, release_date TEXT,
	genres TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(genres))) STRICT;
CREATE TABLE x_movie_cast (movie_id TEXT NOT NULL REFERENCES x_movies, person_id TEXT NOT NULL) STRICT;
CREATE TABLE x_watch_states (item_id TEXT NOT NULL, user_id TEXT NOT NULL, played INTEGER NOT NULL) STRICT;
CREATE TABLE x_episodes (id TEXT PRIMARY KEY, air_date TEXT) STRICT;
CREATE TABLE x_jobs (id TEXT PRIMARY KEY, state INTEGER NOT NULL, batch_id TEXT NOT NULL DEFAULT '',
	pinned_worker_id TEXT NOT NULL DEFAULT '') STRICT;
CREATE TABLE x_tasks (id TEXT PRIMARY KEY, type INTEGER NOT NULL, state INTEGER NOT NULL) STRICT;
CREATE TABLE x_workers (id TEXT PRIMARY KEY, state INTEGER NOT NULL, capabilities TEXT) STRICT;
CREATE TABLE x_playback_sessions (id TEXT PRIMARY KEY, state INTEGER NOT NULL, user_id TEXT NOT NULL,
	movie_id TEXT NOT NULL DEFAULT '') STRICT;
`

func standInDB(t *testing.T) *store.DB {
	t.Helper()
	db := storetest.Open(t)
	// As the server will store them, so that the JSON paths follow the contract.
	capabilities := func(backends ...fractalv1.HardwareAccelerationSettings_Backend) string {
		c := &fractalv1.WorkerCapabilities{}
		for _, b := range backends {
			c.Accelerators = append(c.Accelerators, &fractalv1.Accelerator{Backend: b})
		}
		data, err := protojson.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	var (
		nvenc  = fractalv1.HardwareAccelerationSettings_NVENC
		qsv    = fractalv1.HardwareAccelerationSettings_QSV
		idle   = fractalv1.Worker_IDLE
		busy   = fractalv1.Worker_BUSY
		queued = fractalv1.TranscodeJob_QUEUED
		run    = fractalv1.TranscodeJob_RUNNING
		failed = fractalv1.TranscodeJob_FAILED
	)
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		exec := func(query string, args ...any) {
			if _, err := tx.ExecContext(t.Context(), query, args...); err != nil {
				t.Fatal(query, err)
			}
		}
		exec(standInTables)

		exec(`INSERT INTO x_movies VALUES
			('m_7f3kq9', 'The Cranston Affair', '2021-03-01', '["Science Fiction","Drama"]'),
			('m_b', 'Alien', '1979-05-25', '["Science Fiction"]'),
			('m_c', 'Heat', '2020-01-01', '["Crime"]'),
			('m_d', 'Unknown', NULL, '[]'),
			('m_e', 'Cranston', '2010-01-01', '["Science Fiction Comedy"]')`)
		exec(`INSERT INTO x_movie_cast VALUES ('m_b', 'p_other'), ('m_b', 'p_3k9a1x'), ('m_c', 'p_other')`)
		// m_b is unplayed by the caller though played by another.
		exec(`INSERT INTO x_watch_states VALUES ('m_7f3kq9', ?, 1), ('m_b', 'u_other', 1), ('m_c', ?, 0)`, caller, caller)

		exec(`INSERT INTO x_episodes VALUES ('ep_old', '2008-01-20'), ('ep_edge', '2020-01-01'), ('ep_new', '2024-06-01'), ('ep_none', NULL)`)

		exec(`INSERT INTO x_jobs VALUES ('j_queued', ?, '…', ''), ('j_running', ?, 'b_1', 'w_gpu01'), ('j_failed', ?, '', 'w_gpu02')`,
			queued, run, failed)

		exec(`INSERT INTO x_tasks VALUES ('t_1', ?, ?), ('t_2', ?, ?), ('t_3', ?, ?)`,
			fractalv1.TranscodeTask_TRANSCRIPTION, fractalv1.TranscodeTask_FAILED,
			fractalv1.TranscodeTask_TRANSCRIPTION, fractalv1.TranscodeTask_RUNNING,
			fractalv1.TranscodeTask_RENDITION, fractalv1.TranscodeTask_FAILED)

		exec(`INSERT INTO x_workers VALUES ('w_match', ?, ?), ('w_busy', ?, ?), ('w_qsv', ?, ?), ('w_cpu', ?, ?), ('w_new', ?, NULL)`,
			idle, capabilities(qsv, nvenc), busy, capabilities(nvenc), idle, capabilities(qsv), idle, capabilities(), idle)

		exec(`INSERT INTO x_playback_sessions VALUES ('ps_start', ?, 'u_k91xa2', 'm_7f3kq9'), ('ps_play', ?, ?, 'm_other'),
			('ps_pause', ?, 'u_other', ''), ('ps_end', ?, 'u_k91xa2', 'm_7f3kq9')`,
			fractalv1.PlaybackSession_STARTING, fractalv1.PlaybackSession_PLAYING, caller,
			fractalv1.PlaybackSession_PAUSED, fractalv1.PlaybackSession_ENDED)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// matching runs a filter the way a list method does, a page of one at a time.
func matching(t *testing.T, db *store.DB, s standIn, expr string) []string {
	t.Helper()
	cond, err := s.schema.Filter(expr)
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	order, err := s.schema.Order("")
	if err != nil {
		t.Fatal(err)
	}
	query := store.Query{Select: filter.SQL{Text: s.id}, From: s.from, Where: []filter.SQL{cond}, Order: order}
	var ids []string
	var after filter.Cursor
	for {
		page, next, err := store.Page(t.Context(), db.Reader(), query, after, 1, func(row store.Scanner) (string, error) {
			var id string
			err := row.Scan(&id)
			return id, err
		})
		if err != nil {
			t.Fatalf("%s: %v (%s)", expr, err, cond.Text)
		}
		ids = append(ids, page...)
		if next == nil {
			break
		}
		after = *next
	}
	n, err := store.Count(t.Context(), db.Reader(), query)
	if err != nil || n != len(ids) {
		t.Errorf("%s: Count = %d, %v, but %d rows", expr, n, err, len(ids))
	}
	return ids
}

func TestSpecExamples(t *testing.T) {
	// In ID order.
	want := map[string][]string{
		`releaseDate >= "2020-01-01" AND genres:"Science Fiction"`:   {"m_7f3kq9"},
		`userState.played = false`:                                   {"m_b", "m_c", "m_d", "m_e"},
		`cast.personId = "p_3k9a1x"`:                                 {"m_b"},
		`title:"cranston"`:                                           {"m_7f3kq9", "m_e"},
		`releaseDate >= "2010-01-01"`:                                {"m_7f3kq9", "m_c", "m_e"},
		`episode.airDate < "2020-01-01"`:                             {"ep_old"},
		`state = RUNNING OR state = QUEUED`:                          {"j_queued", "j_running"},
		`batchId = "…"`:                                              {"j_queued"},
		`pinnedWorkerId = "w_gpu01"`:                                 {"j_running"},
		`type = TRANSCRIPTION AND state = FAILED`:                    {"t_1"},
		`state = RUNNING`:                                            {"t_2"},
		`state = IDLE AND capabilities.accelerators.backend = NVENC`: {"w_match"},
		`state = PLAYING OR state = PAUSED OR state = STARTING`:      {"ps_pause", "ps_play", "ps_start"},
		`userId = "u_k91xa2"`:                                        {"ps_end", "ps_start"},
		`movieId = "m_7f3kq9"`:                                       {"ps_end", "ps_start"},
	}
	db := standInDB(t)
	schemas := standIns()
	examples := filtertest.SpecExamples(t, "")
	if len(examples) != len(want) {
		t.Errorf("%d examples in the spec, %d expected results", len(examples), len(want))
	}
	for _, e := range examples {
		s, ok := schemas[e.Resource]
		if !ok {
			t.Errorf("no stand-in schema for %s", e.Resource)
			continue
		}
		ids, ok := want[e.Filter]
		if !ok {
			t.Errorf("no expected result for %s", e.Filter)
			continue
		}
		if got := matching(t, db, s, e.Filter); !slices.Equal(got, ids) {
			t.Errorf("%s: %s: got %v, want %v", e.Resource, e.Filter, got, ids)
		}
	}
}

// Behaviour that the examples do not reach with these schemas.
func TestStandInVariants(t *testing.T) {
	db := standInDB(t)
	schemas := standIns()
	for _, test := range []struct {
		resource, filter string
		want             []string
	}{
		{"playbackSessions", `userId = me`, []string{"ps_play"}},
		{"movies", `genres:"science fiction"`, []string{"m_7f3kq9", "m_b"}},
		{"movies", `NOT genres:"Science Fiction"`, []string{"m_c", "m_d", "m_e"}},
		{"movies", `cast.personId != "p_3k9a1x"`, []string{"m_7f3kq9", "m_c", "m_d", "m_e"}},
		{"movies", `user_state.played = true`, []string{"m_7f3kq9"}},
		{"batchMarkPlayed", `NOT episode.air_date < "2020-01-01"`, []string{"ep_edge", "ep_new", "ep_none"}},
		{"workers", `capabilities.accelerators.backend != NVENC`, []string{"w_cpu", "w_new", "w_qsv"}},
		{"workers", `capabilities.accelerators.backend:QSV`, []string{"w_match", "w_qsv"}},
		{"transcodeJobs", `state != RUNNING`, []string{"j_failed", "j_queued"}},
	} {
		if got := matching(t, db, schemas[test.resource], test.filter); !slices.Equal(got, test.want) {
			t.Errorf("%s: %s: got %v, want %v", test.resource, test.filter, got, test.want)
		}
	}
}

func TestUnknownFields(t *testing.T) {
	invalid := func(t *testing.T, field string, err error) {
		t.Helper()
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != code.Code_INVALID_ARGUMENT || e.HTTPStatus() != 400 {
			t.Errorf("err = %v, want INVALID_ARGUMENT", err)
			return
		}
		if got := e.Message[:len(field)]; got != field {
			t.Errorf("message %q does not name %s", e.Message, field)
		}
	}
	schemas := standIns()
	for _, resource := range slices.Sorted(maps.Keys(schemas)) {
		t.Run(resource, func(t *testing.T) {
			s := schemas[resource].schema
			for _, expr := range []string{"nope = 1", "nope:x", "NOT nope = 1", "nope.id = 1"} {
				_, err := s.Filter(expr)
				invalid(t, "filter", err)
			}
			for _, orderBy := range []string{"nope", "nope desc"} {
				_, err := s.Order(orderBy)
				invalid(t, "orderBy", err)
			}
		})
	}
}
