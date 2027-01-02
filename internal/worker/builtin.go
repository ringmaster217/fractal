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

	// What the machine can do, for each device it was asked about.
	found := map[string]*fractalv1.WorkerCapabilities{}
	capabilities := func(device string) *fractalv1.WorkerCapabilities {
		if found[device] == nil {
			detect := opts.Detect
			detect.Tools.Device = device
			detect.Log = log
			found[device] = Supports(Detect(ctx, detect), opts.Handlers)
		}
		return found[device]
	}
	var (
		stop    context.CancelFunc
		running sync.WaitGroup
		using   string // the device of the running worker
	)
	halt := func() {
		stop()
		running.Wait()
		stop = nil
	}
	defer func() {
		if stop != nil {
			halt()
		}
	}()
	for {
		current := opts.Settings.Current()
		config, device := current.GetWorkers(), current.GetTranscoding().GetHardwareAcceleration().GetDevice()
		// Another device is another machine to the worker.
		if stop != nil && (!config.GetEnableBuiltinWorker() || device != using) {
			halt()
		}
		if config.GetEnableBuiltinWorker() && stop == nil {
			run, cancel := context.WithCancel(ctx)
			stop, using = cancel, device
			maxTasks := config.GetBuiltinWorkerMaxTasks()
			running.Go(func() {
				host, _ := os.Hostname()
				tools := opts.Detect.Tools
				tools.Device = device
				engine := New(Options{
					Transport: &Local{Workers: opts.Workers},
					Registration: &fractalv1.RegisterWorkerRequest{
						Hostname: host, MaxConcurrentTasks: maxTasks, Capabilities: capabilities(device),
					},
					Handlers: opts.Handlers, Tools: tools, Log: log,
				})
				if err := engine.Run(run); err != nil {
					log.Error("the built-in worker stopped", "error", err)
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
	}
}
