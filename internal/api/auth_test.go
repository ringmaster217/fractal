package api

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
	"github.com/ringmaster217/fractal/internal/delivery"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/markers"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/search"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/storage"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
	"github.com/ringmaster217/fractal/internal/subtitles"
	"github.com/ringmaster217/fractal/internal/transcode"
	"github.com/ringmaster217/fractal/internal/transfer"
)

const password = "correct horse"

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

// authEnv is a server with the auth routes, a database and a clock.
type authEnv struct {
	t        *testing.T
	db       *store.DB
	svc      *auth.Service
	clock    *testClock
	h        http.Handler
	ops      *operation.Runner
	cfg      *settings.Service
	hub      *events.Hub
	library  *catalog.Service
	workers  *transcode.Workers
	playback *delivery.Service
	search   *search.Service
	transfer *transfer.Service
}

type envOptions struct {
	// probe replaces ffprobe for the scanner.
	probe catalog.ProbeFunc
	// tmdbURL is a fake TMDB; without it lookups go nowhere.
	tmdbURL string
	// settings, when set, overrides the AuthSettings that auth sees.
	settings func(context.Context) (*fractalv1.AuthSettings, error)
	routes   func(rt *Router, svc *auth.Service)
	// log, when set, receives the logs of auth, settings and the requests.
	log *slog.Logger
	// browseRoots and usage are for the filesystem and storage routes.
	browseRoots []string
	usage       func(context.Context, store.Querier) (map[string]storage.Usage, error)
	// diskProbe replaces the probe of storage locations.
	diskProbe    storage.ProbeFunc
	importLimits transfer.Limits
	// bulkLimit is catalog.Options.BulkLimit.
	bulkLimit int
	// allowFetch is subtitles.Options.Allow.
	allowFetch func(netip.Addr) bool
}

