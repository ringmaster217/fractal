package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

var discard = slog.New(slog.DiscardHandler)

// wait fails the test rather than letting it hang.
func wait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
		panic("unreachable")
	}
}

func get(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	// A connection per request, so shutdown has no idle ones to wait for.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	return string(body), err
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func TestServe(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: filepath.Join(t.TempDir(), "data")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, discard, func(a net.Addr) { addr <- a }) }()

	var url string
	select {
	case a := <-addr:
		url = "http://" + a.String()
	case err := <-done:
		t.Fatalf("serve: %v", err)
	}
	if body, err := get(t.Context(), url+"/healthz"); err != nil || body != "ok" {
		t.Errorf("GET /healthz = %q, %v", body, err)
	}
	waitReady(t, url)

	// The server's own routes are wired in.
	body, err := get(t.Context(), url+"/v1/serverInfo")
	var info struct {
		SetupRequired bool
		APIVersion    string
		ServerID      string
		Version       string
	}
	if err != nil || json.Unmarshal([]byte(body), &info) != nil || !info.SetupRequired || info.APIVersion != "v1" || info.ServerID == "" {
		t.Errorf("GET /v1/serverInfo = %q, %v", body, err)
	}

	// The settings exist from the first start, and their routes are wired in.
	token := setupOwner(t, url)
	body, err = send(t, "GET", url+"/v1/settings", token, "")
	var st struct {
		ServerName    string
		TmdbAPIKeySet bool
		Transcoding   struct{ DefaultProfileIds, DefaultAudioProfileIds []string }
	}
	if err != nil || json.Unmarshal([]byte(body), &st) != nil || st.ServerName != "Home" || st.TmdbAPIKeySet ||
		!slices.Equal(st.Transcoding.DefaultProfileIds, []string{
			"2160p-h264", "1080p-h264", "720p-h264", "480p-h264",
			"2160p-hevc", "1080p-hevc", "720p-hevc", "480p-hevc",
			"2160p-hevc-hdr", "1080p-hevc-hdr", "720p-hevc-hdr", "480p-hevc-hdr",
			"2160p-av1-hdr", "1080p-av1-hdr", "720p-av1-hdr", "480p-av1-hdr",
		}) ||
		!slices.Equal(st.Transcoding.DefaultAudioProfileIds, []string{"aac-stereo", "aac-surround"}) {
		t.Errorf("GET /v1/settings = %q, %v", body, err)
	}

	cancel()
	if err := wait(t, done); err != nil {
		t.Errorf("serve: %v", err)
	}
	entries, err := os.ReadDir(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "fractal.db" {
		t.Errorf("data directory holds %v, want fractal.db alone", entries)
	}
}

// setupOwner makes the first user and returns their access token.
func setupOwner(t *testing.T, url string) string {
	t.Helper()
	body, err := send(t, "POST", url+"/v1/auth:setup", "", `{"username":"aaron","password":"correct horse","serverName":"Home"}`)
	var out struct{ AccessToken string }
	if err != nil || json.Unmarshal([]byte(body), &out) != nil || out.AccessToken == "" {
		t.Fatalf("POST /v1/auth:setup = %q, %v", body, err)
	}
	return out.AccessToken
}

