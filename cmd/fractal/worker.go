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
	"syscall"

	"github.com/ringmaster217/fractal/internal/config"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/worker"
)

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

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// A second signal kills the process without handing work back.
	context.AfterFunc(ctx, stop)

	transport, err := worker.NewHTTP(cfg.Server, cfg.Token, cfg.WorkDir, cfg.CacheSize)
	if err != nil {
		log.Error("worker failed", "error", err)
		return exitError
	}
	tools := worker.Tools{FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath, WhisperCLI: cfg.WhisperCLIPath, Fpcalc: cfg.FpcalcPath,
		ModelsDir: cfg.ModelsDir}
	h := handlers()
	capabilities := worker.Supports(worker.Detect(ctx, worker.DetectOptions{
		Tools: tools, Version: version, VAAPIDevice: cfg.VAAPIDevice,
	}), h)
	hostname, _ := os.Hostname()
	log.Info("worker started", "version", version, "server", cfg.Server, "work_dir", cfg.WorkDir,
		"video_encoders", capabilities.VideoEncoders, "whisper_models", capabilities.WhisperModels)
	err = worker.New(worker.Options{
		Transport: transport, Handlers: h, Tools: tools, Log: log,
		Registration: &fractalv1.RegisterWorkerRequest{
			DisplayName: cfg.Name, Hostname: hostname, MaxConcurrentTasks: int32(cfg.MaxTasks),
			Capabilities: capabilities, Takeover: cfg.Takeover,
		},
	}).Run(ctx)
	if err != nil {
		log.Error("worker failed", "error", err)
		return exitError
	}
	log.Info("worker stopped")
	return exitOK
}