func newAuthEnv(t *testing.T, eo envOptions) *authEnv {
	t.Helper()
	db := storetest.Open(t)
	clock := &testClock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
	var authSvc *auth.Service
	hub := events.New(events.Options{
		Log: eo.log, Coalesce: 10 * time.Millisecond,
		Revalidate: func(ctx context.Context, p *auth.Principal) (*auth.Principal, error) {
			return authSvc.Revalidate(ctx, p)
		},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		hub.Shutdown(ctx)
	})
	cfg := settings.New(db, settings.Options{
		Events: hub,
		Log:    eo.log, Now: clock.Now, Seed: transcode.SeedProfiles,
		Check: func(ctx context.Context, q store.Querier, s *fractalv1.Settings) error {
			if err := transcode.CheckDefaultProfiles(ctx, q, s); err != nil {
				return err
			}
			return storage.CheckDefaultLocation(ctx, q, s)
		},
	})
	if err := cfg.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	profiles := transcode.NewProfiles(db, transcode.ProfileOptions{Settings: cfg, Now: clock.Now})
	authSettings := eo.settings
	if authSettings == nil {
		authSettings = cfg.AuthSettings
	}
	svc := auth.New(db, auth.Options{
		Log:      eo.log,
		Now:      clock.Now,
		Settings: authSettings,
		// Cheap, so that the tests are fast even with the race detector.
		Hash: auth.HashParams{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32},
	})
	authSvc = svc
	svc.OnChange(hub.PrincipalChanged)
	ops := operation.New(db, operation.Options{Now: clock.Now, ProgressInterval: -1})
	if err := ops.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Registered after storetest.Open, so it runs before the database closes.
	// Not t.Context(): that is already cancelled when cleanups run.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := ops.Close(ctx); err != nil {
			t.Error(err)
		}
	})
	var locations *storage.Service
	var library *catalog.Service
	fsys := fsaccess.New(fsaccess.Options{
		Roots:              eo.browseRoots,
		LibraryDirectories: func(ctx context.Context) ([]string, error) { return library.Directories(ctx) },
		StorageLocations:   func(ctx context.Context) ([]fsaccess.StoragePath, error) { return locations.Paths(ctx) },
	})
	if eo.usage == nil {
		eo.usage = transcode.Usage
	}
	locations = storage.New(db, storage.Options{Settings: cfg, FS: fsys, Log: eo.log, Now: clock.Now, Usage: eo.usage, Events: hub, Probe: eo.diskProbe})
	if err := locations.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(locations.Close)
	pictures := images.New(db, images.Options{DataDir: t.TempDir(), Settings: cfg, Events: hub, Log: eo.log, Now: clock.Now, Wait: 2 * time.Second})
	t.Cleanup(pictures.Close)
	library = catalog.New(db, catalog.Options{
		Images: pictures,
		FS:     fsys, Settings: cfg, Operations: ops, Events: hub, Log: eo.log, Now: clock.Now, Probe: eo.probe, BulkLimit: eo.bulkLimit,
		TMDB: &tmdb.Client{
			BaseURL: cmp.Or(eo.tmdbURL, "http://127.0.0.1:1"), ImageURL: cmp.Or(eo.tmdbURL, "http://127.0.0.1:1") + "/img", Interval: time.Nanosecond,
			Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() },
		},
	})
	cfg.OnChange(library.SettingsChanged)
	found := markers.New(db, markers.Options{Settings: cfg, Changed: library.ItemsChanged, Log: eo.log, Now: clock.Now})
	library.OnScanned(found.Scanned)
	library.OnFileChanged(found.ItemsFileChanged)
	jobs := transcode.NewJobs(db, transcode.JobOptions{
		Markers:  found,
		Settings: cfg, Locations: locations, DataDir: t.TempDir(), Events: hub, ItemsChanged: library.ItemsChanged, Log: eo.log, Now: clock.Now,
	})
	library.OnScanned(jobs.Scanned)
	library.OnDeleting(jobs.ItemsDeleting)
	library.OnMissing(jobs.ItemsMissing)
	library.OnFileChanged(jobs.ItemsFileChanged)
	profiles.OnChange(jobs.ProfileChanged)
	cfg.OnChange(jobs.SettingsChanged)
	workers := transcode.NewWorkers(jobs)
	svc.RegisterVerifier(transcode.WorkerTokenPrefix, workers.Authenticate)
	playback := delivery.New(db, delivery.Options{
		Settings: cfg, Auth: svc, Events: hub, Log: eo.log, Now: clock.Now, Locations: locations, FS: fsys,
	})
	svc.RegisterVerifier(delivery.TokenPrefix, playback.Authenticate)
	svc.OnChange(playback.AccessChanged)
	library.OnDeleting(playback.ItemsDeleting)
	subs := subtitles.New(db, subtitles.Options{
		DataDir: t.TempDir(), FS: fsys, Settings: cfg, Operations: ops, Changed: library.ItemsChanged, Log: eo.log, Now: clock.Now,
		Allow: eo.allowFetch,
		Transcript: func(ctx context.Context, id string, movie bool) (*fractalv1.TranscriptContent, error) {
			content, _, err := playback.Transcript(ctx, id, movie)
			return content, err
		},
	})
	library.OnDeleting(subs.ItemsDeleting)
	library.OnScanned(subs.Scanned)
	playback.AddSets(subs.ManifestSets)
	jobs.OnTranscribed(subs.Transcribed)
	finder := search.New(search.Options{DB: db, Catalog: library, Settings: cfg, Log: eo.log, Now: clock.Now})
	archives := transfer.New(db, transfer.Options{
		DataDir: t.TempDir(), FS: fsys, Operations: ops, Settings: cfg, Auth: svc, Library: library, Locations: locations,
		Profiles: profiles, Workers: workers, Subtitles: subs, Log: eo.log, Now: clock.Now, Limits: eo.importLimits,
	})
	rd := NewReadiness(db, eo.log)
	rd.Register(locations.Checks)
	rd.Register(pictures.Checks)
	opts := Options{
		Log: eo.log, DB: db, Auth: svc, Version: "1.2.3", Operations: ops, Settings: cfg, Profiles: profiles, Jobs: jobs, Workers: workers,
		Storage: locations, Playback: playback, Filesystem: fsys, FilesystemLimiter: NewRateLimiter(filesystemBurst, filesystemPerSecond, clock.Now),
		Readiness: rd, Events: hub, Catalog: library, Images: pictures, Subtitles: subs, Markers: found,
		Search: finder, Transfer: archives,
	}
	rt := NewRouter()
	registerServerInfo(rt, opts)
	registerAuth(rt, opts)
	registerUsers(rt, opts)
	registerSessions(rt, opts)
	registerAPIKeys(rt, opts)
	registerOperations(rt, opts)
	registerSettings(rt, opts)
	registerTranscodeProfiles(rt, opts)
	registerStorageLocations(rt, opts)
	registerTranscodeJobs(rt, opts)
	registerTranscripts(rt, opts)
	registerWorkers(rt, opts)
	registerFilesystem(rt, opts)
	registerEvents(rt, opts)
	registerLibraries(rt, opts)
	registerCatalog(rt, opts)
	registerWatchStates(rt, opts)
	registerImages(rt, opts)
	registerSubtitles(rt, opts)
	registerMarkers(rt, opts)
	registerSearch(rt, opts)
	registerTransfer(rt, opts)
	registerHealth(rt, opts)
	registerPlayback(rt, opts)
	registerDelivery(rt, opts)
	if eo.routes != nil {
		eo.routes(rt, svc)
	}
	return &authEnv{t: t, db: db, svc: svc, clock: clock, h: Root(opts, rt), ops: ops, cfg: cfg, hub: hub, library: library, workers: workers, playback: playback, search: finder, transfer: archives}
}

type response struct {
	*httptest.ResponseRecorder
}

func (r response) body() string { return strings.TrimSpace(r.Body.String()) }

// do sends a request. An empty token sends no Authorization header; addr is
// the peer address.
func (e *authEnv) do(method, path, token, body, addr string) response {
	e.t.Helper()
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "test-agent/1")
	if addr == "" {
		addr = "192.0.2.1"
	}
	req.RemoteAddr = addr + ":4000"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return response{rec}
}