// A seeded profile that was deleted is not made again by a restart, and the
// defaults stay as the settings left them.
func TestServeSeededProfileNotRecreated(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: filepath.Join(t.TempDir(), "data")}

	url, stop := startServer(t, cfg)
	waitReady(t, url)
	token := setupOwner(t, url)
	if body, err := send(t, "DELETE", url+"/v1/transcodeProfiles/480p-h264", token, ""); err != nil {
		t.Fatalf("DELETE = %q, %v", body, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	url, stop = startServer(t, cfg)
	waitReady(t, url)
	// The tokens of the first run are still good: the signing key is stored.
	body, err := send(t, "GET", url+"/v1/transcodeProfiles/480p-h264", token, "")
	if err != nil || !strings.Contains(body, "NOT_FOUND") {
		t.Errorf("GET 480p-h264 = %q, %v", body, err)
	}
	body, err = send(t, "GET", url+"/v1/settings", token, "")
	if err != nil || strings.Contains(body, "480p-h264") || !strings.Contains(body, "720p-h264") {
		t.Errorf("GET /v1/settings = %q, %v", body, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// A storage location is probed again on each start, and /readyz lists it: an
// unmounted drive makes the server unready while /v1 keeps working.
func TestServeStorageLocations(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: filepath.Join(t.TempDir(), "data"), BrowseRoots: []string{root}}

	url, stop := startServer(t, cfg)
	waitReady(t, url)
	token := setupOwner(t, url)
	body, err := send(t, "POST", url+"/v1/storageLocations?id=disk", token, `{"path":"`+root+`","enabled":true}`)
	if err != nil || !strings.Contains(body, `"state":"OK"`) {
		t.Fatalf("POST = %q, %v", body, err)
	}
	body, err = send(t, "GET", url+"/v1/filesystem:listRoots", token, "")
	if err != nil || !strings.Contains(body, root) {
		t.Errorf("listRoots = %q, %v", body, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	url, stop = startServer(t, cfg)
	waitReady(t, url)
	body, err = get(t.Context(), url+"/readyz")
	if err != nil || !strings.Contains(body, `"storage:disk"`) {
		t.Errorf("GET /readyz = %q, %v", body, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(filepath.Join(root, ".fractal-storage")); err != nil {
		t.Fatal(err)
	}
	url, stop = startServer(t, cfg)
	// /v1 answers 503 until the first probe is over.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		body, err = send(t, "GET", url+"/v1/storageLocations/disk", token, "")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(body, `"state":"UNREACHABLE"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET disk = %q", body)
		}
	}
	res, err := send(t, "GET", url+"/readyz", "", "")
	var report struct {
		Ready  bool
		Checks []struct{ Name, Status string }
	}
	if err != nil || json.Unmarshal([]byte(res), &report) != nil || report.Ready ||
		!slices.Contains(report.Checks, struct{ Name, Status string }{"storage:disk", "FAILED"}) || strings.Contains(res, root) {
		t.Errorf("GET /readyz = %q, %v", res, err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// startServer runs serve on cfg until the test ends or stop is called. It returns
// the server's URL and a stop function that waits for serve to return.
func startServer(t *testing.T, cfg config.Config) (url string, stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	addr := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, discard, func(a net.Addr) { addr <- a }) }()
	select {
	case a := <-addr:
		url = "http://" + a.String()
	case err := <-done:
		t.Fatalf("serve: %v", err)
	}
	return url, func() error {
		cancel()
		return wait(t, done)
	}
}

// send makes a request with an optional bearer token and body.
func send(t *testing.T, method, url, token, body string) (string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	out, err := io.ReadAll(res.Body)
	return string(out), err
}

// An operation that a stop left unfinished is failed by the next start, before
// the server answers requests: nothing resumes it.
func TestServeFailsInterruptedOperations(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: filepath.Join(t.TempDir(), "data")}

	url, stop := startServer(t, cfg)
	waitReady(t, url)
	body, err := send(t, "POST", url+"/v1/auth:setup", "",
		`{"username":"aaron","password":"correct horse","serverName":"Home","deviceName":"Laptop"}`)
	var signedIn struct {
		AccessToken string
		User        struct{ ID string }
	}
	if err != nil || json.Unmarshal([]byte(body), &signedIn) != nil || signedIn.AccessToken == "" {
		t.Fatalf("setup: %q, %v", body, err)
	}
	if err := stop(); err != nil {
		t.Fatalf("serve: %v", err)
	}

	// What a crash leaves: an unfinished row, owned by that user.
	db, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, "fractal.db"))
	if err != nil {
		t.Fatal(err)
	}
	md, err := anypb.New(&fractalv1.ScanLibraryMetadata{LibraryId: "movies", FilesDiscovered: 1204, FilesProcessed: 377})
	if err != nil {
		t.Fatal(err)
	}
	blob, err := proto.Marshal(md)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(),
			"INSERT INTO operations (id, user_id, metadata, create_time, update_time) VALUES ('op_crashed', ?, ?, 1, 1)",
			signedIn.User.ID, blob)
		return err
	})
	if err := errors.Join(err, db.Close()); err != nil {
		t.Fatal(err)
	}

	url, stop = startServer(t, cfg)
	waitReady(t, url)
	body, err = send(t, "GET", url+"/v1/operations/op_crashed", signedIn.AccessToken, "")
	if err != nil {
		t.Fatal(err)
	}
	var op struct {
		Done  bool
		Error struct {
			Code    int
			Message string
		}
		Metadata map[string]any
	}
	if err := json.Unmarshal([]byte(body), &op); err != nil {
		t.Fatalf("%q: %v", body, err)
	}
	if !op.Done || op.Error.Code != 10 || op.Error.Message != "The server restarted before the operation finished. Start it again." ||
		op.Metadata["filesProcessed"] != float64(377) {
		t.Errorf("operation %s", body)
	}
	ready, err := get(t.Context(), url+"/readyz")
	var report struct {
		Checks []struct{ Name, Status string }
	}
	if err != nil || json.Unmarshal([]byte(ready), &report) != nil {
		t.Fatalf("GET /readyz = %q, %v", ready, err)
	}
	if !slices.Contains(report.Checks, struct{ Name, Status string }{"operations", "OK"}) {
		t.Errorf("GET /readyz = %s, want an operations check that is OK", ready)
	}
	if err := stop(); err != nil {
		t.Errorf("serve: %v", err)
	}
}

