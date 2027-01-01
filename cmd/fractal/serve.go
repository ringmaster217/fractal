package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ringmaster217/fractal/internal/api"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
	"github.com/ringmaster217/fractal/internal/config"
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
	"github.com/ringmaster217/fractal/internal/subtitles"
	"github.com/ringmaster217/fractal/internal/transcode"
	"github.com/ringmaster217/fractal/internal/transfer"
	"github.com/ringmaster217/fractal/internal/update"
	"github.com/ringmaster217/fractal/internal/webui"
	"github.com/ringmaster217/fractal/internal/worker"
)

// errRestart is what serve returns when a newer release has taken the
// program's place, and it has shut down to be started again.
var errRestart = errors.New("restarting to update")

// backupsKept is how many copies of the database from before an update are kept.
const backupsKept = 2

// shutdownGrace is how long requests in flight may take to finish on shutdown.
const shutdownGrace = 15 * time.Second

// serve runs the server until ctx is cancelled. If ready is not nil, it is
// called with the address once the server is listening.
func serve(ctx context.Context, cfg config.Config, log *slog.Logger, ready func(net.Addr)) error {
	if err := prepareDataDir(cfg.DataDir); err != nil {
		return fmt.Errorf("data directory %s: %w", cfg.DataDir, err)
	}
	db, err := store.Open(ctx, filepath.Join(cfg.DataDir, "fractal.db"))
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			log.Warn("closing database", "error", err)
		}
	}()
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return err
	}

	log.Info("server started",
		"version", version,
		"address", ln.Addr().String(),
		"data_dir", cfg.DataDir,
		"browse_roots", cfg.BrowseRoots,
		"cors_origins", cfg.CORSOrigins,
		"trusted_proxies", cfg.TrustedProxies,
		"web_ui", webui.Built(),
	)
	logTools(log, cfg)

	// The operations are recovered once the database is migrated, and the
	// server is not ready until then.
	rd := api.NewReadiness(db, log)
	opsStarted := rd.Starting("operations")
	ops := operation.New(db, operation.Options{Log: log})
	// The settings are created on the first start, with the seeded profiles.
	settingsStarted := rd.Starting("settings")
	// The hub checks credentials with the auth service, which is made below, as
	// its settings come from the service that tells the hub of their changes.
	var authSvc *auth.Service
	hub := events.New(events.Options{
		Log:                   log,
		MaxConnections:        cfg.EventConnections,
		MaxConnectionsPerUser: cfg.EventConnectionsPerUser,
		Revalidate: func(ctx context.Context, p *auth.Principal) (*auth.Principal, error) {
			return authSvc.Revalidate(ctx, p)
		},
	})
	cfgSvc := settings.New(db, settings.Options{
		Log: log, Seed: transcode.SeedProfiles, Check: checkSettings, Events: hub,
	})
	authSvc = auth.New(db, auth.Options{Log: log, Settings: cfgSvc.AuthSettings})
	authSvc.OnChange(hub.PrincipalChanged)
	cfgSvc.OnChange(func(c settings.Change) {
		if c.Touches("auth.allow_api_keys") {
			hub.PrincipalChanged("")
		}
	})
	profiles := transcode.NewProfiles(db, transcode.ProfileOptions{Settings: cfgSvc})
	var locations *storage.Service
	var library *catalog.Service
	fsys := fsaccess.New(fsaccess.Options{
		Roots:              cfg.BrowseRoots,
		LibraryDirectories: func(ctx context.Context) ([]string, error) { return library.Directories(ctx) },
		StorageLocations:   func(ctx context.Context) ([]fsaccess.StoragePath, error) { return locations.Paths(ctx) },
	})
	locations = storage.New(db, storage.Options{Settings: cfgSvc, FS: fsys, Log: log, Events: hub, Usage: transcode.Usage})
	rd.Register(locations.Checks)
	pictures := images.New(db, images.Options{DataDir: cfg.DataDir, Settings: cfgSvc, Events: hub, Log: log})
	rd.Register(pictures.Checks)
	library = catalog.New(db, catalog.Options{
		Images: pictures,
		FS:     fsys, Settings: cfgSvc, Operations: ops, Events: hub, FFprobe: cfg.FFprobePath, Log: log,
		TMDB: &tmdb.Client{BaseURL: cfg.TMDBURL, ImageURL: cfg.TMDBImageURL},
	})
	cfgSvc.OnChange(library.SettingsChanged)
	found := markers.New(db, markers.Options{Settings: cfgSvc, Changed: library.ItemsChanged, Log: log})
	library.OnScanned(found.Scanned)
	library.OnFileChanged(found.ItemsFileChanged)
	jobs := transcode.NewJobs(db, transcode.JobOptions{
		Markers:  found,
		Settings: cfgSvc, Locations: locations, DataDir: cfg.DataDir, Events: hub, ItemsChanged: library.ItemsChanged, Log: log,
	})
	library.OnDeleting(jobs.ItemsDeleting)
	library.OnMissing(jobs.ItemsMissing)
	library.OnFileChanged(jobs.ItemsFileChanged)
	library.OnScanned(jobs.Scanned)
	profiles.OnChange(jobs.ProfileChanged)
	cfgSvc.OnChange(jobs.SettingsChanged)
	workers := transcode.NewWorkers(jobs)
	authSvc.RegisterVerifier(transcode.WorkerTokenPrefix, workers.Authenticate)
	playback := delivery.New(db, delivery.Options{
		Settings: cfgSvc, Auth: authSvc, Events: hub, Log: log, Locations: locations, FS: fsys,
	})
	authSvc.RegisterVerifier(delivery.TokenPrefix, playback.Authenticate)
	authSvc.OnChange(playback.AccessChanged)
	cfgSvc.OnChange(func(c settings.Change) {
		if c.Touches("auth.allow_api_keys") {
			playback.AccessChanged("")
		}
	})
	library.OnDeleting(playback.ItemsDeleting)
	subs := subtitles.New(db, subtitles.Options{
		DataDir: cfg.DataDir, FS: fsys, Settings: cfgSvc, Operations: ops, Changed: library.ItemsChanged,
		FFmpeg: cfg.FFmpegPath, Log: log,
		Transcript: func(ctx context.Context, id string, movie bool) (*fractalv1.TranscriptContent, error) {
			content, _, err := playback.Transcript(ctx, id, movie)
			return content, err
		},
	})
	library.OnDeleting(subs.ItemsDeleting)
	library.OnScanned(subs.Scanned)
	playback.AddSets(subs.ManifestSets)
	jobs.OnTranscribed(subs.Transcribed)
	finder := search.New(search.Options{DB: db, Catalog: library, Settings: cfgSvc, Log: log})

	archives := transfer.New(db, transfer.Options{
		DataDir: cfg.DataDir, FS: fsys, Operations: ops, Settings: cfgSvc, Auth: authSvc, Library: library, Locations: locations,
		Profiles: profiles, Workers: workers, Subtitles: subs, Log: log,
	})

	updates := update.New(update.Options{
		Version:  version,
		Binary:   executable,
		Releases: &update.Releases{URL: cfg.UpdateURL, UserAgent: "fractal/" + version},
		Automatic: func() bool {
			return cfg.AutoUpdate && cfgSvc.Current().GetUpdates().GetInstallAutomatically()
		},
		Interval: func() time.Duration {
			return cfgSvc.Current().GetUpdates().GetCheckInterval().AsDuration()
		},
		// Transcodes of the built-in worker go back to the queue, and remote
		// workers carry on through a restart, so neither is waited for.
		Idle: func(ctx context.Context) (bool, error) {
			watching, err := playback.ActiveCount(ctx)
			return err == nil && watching == 0 && ops.Active() == 0, err
		},
		// Migrations only go forward: this is the way back.
		Prepare: func(ctx context.Context, _ string) error {
			return backupDatabase(ctx, db, cfg.DataDir, log)
		},
		Log: log,
	})
	cfgSvc.OnChange(func(c settings.Change) {
		if c.Touches("updates") {
			updates.Changed()
		}
	})

	// No read or write timeout: media uploads and downloads can take a long
	// time.
	srv := &http.Server{
		Handler: api.NewHandler(api.Options{
			Log:            log,
			CORSOrigins:    cfg.CORSOrigins,
			TrustedProxies: cfg.TrustedProxies,
			UI:             webui.Handler(),
			Readiness:      rd,
			DB:             db,
			Auth:           authSvc,
			Events:         hub,
			Catalog:        library,
			Images:         pictures,
			Subtitles:      subs,
			Markers:        found,
			Search:         finder,
			Operations:     ops,
			Settings:       cfgSvc,
			Profiles:       profiles,
			Jobs:           jobs,
			Workers:        workers,
			Playback:       playback,
			Storage:        locations,
			Transfer:       archives,
			Filesystem:     fsys,
			Updates:        updates,
			Version:        version,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	// The server's own shutdown does not wait for WebSockets.
	var tracking atomic.Bool // whether playback sessions can be
	shutdownHub := func() {
		ctx, stop := context.WithTimeout(context.Background(), shutdownGrace)
		defer stop()
		// First, so that players are told why their streams stop.
		if tracking.Load() {
			if err := playback.Shutdown(ctx); err != nil {
				log.Warn("ending playback sessions", "error", err)
			}
		}
		hub.Shutdown(ctx)
	}
	srv.RegisterOnShutdown(shutdownHub)
	srv.RegisterOnShutdown(workers.Stop)
	if ready != nil {
		ready(ln.Addr())
	}

	// The server listens while it migrates, so that probes see a 503 rather
	// than a refused connection. A failed migration shuts it down.
	ctx, cancelCause := context.WithCancelCause(ctx)
	cancel := func() { cancelCause(nil) }
	defer cancel()
	var migrateErr error
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := db.Migrate(ctx); err != nil {
			if ctx.Err() == nil {
				migrateErr = fmt.Errorf("migrating database: %w", err)
				cancel()
			}
			return
		}
		err := cfgSvc.Open(ctx)
		if err == nil {
			// Before the settings count as started, so that /v1 waits for the
			// first probe of every storage location.
			err = locations.Open(ctx)
		}
		settingsStarted(err)
		if err != nil {
			if ctx.Err() == nil {
				migrateErr = fmt.Errorf("opening settings and storage: %w", err)
				cancel()
			}
			return
		}
		err = ops.Open(ctx)
		if err == nil {
			err = library.Open(ctx)
		}
		if err == nil {
			err = archives.Open(ctx)
		}
		opsStarted(err)
		if err != nil && ctx.Err() == nil {
			migrateErr = fmt.Errorf("recovering operations: %w", err)
			cancel()
		}
		if err == nil {
			tracking.Store(true)
			wg.Go(func() { playback.Run(ctx) })
			wg.Go(func() { library.RunMetadata(ctx) })
			wg.Go(func() { library.RunAutomation(ctx, catalog.Automation{}) })
			wg.Go(func() { finder.Run(ctx) })
			wg.Go(func() { archives.Run(ctx) })
			wg.Go(func() { workers.Run(ctx) })
			wg.Go(func() {
				if updates.Run(ctx) {
					cancelCause(errRestart)
				}
			})
			var downloads *worker.Downloader
			if cfg.DownloadModels {
				downloads = worker.NewDownloader()
			}
			wg.Go(func() {
				worker.RunBuiltin(ctx, worker.BuiltinOptions{
					Workers: workers, Settings: cfgSvc, Handlers: handlers(), Log: log.With("worker", "built-in"),
					Detect: worker.DetectOptions{
						Tools: worker.Tools{
							FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath, WhisperCLI: cfg.WhisperCLIPath, Fpcalc: cfg.FpcalcPath,
							ModelsDir: cfg.ModelsDir, Downloads: downloads,
						},
						Version: version,
					},
				})
			})
		}
	})
	err = serveUntil(ctx, srv, ln, shutdownGrace, log)
	cancel()
	wg.Wait()
	shutdownHub()
	locations.Close()
	pictures.Close()
	// The requests are over: stop the operations that are left, and record them,
	// before the database closes.
	closeCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer stop()
	if err := ops.Close(closeCtx); err != nil {
		log.Warn("stopping operations", "error", err)
	}
	if errors.Is(context.Cause(ctx), errRestart) && migrateErr == nil && err == nil {
		return errRestart
	}
	return errors.Join(migrateErr, err)
}

