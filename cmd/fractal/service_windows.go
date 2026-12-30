package main

import (
	"context"
	"io"
	"log/slog"
	"os"

	"github.com/ringmaster217/fractal/internal/sysservice"
)

// runAsService runs the program as a service, if the service manager started
// it, and reports whether it did.
func runAsService() (int, bool) {
	if !sysservice.IsService() {
		return 0, false
	}
	stopSignals = []os.Signal{os.Interrupt}
	restartProgram = func(log *slog.Logger) int {
		log.Info("stopping, for the service manager to start the new version")
		return exitRestart
	}
	args := os.Args[1:]
	return sysservice.Host(args, func(ctx context.Context, out io.Writer) int {
		return run(ctx, args, os.LookupEnv, out, out)
	}), true
}