func (e *authEnv) post(path, token, body string) response { return e.do("POST", path, token, body, "") }

func (e *authEnv) get(path, token string) response { return e.do("GET", path, token, "", "") }

func (e *authEnv) status(r response, want int) {
	e.t.Helper()
	if r.Code != want {
		e.t.Fatalf("status %d, want %d: %s", r.Code, want, r.body())
	}
}

func (e *authEnv) errStatus(r response, httpStatus int, status string) {
	e.t.Helper()
	e.status(r, httpStatus)
	var body struct{ Error struct{ Status string } }
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || body.Error.Status != status {
		e.t.Fatalf("error %s, want %s (%v)", r.body(), status, err)
	}
}

func (e *authEnv) signInResponse(r response) *fractalv1.SignInResponse {
	e.t.Helper()
	e.status(r, 200)
	var out fractalv1.SignInResponse
	if err := protojson.Unmarshal(r.Body.Bytes(), &out); err != nil {
		e.t.Fatalf("decoding %s: %v", r.body(), err)
	}
	return &out
}

func (e *authEnv) setup() *fractalv1.SignInResponse {
	e.t.Helper()
	return e.signInResponse(e.post("/v1/auth:setup", "", fmt.Sprintf(`{"username":"aaron","password":%q,"serverName":"Home","deviceName":"Laptop"}`, password)))
}

func (e *authEnv) signIn(username, pw string) response {
	return e.post("/v1/auth:signIn", "", fmt.Sprintf(`{"username":%q,"password":%q,"deviceName":"Phone","deviceId":"phone-1"}`, username, pw))
}

func (e *authEnv) signInOK() *fractalv1.SignInResponse {
	e.t.Helper()
	return e.signInResponse(e.signIn("aaron", password))
}

func (e *authEnv) refresh(token string) response {
	return e.post("/v1/auth:refresh", "", fmt.Sprintf(`{"refreshToken":%q}`, token))
}