// waitReady polls /readyz until the database is migrated.
func waitReady(t *testing.T, url string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		body, err := get(t.Context(), url+"/readyz")
		if err != nil {
			t.Fatalf("GET /readyz: %v", err)
		}
		var report struct{ Ready bool }
		if err := json.Unmarshal([]byte(body), &report); err != nil {
			t.Fatalf("GET /readyz = %q: %v", body, err)
		}
		if report.Ready {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("not ready: %s", body)
		}
	}
}

// A migration that fails stops the server with an error.
func TestServeNewerDatabase(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: t.TempDir()}
	db, err := store.Open(t.Context(), filepath.Join(cfg.DataDir, "fractal.db"))
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(db.Migrate(t.Context()), db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO goose_db_version (version_id, is_applied) VALUES (9999, 1)")
		return err
	}), db.Close())
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() { done <- serve(t.Context(), cfg, discard, nil) }()
	err = wait(t, done)
	if err == nil || !strings.Contains(err.Error(), "newer version") {
		t.Errorf("serve = %v", err)
	}
}

func TestServeBadDatabase(t *testing.T) {
	cfg := config.Config{Listen: "127.0.0.1:0", DataDir: t.TempDir()}
	if err := os.Mkdir(filepath.Join(cfg.DataDir, "fractal.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := serve(t.Context(), cfg, discard, nil)
	if err == nil || !strings.Contains(err.Error(), "opening database") {
		t.Errorf("serve = %v", err)
	}
}

func TestServeAddressInUse(t *testing.T) {
	cfg := config.Config{Listen: listen(t).Addr().String(), DataDir: t.TempDir()}
	if err := serve(t.Context(), cfg, discard, nil); err == nil {
		t.Error("serve succeeded on an address in use")
	}
}

func TestServeUntilWaitsForRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "finished")
	})}
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- serveUntil(ctx, srv, ln, time.Minute, discard) }()
	body := make(chan string, 1)
	go func() {
		s, err := get(t.Context(), "http://"+ln.Addr().String())
		if err != nil {
			s = err.Error()
		}
		body <- s
	}()

	wait(t, started)
	cancel()
	select {
	case err := <-done:
		t.Fatalf("serveUntil returned during a request: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	if got := wait(t, body); got != "finished" {
		t.Errorf("response = %q", got)
	}
	if err := wait(t, done); err != nil {
		t.Errorf("serveUntil: %v", err)
	}
}

func TestServeUntilGivesUpAfterGrace(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	srv := &http.Server{Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-release
	})}
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- serveUntil(ctx, srv, ln, 10*time.Millisecond, discard) }()
	failed := make(chan error, 1)
	go func() {
		_, err := get(t.Context(), "http://"+ln.Addr().String())
		failed <- err
	}()

	wait(t, started)
	cancel()
	if err := wait(t, done); err != nil {
		t.Errorf("serveUntil: %v", err)
	}
	if err := wait(t, failed); err == nil {
		t.Error("the stuck request was not cut off")
	}
}