// backupDatabase copies the database into <dataDir>/backups, named for the
// version that wrote it, and removes all but the newest copies.
func backupDatabase(ctx context.Context, db *store.DB, dataDir string, log *slog.Logger) error {
	dir := filepath.Join(dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The time first, so that the names sort by age.
	path := filepath.Join(dir, fmt.Sprintf("fractal-%s-%s.db", time.Now().UTC().Format("20060102T150405.000"), version))
	if err := db.Backup(ctx, path); err != nil {
		return fmt.Errorf("backing up the database: %w", err)
	}
	log.Info("database backed up", "path", path)
	copies, err := filepath.Glob(filepath.Join(dir, "fractal-*.db"))
	if err != nil {
		return err
	}
	slices.Sort(copies)
	for _, old := range copies[:max(len(copies)-backupsKept, 0)] {
		if err := os.Remove(old); err != nil {
			log.Warn("removing an old backup", "error", err)
		}
	}
	return nil
}

// checkSettings validates what the settings refer to in other tables.
func checkSettings(ctx context.Context, q store.Querier, s *fractalv1.Settings) error {
	if err := transcode.CheckDefaultProfiles(ctx, q, s); err != nil {
		return err
	}
	return storage.CheckDefaultLocation(ctx, q, s)
}

// prepareDataDir creates dir if needed and checks that it can be written to.
func prepareDataDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return err
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// logTools reports where the external media tools are. A missing tool is not an
// error: only the features that need it are unavailable.
func logTools(log *slog.Logger, cfg config.Config) {
	for _, tool := range []struct{ name, program string }{
		{"ffmpeg", cfg.FFmpegPath},
		{"ffprobe", cfg.FFprobePath},
		{"whisper-cli", cfg.WhisperCLIPath},
		{"fpcalc", cfg.FpcalcPath},
	} {
		path, err := exec.LookPath(tool.program)
		if err != nil {
			log.Info("media tool not found", "tool", tool.name, "program", tool.program)
			continue
		}
		log.Info("media tool found", "tool", tool.name, "path", path)
	}
}

// serveUntil serves on ln until ctx is cancelled, then shuts down, giving
// requests in flight up to grace to finish.
func serveUntil(ctx context.Context, srv *http.Server, ln net.Listener, grace time.Duration, log *slog.Logger) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("closing connections still in use", "error", err)
		if err := srv.Close(); err != nil {
			log.Warn("closing server", "error", err)
		}
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}