func (e *authEnv) exec(query string, args ...any) {
	e.t.Helper()
	err := e.db.Write(e.t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(e.t.Context(), query, args...)
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *authEnv) count(query string, args ...any) (n int) {
	e.t.Helper()
	if err := e.db.Reader().QueryRowContext(e.t.Context(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestServerInfo(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	var before fractalv1.ServerInfo
	r := e.get("/v1/serverInfo", "")
	e.status(r, 200)
	if err := protojson.Unmarshal(r.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}
	if before.ApiVersion != "v1" || before.Version != "1.2.3" || !before.SetupRequired || before.ServerName != "" || before.ServerId == "" {
		t.Errorf("before setup: %v", &before)
	}
	if len(before.SupportedAuthMethods) != 2 || before.SupportedAuthMethods[0] != fractalv1.AuthMethod_PASSWORD || before.SupportedAuthMethods[1] != fractalv1.AuthMethod_API_KEY {
		t.Errorf("auth methods %v", before.SupportedAuthMethods)
	}

	e.setup()
	var after fractalv1.ServerInfo
	if err := protojson.Unmarshal(e.get("/v1/serverInfo", "").Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if after.SetupRequired || after.ServerName != "Home" || after.ServerId != before.ServerId {
		t.Errorf("after setup: %v", &after)
	}

	off := newAuthEnv(t, envOptions{settings: func(context.Context) (*fractalv1.AuthSettings, error) {
		return &fractalv1.AuthSettings{AllowApiKeys: false}, nil
	}})
	var info fractalv1.ServerInfo
	if err := protojson.Unmarshal(off.get("/v1/serverInfo", "").Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info.SupportedAuthMethods) != 1 || info.SupportedAuthMethods[0] != fractalv1.AuthMethod_PASSWORD {
		t.Errorf("api keys off: %v", info.SupportedAuthMethods)
	}
}

func TestSetup(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	r := e.post("/v1/auth:setup", "", fmt.Sprintf(`{"username":" Aaron ","password":%q,"displayName":"Aaron","email":"a@example.com","deviceName":"Laptop"}`, password))
	var raw map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["user"].(map[string]any)["password"]; ok {
		t.Error("the response carries a password")
	}
	resp := e.signInResponse(r)
	if resp.TokenType != "Bearer" || !strings.HasPrefix(resp.AccessToken, "eyJ") || !strings.HasPrefix(resp.RefreshToken, "rt_") || !strings.HasPrefix(resp.SessionId, "s_") {
		t.Errorf("response %v", resp)
	}
	if raw["expiresIn"] != "3600s" || raw["refreshTokenExpiresIn"] != "2592000s" {
		t.Errorf("lifetimes %v %v", raw["expiresIn"], raw["refreshTokenExpiresIn"])
	}
	u := resp.User
	if u.Role != fractalv1.Role_OWNER || u.Username != "Aaron" || !strings.HasPrefix(u.Id, "u_") || !u.Enabled ||
		len(u.Permissions) != 5 || u.ActiveSessionCount != 1 || u.Etag == "" || u.LastSignInTime == nil ||
		u.Preferences.ResumeThresholdPercent != 2 || u.Preferences.PlayedThresholdPercent != 90 {
		t.Errorf("user %v", u)
	}
	// The token works.
	me := e.get("/v1/users/me", resp.AccessToken)
	e.status(me, 200)
	// The server name defaults when not given.
	if got := e.count("SELECT COUNT(*) FROM server_meta WHERE key = 'server_name' AND value = 'Fractal'"); got != 1 {
		t.Errorf("default server name not stored")
	}
	// Only the hash is stored, and it is Argon2id.
	var hash string
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT password_hash FROM users").Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") || strings.Contains(hash, password) {
		t.Errorf("stored hash %q", hash)
	}
}

func TestSetupTwice(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	valid := fmt.Sprintf(`{"username":"other","password":%q}`, password)
	e.errStatus(e.post("/v1/auth:setup", "", valid), 400, "FAILED_PRECONDITION")
	// A body with bad values fails the same way: the pre-check runs before
	// validation, and so before any hashing.
	e.errStatus(e.post("/v1/auth:setup", "", `{"username":"","password":"x"}`), 400, "FAILED_PRECONDITION")
	// A body that cannot be decoded is refused before the handler.
	e.errStatus(e.post("/v1/auth:setup", "", `{"nope":1}`), 400, "INVALID_ARGUMENT")
	if n := e.count("SELECT COUNT(*) FROM users"); n != 1 {
		t.Errorf("%d users", n)
	}
}

func TestSetupConcurrent(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	const n = 8
	var wg sync.WaitGroup
	results := make([]response, n)
	start := make(chan struct{})
	for i := range n {
		wg.Go(func() {
			<-start
			body := fmt.Sprintf(`{"username":"user%d","password":%q}`, i, password)
			req := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/auth:setup", strings.NewReader(body))
			req.RemoteAddr = "192.0.2.1:1"
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			results[i] = response{rec}
		})
	}
	close(start)
	wg.Wait()
	ok, failed := 0, 0
	for _, r := range results {
		switch {
		case r.Code == 200:
			ok++
		case r.Code == 400 && strings.Contains(r.body(), "FAILED_PRECONDITION"):
			failed++
		default:
			t.Errorf("status %d: %s", r.Code, r.body())
		}
	}
	if ok != 1 || failed != n-1 {
		t.Errorf("%d succeeded and %d failed, want 1 and %d", ok, failed, n-1)
	}
	if got := e.count("SELECT COUNT(*) FROM users"); got != 1 {
		t.Errorf("%d users", got)
	}
}

func TestSetupInvalid(t *testing.T) {
	for name, body := range map[string]string{
		"empty username":   `{"username":"","password":"correct horse"}`,
		"username space":   `{"username":"a b","password":"correct horse"}`,
		"long username":    `{"username":"` + strings.Repeat("a", 65) + `","password":"correct horse"}`,
		"short password":   `{"username":"aaron","password":"short"}`,
		"no password":      `{"username":"aaron"}`,
		"bad email":        `{"username":"aaron","password":"correct horse","email":"nope"}`,
		"long server name": `{"username":"aaron","password":"correct horse","serverName":"` + strings.Repeat("s", 101) + `"}`,
		"long name":        `{"username":"aaron","password":"correct horse","displayName":"` + strings.Repeat("n", 129) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := newAuthEnv(t, envOptions{})
			e.errStatus(e.post("/v1/auth:setup", "", body), 400, "INVALID_ARGUMENT")
			if n := e.count("SELECT COUNT(*) FROM users"); n != 0 {
				t.Errorf("%d users created", n)
			}
		})
	}
}

func TestSignIn(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	e.clock.Advance(time.Minute)
	r := e.do("POST", "/v1/auth:signIn", "", fmt.Sprintf(`{"username":"AARON","password":%q,"deviceName":"Phone","deviceId":"phone-1"}`, password), "198.51.100.7")
	resp := e.signInResponse(r)
	if resp.User.Username != "aaron" || resp.User.ActiveSessionCount != 2 || resp.ExpiresIn.AsDuration() != time.Hour ||
		resp.RefreshTokenExpiresIn.AsDuration() != 720*time.Hour {
		t.Errorf("response %v", resp)
	}
	if !resp.User.LastSignInTime.AsTime().Equal(e.clock.Now()) {
		t.Errorf("last sign-in %v", resp.User.LastSignInTime)
	}
	var name, id, ip, agent string
	err := e.db.Reader().QueryRowContext(t.Context(),
		"SELECT device_name, device_id, ip_address, user_agent FROM sessions WHERE id = ?", resp.SessionId).Scan(&name, &id, &ip, &agent)
	if err != nil {
		t.Fatal(err)
	}
	if name != "Phone" || id != "phone-1" || ip != "198.51.100.7" || agent != "test-agent/1" {
		t.Errorf("session %q %q %q %q", name, id, ip, agent)
	}
	// Signing in again with the same device makes another session.
	if again := e.signInOK(); again.SessionId == resp.SessionId {
		t.Error("session reused")
	}
	e.errStatus(e.post("/v1/auth:signIn", "", `{"username":"aaron","password":"x","extra":1}`), 400, "INVALID_ARGUMENT")
}

func TestSignInGenericFailure(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	e.exec(`INSERT INTO users (id, username, username_key, password_hash, role, enabled, password_update_time, create_time, update_time)
		SELECT 'u_off', 'off', 'off', password_hash, 3, 0, 1, 1, 1 FROM users WHERE username = 'aaron'`)
	unknown := e.signIn("nobody", password)
	wrong := e.signIn("aaron", "wrong password")
	disabled := e.signIn("off", password)
	e.status(unknown, 401)
	for name, r := range map[string]response{"wrong": wrong, "disabled": disabled} {
		if r.Code != 401 || r.body() != unknown.body() {
			t.Errorf("%s: %d %s, want %s", name, r.Code, r.body(), unknown.body())
		}
		if r.Header().Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: no WWW-Authenticate", name)
		}
	}
}

func TestSignInRehash(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	old, err := auth.HashPassword(password, auth.HashParams{Memory: 32, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32})
	if err != nil {
		t.Fatal(err)
	}
	e.exec("UPDATE users SET password_hash = ?", old)
	var pwTime int64
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT password_update_time FROM users").Scan(&pwTime); err != nil {
		t.Fatal(err)
	}
	e.signInOK()
	var hash string
	var pwAfter int64
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT password_hash, password_update_time FROM users").Scan(&hash, &pwAfter); err != nil {
		t.Fatal(err)
	}
	if hash == old || !strings.HasPrefix(hash, "$argon2id$v=19$m=64,t=1,p=1$") || pwAfter != pwTime {
		t.Errorf("hash %q, update time %d (was %d)", hash, pwAfter, pwTime)
	}
	e.signInOK() // the new hash works
}

