package worker

import (
	"context"
	"log/slog"
	"os"
	"sync"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// DefaultHandlers are the kinds of task this program can run.
func DefaultHandlers() Handlers { return Handlers{} }

// BuiltinOptions configures RunBuiltin.
type BuiltinOptions struct {
	Workers  *transcode.Workers // required
	Settings *settings.Service  // required
	Handlers Handlers
	Detect   DetectOptions
	Log      *slog.Logger // nil discards
}

// RunBuiltin runs the server's own worker while the settings have it on, until
// ctx ends. Call it once the settings are open.
func RunBuiltin(ctx context.Context, opts BuiltinOptions) {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	changed := make(chan struct{}, 1)
	defer opts.Settings.OnChange(func(settings.Change) {
		select {
		case changed <- struct{}{}:
		default:
		}
	})()

	capabilities := sync.OnceValue(func() *fractalv1.WorkerCapabilities {
		return Supports(Detect(ctx, opts.Detect), opts.Handlers)
	})
	var (
		stop    context.CancelFunc
		running sync.WaitGroup
	)
	defer func() {
		if stop != nil {
			stop()
		}
		running.Wait()
	}()
	for {
		config := opts.Settings.Current().GetWorkers()
		switch {
		case config.GetEnableBuiltinWorker() && stop == nil:
			run, cancel := context.WithCancel(ctx)
			stop = cancel
			maxTasks := config.GetBuiltinWorkerMaxTasks()
			running.Go(func() {
				host, _ := os.Hostname()
				engine := New(Options{
					Transport: &Local{Workers: opts.Workers},
					Registration: &fractalv1.RegisterWorkerRequest{
						Hostname: host, MaxConcurrentTasks: maxTasks, Capabilities: capabilities(),
					},
					Handlers: opts.Handlers, Tools: opts.Detect.Tools, Log: log,
				})
				if err := engine.Run(run); err != nil {
					log.Error("the built-in worker stopped", "error", err)
				}
			})
		case !config.GetEnableBuiltinWorker() && stop != nil:
			stop()
			running.Wait()
			stop = nil
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}
