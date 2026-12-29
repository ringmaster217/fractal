package settings

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	db    *store.DB
	svc   *Service
	clock *testClock
	log   *bytes.Buffer
}

func newEnv(t *testing.T, opts Options) *env {
	t.Helper()
	db := storetest.Open(t)
	e := &env{db: db, clock: &testClock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}, log: &bytes.Buffer{}}
	opts.Now = e.clock.Now
	opts.Log = slog.New(slog.NewTextHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.svc = New(db, opts)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return store.SetMeta(t.Context(), tx, store.MetaServerName, "Home")
	}); err != nil {
		t.Fatal(err)
	}
	return e
}

// update applies edit to the settings.
func (e *env) update(t *testing.T, edit func(*fractalv1.Settings)) (*fractalv1.Settings, error) {
	t.Helper()
	return e.svc.Update(t.Context(), UpdateOptions{}, func(_ *sql.Tx, cur *fractalv1.Settings) error {
		edit(cur)
		return nil
	})
}

func TestOpenCreatesDefaults(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.Etag == "" || got.UpdateTime == nil || got.ServerName != "Home" || got.TmdbApiKeySet || got.TmdbApiKeyHint != "" {
		t.Errorf("settings %v", got)
	}
	want := Defaults()
	want.ServerName, want.Etag, want.UpdateTime = "Home", got.Etag, got.UpdateTime
	if !proto.Equal(got, want) {
		t.Errorf("got\n%v\nwant\n%v", got, want)
	}
	if cur := e.svc.Current(); cur.ServerName != "" || cur.Etag != "" {
		t.Errorf("Current %v", cur)
	}
}