func TestSignInLockoutUsername(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	wrong := e.signIn("aaron", "wrong")
	e.status(wrong, 401)
	for range 4 {
		e.status(e.signIn("aaron", "wrong"), 401)
	}
	// Locked: even the right password gets the generic error, and nothing in
	// the response says why.
	locked := e.signIn("aaron", password)
	if locked.Code != 401 || locked.body() != wrong.body() {
		t.Errorf("locked: %d %s, want 401 %s", locked.Code, locked.body(), wrong.body())
	}
	if strings.Contains(locked.body(), "details") || locked.Header().Get("Retry-After") != "" {
		t.Errorf("locked response gives a hint: %s", locked.body())
	}
	// Retrying does not extend the lock.
	e.clock.Advance(14 * time.Minute)
	e.status(e.signIn("aaron", password), 401)
	e.clock.Advance(time.Minute)
	e.status(e.signIn("aaron", password), 200)

	// A username that does not exist locks in the same way.
	for range 5 {
		e.status(e.signIn("ghost", "wrong"), 401)
	}
	ghost := e.signIn("ghost", password)
	if ghost.Code != 401 || ghost.body() != wrong.body() {
		t.Errorf("ghost: %d %s", ghost.Code, ghost.body())
	}
	e.clock.Advance(15 * time.Minute)
	e.status(e.signIn("aaron", password), 200)
}

func TestSignInLockoutAddress(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	attack := func(i int) response {
		return e.do("POST", "/v1/auth:signIn", "", fmt.Sprintf(`{"username":"guess%d","password":"x"}`, i), "203.0.113.9")
	}
	for i := range 20 {
		e.status(attack(i), 401)
	}
	signIn := func(addr string) response {
		return e.do("POST", "/v1/auth:signIn", "", fmt.Sprintf(`{"username":"aaron","password":%q}`, password), addr)
	}
	// The address is locked, whoever is asking from it.
	if r := signIn("203.0.113.9"); r.Code != 401 {
		t.Errorf("locked address: %d %s", r.Code, r.body())
	}
	if r := signIn("203.0.113.10"); r.Code != 200 {
		t.Errorf("other address: %d %s", r.Code, r.body())
	}
	e.clock.Advance(15 * time.Minute)
	if r := signIn("203.0.113.9"); r.Code != 200 {
		t.Errorf("after the lockout: %d %s", r.Code, r.body())
	}
}

func TestRefreshRotation(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	first := e.signInOK()
	e.clock.Advance(10 * time.Minute)
	second := e.signInResponse(e.refresh(first.RefreshToken))
	if second.SessionId != first.SessionId || second.RefreshToken == first.RefreshToken || second.AccessToken == first.AccessToken {
		t.Errorf("rotation: %v / %v", first, second)
	}
	e.status(e.get("/v1/users/me", second.AccessToken), 200)
	// The session slides.
	var expire int64
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT expire_time FROM sessions WHERE id = ?", first.SessionId).Scan(&expire); err != nil {
		t.Fatal(err)
	}
	if want := e.clock.Now().Add(720 * time.Hour).UnixMicro(); expire != want {
		t.Errorf("expire_time %d, want %d", expire, want)
	}
	third := e.signInResponse(e.refresh(second.RefreshToken))
	if third.RefreshToken == second.RefreshToken {
		t.Error("not rotated")
	}
}

