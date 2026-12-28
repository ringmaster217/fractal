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
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/config"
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