func TestOpenSeedsOnce(t *testing.T) {
	var calls int
	e := newEnv(t, Options{Seed: func(_ context.Context, _ *sql.Tx, s *fractalv1.Settings) error {
		calls++
		s.Transcoding.DefaultProfileIds = []string{"seeded"}
		return nil
	}})
	for range 2 {
		if err := e.svc.Open(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 1 {
		t.Errorf("Seed called %d times", calls)
	}
	if got := e.svc.Current().Transcoding.DefaultProfileIds; !reflect.DeepEqual(got, []string{"seeded"}) {
		t.Errorf("default profiles %v", got)
	}
	// A new Service on the same database loads what was seeded.
	again := New(e.db, Options{})
	if err := again.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := again.Current().Transcoding.DefaultProfileIds; !reflect.DeepEqual(got, []string{"seeded"}) {
		t.Errorf("after a restart %v", got)
	}
}

func TestOpenSeedFailure(t *testing.T) {
	e := newEnv(t, Options{Seed: func(context.Context, *sql.Tx, *fractalv1.Settings) error { return errors.New("no") }})
	if err := e.svc.Open(t.Context()); err == nil {
		t.Fatal("Open succeeded")
	}
	var n int
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT count(*) FROM settings").Scan(&n); err != nil || n != 0 {
		t.Errorf("a row was left: %d, %v", n, err)
	}
}

func TestLoadFillsMissing(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE settings SET value = '{"removedField": 1}'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Sub-messages that are missing are their defaults, region excepted: it is a
	// field of the top level, where "" is a value.
	want := Defaults()
	want.MetadataRegion = ""
	if got := e.svc.Current(); !proto.Equal(got, want) {
		t.Errorf("Current\n%v\nwant\n%v", got, want)
	}
}

func TestUpdate(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	before, _ := e.svc.Get(t.Context())
	e.clock.Advance(time.Hour)
	got, err := e.update(t, func(s *fractalv1.Settings) {
		s.Transcoding.SegmentDuration = durationpb.New(4 * time.Second)
		s.ServerName = "Renamed"
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Etag == before.Etag || got.Transcoding.SegmentDuration.AsDuration() != 4*time.Second || got.ServerName != "Renamed" {
		t.Errorf("result %v", got)
	}
	if !got.UpdateTime.AsTime().Equal(e.clock.Now()) {
		t.Errorf("update time %v", got.UpdateTime.AsTime())
	}
	again, _ := e.svc.Get(t.Context())
	if !proto.Equal(again, got) {
		t.Errorf("Get\n%v\nUpdate\n%v", again, got)
	}
	if name, _, _ := store.GetMeta(t.Context(), e.db.Reader(), store.MetaServerName); name != "Renamed" {
		t.Errorf("server_meta name %q", name)
	}
	if cur := e.svc.Current(); cur.Transcoding.SegmentDuration.AsDuration() != 4*time.Second || cur.ServerName != "" {
		t.Errorf("Current %v", cur)
	}

	// A rejected change writes nothing.
	if _, err := e.update(t, func(s *fractalv1.Settings) { s.Transcoding.SegmentDuration = durationpb.New(time.Millisecond) }); err == nil {
		t.Fatal("accepted a bad value")
	}
	if after, _ := e.svc.Get(t.Context()); !proto.Equal(after, got) {
		t.Errorf("changed by a failed update: %v", after)
	}
}

func TestTMDBKey(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	const key = "tmdb-SECRET-0123456789abcdef"
	got, err := e.update(t, func(s *fractalv1.Settings) { s.TmdbApiKey = " " + key + " " })
	if err != nil {
		t.Fatal(err)
	}
	if got.TmdbApiKey != "" || !got.TmdbApiKeySet || got.TmdbApiKeyHint != "…cdef" {
		t.Errorf("resource %v", got)
	}
	if e.svc.TMDBAPIKey() != key {
		t.Errorf("TMDBAPIKey = %q", e.svc.TMDBAPIKey())
	}
	var value, column string
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT value, tmdb_api_key FROM settings").Scan(&value, &column); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, "SECRET") || column != key {
		t.Errorf("value %q, column %q", value, column)
	}
	if strings.Contains(e.log.String(), "SECRET") {
		t.Errorf("the key is in the log: %s", e.log)
	}
	if g, _ := e.svc.Get(t.Context()); g.TmdbApiKey != "" || !g.TmdbApiKeySet {
		t.Errorf("Get %v", g)
	}
	got, err = e.update(t, func(s *fractalv1.Settings) { s.TmdbApiKey = "" })
	if err != nil {
		t.Fatal(err)
	}
	if got.TmdbApiKeySet || got.TmdbApiKeyHint != "" || e.svc.TMDBAPIKey() != "" {
		t.Errorf("after clearing: %v", got)
	}
}

func TestOnChange(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	var order []string
	var first Change
	remove1 := e.svc.OnChange(func(c Change) { order = append(order, "one"); first = c })
	e.svc.OnChange(func(Change) { order = append(order, "two") })
	e.svc.OnChange(func(Change) { panic("subscriber") })
	e.svc.OnChange(func(Change) { order = append(order, "four") })

	before, _ := e.svc.Get(t.Context())
	if _, err := e.update(t, func(s *fractalv1.Settings) {
		s.Transcoding.HardwareAcceleration.Mode = fractalv1.HardwareAccelerationSettings_PREFERRED
		s.Transcoding.DefaultProfileIds = []string{"x"}
		s.TmdbApiKey = "tmdb-SECRET-0123456789abcdef"
		s.ServerName = "New"
	}); err != nil {
		// The default profile "x" is not checked here: this Service has no Check.
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"one", "two", "four"}) {
		t.Errorf("order %v", order)
	}
	wantPaths := []string{"server_name", "tmdb_api_key", "transcoding.default_profile_ids", "transcoding.hardware_acceleration.mode"}
	if !reflect.DeepEqual(first.Paths, wantPaths) {
		t.Errorf("paths %v, want %v", first.Paths, wantPaths)
	}
	if first.Old.ServerName != "Home" || first.New.ServerName != "New" || first.New.TmdbApiKey == "" ||
		first.Old.Transcoding.HardwareAcceleration.Mode != fractalv1.HardwareAccelerationSettings_DISABLED {
		t.Errorf("old %v new %v", first.Old, first.New)
	}
	if !first.Touches("transcoding") || !first.Touches("transcoding.hardware_acceleration") ||
		first.Touches("transcoding.hardware") || first.Touches("playback") || !first.Touches("server_name") {
		t.Error("Touches")
	}
	if strings.Contains(e.log.String(), "SECRET") || !strings.Contains(e.log.String(), "settings updated") {
		t.Errorf("log: %s", e.log)
	}
	if !strings.Contains(e.log.String(), "subscriber") {
		t.Errorf("the panic is not logged: %s", e.log)
	}
	// The change is a copy.
	first.New.Playback = nil
	if e.svc.Current().Playback == nil {
		t.Error("Change shares memory with the snapshot")
	}

	// No change: nobody is told, and the etag stays.
	order = nil
	after, _ := e.svc.Get(t.Context())
	e.clock.Advance(time.Hour)
	same, err := e.update(t, func(s *fractalv1.Settings) {})
	if err != nil {
		t.Fatal(err)
	}
	if len(order) != 0 || same.Etag != after.Etag || !same.UpdateTime.AsTime().Equal(after.UpdateTime.AsTime()) {
		t.Errorf("no-op: told %v, etag %q (was %q)", order, same.Etag, after.Etag)
	}
	if before.Etag == after.Etag {
		t.Error("the etag did not change")
	}

	remove1()
	order = nil
	if _, err := e.update(t, func(s *fractalv1.Settings) { s.Search.SuggestLimit = 20 }); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(order, []string{"two", "four"}) {
		t.Errorf("after remove: %v", order)
	}
}

func TestValidateOnlyRollsBack(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := e.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "CREATE TABLE scratch (x INTEGER)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var told bool
	e.svc.OnChange(func(Change) { told = true })
	before, _ := e.svc.Get(t.Context())
	got, err := e.svc.Update(t.Context(), UpdateOptions{ValidateOnly: true}, func(tx *sql.Tx, cur *fractalv1.Settings) error {
		cur.Search.SuggestLimit = 33
		_, err := tx.ExecContext(t.Context(), "INSERT INTO scratch VALUES (1)")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Search.SuggestLimit != 33 || got.Etag == before.Etag {
		t.Errorf("the result shows %v", got)
	}
	var n int
	_ = e.db.Reader().QueryRowContext(t.Context(), "SELECT count(*) FROM scratch").Scan(&n)
	after, _ := e.svc.Get(t.Context())
	if n != 0 || told || !proto.Equal(before, after) || e.svc.Current().Search.SuggestLimit != 10 {
		t.Errorf("validateOnly left a trace: rows %d, told %v", n, told)
	}

	// A no-op update keeps what fn wrote elsewhere.
	if _, err := e.svc.Update(t.Context(), UpdateOptions{}, func(tx *sql.Tx, _ *fractalv1.Settings) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO scratch VALUES (2)")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = e.db.Reader().QueryRowContext(t.Context(), "SELECT count(*) FROM scratch").Scan(&n)
	if n != 1 {
		t.Errorf("rows %d, want 1", n)
	}
}

func TestCheckRuns(t *testing.T) {
	wantErr := errors.New("check failed")
	var checked bool
	e := newEnv(t, Options{Check: func(_ context.Context, _ store.Querier, s *fractalv1.Settings) error {
		checked = true
		if s.Search.SuggestLimit == 44 {
			return wantErr
		}
		return nil
	}})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Error("Check not run by Open")
	}
	if _, err := e.update(t, func(s *fractalv1.Settings) { s.Search.SuggestLimit = 44 }); err == nil {
		t.Error("the Check error was swallowed")
	}
	if e.svc.Current().Search.SuggestLimit != 10 {
		t.Error("a checked-out change was kept")
	}
}

func TestAuthSettingsLive(t *testing.T) {
	e := newEnv(t, Options{})
	if err := e.svc.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	a, _ := e.svc.AuthSettings(t.Context())
	if !a.AllowApiKeys {
		t.Fatal("API keys are off by default")
	}
	if _, err := e.update(t, func(s *fractalv1.Settings) { s.Auth.AllowApiKeys = false }); err != nil {
		t.Fatal(err)
	}
	a, _ = e.svc.AuthSettings(t.Context())
	if a.AllowApiKeys {
		t.Error("the change is not seen")
	}
	a.MinPasswordLength = 99
	if b, _ := e.svc.AuthSettings(t.Context()); b.MinPasswordLength == 99 {
		t.Error("AuthSettings returns shared memory")
	}
}