func TestRefreshReuseRevokesFamily(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	other := e.signInOK()
	rt1 := e.signInOK()
	rt2 := e.signInResponse(e.refresh(rt1.RefreshToken))
	e.status(e.get("/v1/users/me", rt1.AccessToken), 200)

	// The old token is presented again: someone else holds it.
	e.status(e.refresh(rt1.RefreshToken), 401)

	// The whole family is gone: the newest refresh token and both access tokens.
	e.status(e.refresh(rt2.RefreshToken), 401)
	e.status(e.get("/v1/users/me", rt1.AccessToken), 401)
	e.status(e.get("/v1/users/me", rt2.AccessToken), 401)
	if n := e.count("SELECT COUNT(*) FROM sessions WHERE id = ?", rt1.SessionId); n != 0 {
		t.Error("the session row survived")
	}
	if n := e.count("SELECT COUNT(*) FROM refresh_tokens WHERE session_id = ?", rt1.SessionId); n != 0 {
		t.Error("refresh tokens survived")
	}
	// Another session of the same user is untouched.
	e.status(e.get("/v1/users/me", other.AccessToken), 200)
	e.status(e.refresh(other.RefreshToken), 200)
}

func TestRefreshInvalid(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	e.errStatus(e.refresh(""), 400, "INVALID_ARGUMENT")
	e.errStatus(e.refresh("rt_garbage"), 401, "UNAUTHENTICATED")
	e.errStatus(e.refresh("not a refresh token"), 401, "UNAUTHENTICATED")
	e.errStatus(e.post("/v1/auth:refresh", "", `{"refreshToken":"x","extra":1}`), 400, "INVALID_ARGUMENT")

	expired := e.signInOK()
	e.clock.Advance(721 * time.Hour)
	e.errStatus(e.refresh(expired.RefreshToken), 401, "UNAUTHENTICATED")
	// The expired session was deleted with its token. The setup session, also
	// expired, stays until it is used or the user signs in.
	if n := e.count("SELECT COUNT(*) FROM sessions WHERE id = ?", expired.SessionId); n != 0 {
		t.Error("an expired session survived its refresh")
	}

	disabled := e.signInOK()
	e.exec("UPDATE users SET enabled = 0")
	e.errStatus(e.refresh(disabled.RefreshToken), 401, "UNAUTHENTICATED")
	// A disabled user's token is refused without revoking the session.
	if n := e.count("SELECT COUNT(*) FROM sessions WHERE id = ?", disabled.SessionId); n != 1 {
		t.Error("a refresh by a disabled user revoked the session")
	}
}

func TestPasswordChangeInvalidatesTokens(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	setup := e.setup()
	a := e.signInOK()
	b := e.signInOK()
	for _, tok := range []string{a.AccessToken, b.AccessToken, setup.AccessToken} {
		e.status(e.get("/v1/users/me", tok), 200)
	}
	if err := e.svc.SetPassword(t.Context(), a.User.Id, "a new password", a.SessionId); err != nil {
		t.Fatal(err)
	}
	// Every outstanding access token is dead, the caller's included.
	for name, tok := range map[string]string{"a": a.AccessToken, "b": b.AccessToken, "setup": setup.AccessToken} {
		if r := e.get("/v1/users/me", tok); r.Code != 401 {
			t.Errorf("%s's access token: %d", name, r.Code)
		}
	}
	// Other sessions are revoked, the caller's can refresh.
	e.status(e.refresh(b.RefreshToken), 401)
	e.status(e.refresh(setup.RefreshToken), 401)
	renewed := e.signInResponse(e.refresh(a.RefreshToken))
	e.status(e.get("/v1/users/me", renewed.AccessToken), 200)

	e.status(e.signIn("aaron", password), 401)
	e.status(e.signIn("aaron", "a new password"), 200)

	if err := e.svc.SetPassword(t.Context(), a.User.Id, "short", ""); err == nil {
		t.Error("a short password was accepted")
	}
	if err := e.svc.SetPassword(t.Context(), "u_nobody", "a new password", ""); apierr.From(err).Code != code.Code_NOT_FOUND {
		t.Errorf("unknown user: %v", err)
	}
}

func TestAccessTokenRejected(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()

	expired := e.signInOK()
	e.clock.Advance(time.Hour)
	e.errStatus(e.get("/v1/users/me", expired.AccessToken), 401, "UNAUTHENTICATED")

	disabled := e.signInOK()
	e.status(e.get("/v1/users/me", disabled.AccessToken), 200)
	e.exec("UPDATE users SET enabled = 0")
	e.status(e.get("/v1/users/me", disabled.AccessToken), 401)
	e.exec("UPDATE users SET enabled = 1")
	e.status(e.get("/v1/users/me", disabled.AccessToken), 200)

	revoked := e.signInOK()
	e.exec("DELETE FROM sessions WHERE id = ?", revoked.SessionId)
	e.status(e.get("/v1/users/me", revoked.AccessToken), 401)

	// An access token outlives a session that expired before it.
	short := e.signInOK()
	e.exec("UPDATE sessions SET expire_time = ? WHERE id = ?", e.clock.Now().Add(-time.Second).UnixMicro(), short.SessionId)
	e.status(e.get("/v1/users/me", short.AccessToken), 401)

	tampered := e.signInOK().AccessToken
	e.status(e.get("/v1/users/me", tampered[:len(tampered)-2]+"xx"), 401)
}

