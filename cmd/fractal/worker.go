package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/update"
	"github.com/ringmaster217/fractal/internal/worker"
)

// updateInterval is how often a worker asks its server what version it runs. A
// test shortens it with -ldflags.
var updateInterval = "5m"

// handlers are the kinds of task the workers of this program run. Tests
// replace them.
var handlers = worker.DefaultHandlers

func newLogger(w io.Writer, level slog.Level, format string) *slog.Logger {
	options := &slog.HandlerOptions{Level: level}
	if format == "json" {
		return slog.New(slog.NewJSONHandler(w, options))
	}
	return slog.New(slog.NewTextHandler(w, options))
}

func runWorker(ctx context.Context, args []string, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	cfg, err := config.ParseWorker(args, lookupEnv, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fractal worker: %v\nRun \"fractal worker -h\" for usage.\n", err)
		return exitUsage
	}
	log := newLogger(stderr, cfg.LogLevel, cfg.LogFormat)

	ctx, stop := signal.NotifyContext(ctx, stopSignals...)
	defer stop()
	// A second signal kills the process without handing work back.
	context.AfterFunc(ctx, stop)

	every, err := time.ParseDuration(updateInterval)
	if err != nil {
		log.Error("worker failed", "error", err)
		return exitError
	}
	restart := func() int {
		stop()
		return restartProgram(log)
	}
	updates := update.New(update.Options{
		Version:  version,
		Binary:   executable,
		Releases: &update.Releases{URL: cfg.UpdateURL, UserAgent: "fractal/" + version},
		Target:   func(ctx context.Context) (string, error) { return worker.ServerVersion(ctx, cfg.Server) },
		// The server's release, even an older one.
		Match:     true,
		Automatic: func() bool { return cfg.AutoUpdate },
		Interval:  func() time.Duration { return every },
		Log:       log,
	})
	// Before registering, as a server of another version may refuse this one.
	if updates.Once(ctx) {
		return restart()
	}

	transport, err := worker.NewHTTP(cfg.Server, cfg.Token, cfg.WorkDir, cfg.CacheSize)
	if err != nil {
		log.Error("worker failed", "error", err)
		return exitError
	}
	tools := worker.Tools{FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath, WhisperCLI: cfg.WhisperCLIPath, Fpcalc: cfg.FpcalcPath,
		ModelsDir: cfg.ModelsDir, Device: cfg.VAAPIDevice}
	if cfg.DownloadModels {
		tools.Downloads = worker.NewDownloader()
	}
	h := handlers()
	capabilities := worker.Supports(worker.Detect(ctx, worker.DetectOptions{
		Tools: tools, Version: version,
	}), h)
	hostname, _ := os.Hostname()
	log.Info("worker started", "version", version, "server", cfg.Server, "work_dir", cfg.WorkDir,
		"video_encoders", capabilities.VideoEncoders, "whisper_models", capabilities.WhisperModels)
	engine := worker.New(worker.Options{
		Transport: transport, Handlers: h, Tools: tools, Log: log,
		Registration: &fractalv1.RegisterWorkerRequest{
			DisplayName: cfg.Name, Hostname: hostname, MaxConcurrentTasks: int32(cfg.MaxTasks),
			Capabilities: capabilities, Takeover: cfg.Takeover,
		},
	})
	checking, stopChecking := context.WithCancel(ctx)
	var updated atomic.Bool
	var checks sync.WaitGroup
	checks.Go(func() {
		if updates.Run(checking) {
			updated.Store(true)
			engine.Finish() // once the tasks in hand are done
		}
	})
	err = engine.Run(ctx)
	stopChecking()
	checks.Wait()
	// A signal to stop wins over an update.
	if ctx.Err() == nil && (updated.Load() || (err != nil && updates.Once(ctx))) {
		return restart()
	}
	if err != nil {
		log.Error("worker failed", "error", err)
		return exitError
	}
	log.Info("worker stopped")
	return exitOK
}
