// Command fractal runs the Fractal media server.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ringmaster217/fractal/server/internal/api"
	"github.com/ringmaster217/fractal/server/internal/database"
	"github.com/ringmaster217/fractal/server/internal/server"
)

// Set at build time with -ldflags "-X main.version=... -X main.commit=...".
var (
	version = "dev"
	commit  = ""
)

func main() {
	addr := flag.String("addr", ":8001", "HTTP listen address")
	mediaDir := flag.String("media-dir", "./data/media", "directory holding pre-transcoded media")
	dbPath := flag.String("db", "./data/fractal.db", "SQLite database file path")
	flag.Parse()

	if err := run(*addr, *mediaDir, *dbPath); err != nil {
		slog.Error("fractal exited with error", "err", err)
		os.Exit(1)
	}
}

func run(addr, mediaDir, dbPath string) (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := database.Open(ctx, dbPath)
	if err != nil {
		return err
	}
	// Deferred calls run in reverse order, and every return below happens
	// after the HTTP server has stopped (or never started).
	defer func() {
		err = errors.Join(err, db.Close())
	}()

	handler, err := server.New(ctx, server.Config{
		MediaDir: mediaDir,
		Build:    api.BuildInfo{Version: version, Commit: commit},
		DB:       db,
	})
	if err != nil {
		return err
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("fractal listening", "addr", addr, "version", version)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		slog.Info("shutting down")
		return srv.Shutdown(shutdownCtx)
	}
}