func TestSignOut(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	a, b := e.signInOK(), e.signInOK()
	r := e.post("/v1/auth:signOut", a.AccessToken, "")
	e.status(r, 200)
	if r.body() != "{}" {
		t.Errorf("body %s", r.body())
	}
	e.status(e.get("/v1/users/me", a.AccessToken), 401)
	e.status(e.refresh(a.RefreshToken), 401)
	e.status(e.get("/v1/users/me", b.AccessToken), 200)

	e.errStatus(e.post("/v1/auth:signOut", "", ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.post("/v1/auth:signOut", b.AccessToken, `{"x":1}`), 400, "INVALID_ARGUMENT")
	e.status(e.post("/v1/auth:signOut", b.AccessToken, `{}`), 200)
}

func TestSignOutAll(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	setup := e.setup()
	a, b := e.signInOK(), e.signInOK()
	e.status(e.post("/v1/auth:signOutAll", a.AccessToken, ""), 200)
	for _, s := range []*fractalv1.SignInResponse{setup, a, b} {
		e.status(e.get("/v1/users/me", s.AccessToken), 401)
		e.status(e.refresh(s.RefreshToken), 401)
	}
	if n := e.count("SELECT COUNT(*) FROM sessions"); n != 0 {
		t.Errorf("%d sessions left", n)
	}
	e.errStatus(e.post("/v1/auth:signOutAll", "", ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.post("/v1/auth:signOutAll", e.signInOK().AccessToken, `{"x":1}`), 400, "INVALID_ARGUMENT")
}

func TestCurrentUser(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	live := e.signInOK()
	// A session that has expired is not active.
	dead := e.signInOK()
	e.exec("UPDATE sessions SET expire_time = ? WHERE id = ?", e.clock.Now().Add(-time.Hour).UnixMicro(), dead.SessionId)

	r := e.get("/v1/users/me", live.AccessToken)
	e.status(r, 200)
	var raw map[string]any
	if err := json.Unmarshal(r.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if _, ok := raw["password"]; ok {
		t.Error("password in the response")
	}
	var u fractalv1.User
	if err := protojson.Unmarshal(r.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	if u.Username != "aaron" || u.Role != fractalv1.Role_OWNER || len(u.Permissions) != 5 || u.Etag == "" ||
		u.ActiveSessionCount != 2 || u.PasswordUpdateTime == nil || u.CreateTime == nil {
		t.Errorf("user %v", &u)
	}
	if r := e.get("/v1/users/me?fields=username,role", live.AccessToken); !strings.Contains(r.body(), `"username"`) || strings.Contains(r.body(), "etag") {
		t.Errorf("fields: %s", r.body())
	}

	none := e.get("/v1/users/me", "")
	e.errStatus(none, 401, "UNAUTHENTICATED")
	if v := none.Header().Values("WWW-Authenticate"); len(v) != 1 || v[0] != "Bearer" {
		t.Errorf("WWW-Authenticate %q", v)
	}
}

func TestBearerParsing(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	e.setup()
	s := e.signInOK()
	send := func(header string) int {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/users/me", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec.Code
	}
	for header, want := range map[string]int{
		"":                         401,
		"Basic " + s.AccessToken:   401,
		"Bearer":                   401,
		"Bearer ":                  401,
		"Bearer    ":               401,
		s.AccessToken:              401,
		"Bearer nonsense":          401,
		"Bearer eyJ.x.y":           401,
		"bearer " + s.AccessToken:  200,
		"BEARER " + s.AccessToken:  200,
		"Bearer " + s.AccessToken:  200,
		"Bearer " + s.RefreshToken: 401,
		"Bearer wet_something":     401,
		"Bearer et_something":      401,
		"Bearer dt_unregistered":   401,
	} {
		if got := send(header); got != want {
			t.Errorf("Authorization %q: %d, want %d", header, got, want)
		}
	}
	// A refresh token used as a bearer must not count as a use: it still works
	// at auth:refresh.
	e.status(e.refresh(s.RefreshToken), 200)
}

func TestWrongPlane(t *testing.T) {
	var worker, delivery, bad = "tst_valid", "tsd_valid", "tst_bad"
	e := newAuthEnv(t, envOptions{routes: func(rt *Router, svc *auth.Service) {
		verify := func(valid string, plane auth.Plane) auth.Verifier {
			return func(_ context.Context, token string) (*auth.Principal, error) {
				if token != valid {
					return nil, apierr.Unauthenticated("bad token")
				}
				return &auth.Principal{Plane: plane, WorkerID: "w_1"}, nil
			}
		}
		svc.RegisterVerifier("tst_", verify(worker, auth.PlaneWorker))
		svc.RegisterVerifier("tsd_", verify(delivery, auth.PlaneDelivery))
		rt.Handle("GET", "/v1/test/worker", RequirePlane(svc, auth.PlaneWorker)(
			Unary(NoBody, func(r *http.Request, _ *emptypb.Empty) (*emptypb.Empty, error) {
				if auth.FromContext(r.Context()).WorkerID != "w_1" {
					t.Error("principal not in the context")
				}
				return &emptypb.Empty{}, nil
			})))
	}})
	e.setup()
	user := e.signInOK()

	// A valid credential of another plane is forbidden, not unauthenticated.
	e.errStatus(e.get("/v1/users/me", worker), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/me", delivery), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/auth:signOut", worker, ""), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/auth:signOutAll", delivery, ""), 403, "PERMISSION_DENIED")
	// An invalid one is unauthenticated.
	e.errStatus(e.get("/v1/users/me", bad), 401, "UNAUTHENTICATED")

	e.status(e.get("/v1/test/worker", worker), 200)
	e.errStatus(e.get("/v1/test/worker", user.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/test/worker", delivery), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/test/worker", bad), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/test/worker", ""), 401, "UNAUTHENTICATED")
}

func TestRegisterVerifierPanics(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	ok := func(context.Context, string) (*auth.Principal, error) { return nil, nil }
	for _, prefix := range []string{"dt_", "dt_x", "d", "rt_", "wet_", "et_", "eyJ", "", "e", "frk_", "frk_abc", "f", "fr"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("RegisterVerifier(%q) did not panic", prefix)
				}
			}()
			e.svc.RegisterVerifier(prefix, ok)
		}()
	}
}

func TestRequire(t *testing.T) {
	e := newAuthEnv(t, envOptions{routes: func(rt *Router, svc *auth.Service) {
		rt.Handle("GET", "/v1/test/manage", Require(svc, fractalv1.Permission_SERVER_MANAGE)(
			Unary(NoBody, func(*http.Request, *emptypb.Empty) (*emptypb.Empty, error) { return &emptypb.Empty{}, nil })))
		rt.Handle("GET", "/v1/test/both", Require(svc, fractalv1.Permission_LIBRARY_READ, fractalv1.Permission_METADATA_EDIT)(
			Unary(NoBody, func(*http.Request, *emptypb.Empty) (*emptypb.Empty, error) { return &emptypb.Empty{}, nil })))
	}})
	owner := e.setup()
	// Users of other roles, made directly: user creation is another task's.
	add := func(id string, role int, overrides string) {
		e.exec(`INSERT INTO users (id, username, username_key, password_hash, role, permission_overrides, enabled,
			password_update_time, create_time, update_time)
			SELECT ?, ?, ?, password_hash, ?, ?, 1, password_update_time, 1, 1 FROM users WHERE role = 1`, id, id, id, role, overrides)
	}
	add("admin", 2, "[]")
	add("adminlimited", 2, `["-SERVER_MANAGE"]`)
	add("member", 3, "[]")
	add("memberplus", 3, `["+SERVER_MANAGE"]`)
	add("guest", 4, "[]")
	add("editor", 4, `["+METADATA_EDIT"]`)
	for username, wantManage := range map[string]int{"admin": 200, "adminlimited": 403, "member": 403, "memberplus": 200, "guest": 403} {
		tok := e.signInResponse(e.signIn(username, password)).AccessToken
		if got := e.get("/v1/test/manage", tok).Code; got != wantManage {
			t.Errorf("%s: /manage %d, want %d", username, got, wantManage)
		}
	}
	e.status(e.get("/v1/test/manage", owner.AccessToken), 200)
	// The owner's permissions cannot be removed by an override.
	e.exec("UPDATE users SET permission_overrides = '[\"-SERVER_MANAGE\"]' WHERE role = 1")
	e.status(e.get("/v1/test/manage", owner.AccessToken), 200)

	// All of several permissions are needed.
	editor := e.signInResponse(e.signIn("editor", password)).AccessToken
	guest := e.signInResponse(e.signIn("guest", password)).AccessToken
	e.status(e.get("/v1/test/both", editor), 200)
	r := e.get("/v1/test/both", guest)
	e.errStatus(r, 403, "PERMISSION_DENIED")
	if !strings.Contains(r.body(), "METADATA_EDIT") {
		t.Errorf("the message does not say what is missing: %s", r.body())
	}
	e.errStatus(e.get("/v1/test/manage", ""), 401, "UNAUTHENTICATED")

	// Permissions are read live: a demotion applies to a token already issued.
	adminTok := e.signInResponse(e.signIn("admin", password)).AccessToken
	e.status(e.get("/v1/test/manage", adminTok), 200)
	e.exec("UPDATE users SET role = 4 WHERE id = 'admin'")
	e.errStatus(e.get("/v1/test/manage", adminTok), 403, "PERMISSION_DENIED")
}

// The refresh token carries no permission and nothing else of the user.
func TestSignInDoesNotLeakHash(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	r := e.setup()
	b, _ := protojson.Marshal(r)
	if bytes.Contains(b, []byte("argon2")) {
		t.Error("the hash is in the response")
	}
}
