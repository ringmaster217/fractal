// Command fractal is the Fractal media server and its remote worker.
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
	"github.com/ringmaster217/fractal/internal/update"
)

// version is set with -ldflags "-X main.version=...".
var version = "dev"

// executable is the program's own file, which updates replace. It is asked for
// at the start, while the name still means this program; "" leaves it unable to
// update itself.
var executable, _ = update.Executable()

// stopSignals are those that end the server or worker cleanly. A service keeps
// only the first: Windows tells services of everyone who signs out, which would
// arrive as SIGTERM.
var stopSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// restartProgram starts the program again, once an update has replaced it and it
// has shut down, and returns the exit code to end with. A service leaves the
// starting to the service manager.
var restartProgram = func(log *slog.Logger) int {
	if err := update.Restart(executable); err != nil {
		log.Error("restarting failed", "error", err)
		return exitError
	}
	return exitOK
}

const usage = `Usage: fractal <command> [flags]

Commands:
  serve    run the server ("fractal serve -h" lists its flags)
  worker   run a remote transcode worker
  service  install and control a Windows service ("fractal service -h")
  version  print the version
`

// Exit codes.
const (
	exitOK = iota
	exitError
	exitUsage
	exitRestart // of a service, to be started again
)

func main() {
	if code, ok := runAsService(); ok {
		os.Exit(code)
	}
	os.Exit(run(context.Background(), os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	var command string
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "serve":
		return runServe(ctx, args[1:], lookupEnv, stdout, stderr)
	case "worker":
		return runWorker(ctx, args[1:], lookupEnv, stdout, stderr)
	case "service":
		return runService(ctx, args[1:], stdout, stderr)
	case "version":
		_, _ = fmt.Fprintf(stdout, "fractal %s\n", version)
		return exitOK
	case "help", "-h", "--help":
		_, _ = io.WriteString(stdout, usage)
		return exitOK
	default:
		_, _ = io.WriteString(stderr, usage)
		return exitUsage
	}
}

func runServe(ctx context.Context, args []string, lookupEnv func(string) (string, bool), stdout, stderr io.Writer) int {
	cfg, err := config.Parse(args, lookupEnv, stdout)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fractal serve: %v\nRun \"fractal serve -h\" for usage.\n", err)
		return exitUsage
	}

	log := newLogger(stderr, cfg.LogLevel, cfg.LogFormat)

	ctx, stop := signal.NotifyContext(ctx, stopSignals...)
	defer stop()
	// Stop catching signals once one has arrived, so a second one kills the
	// process without waiting for shutdown.
	context.AfterFunc(ctx, stop)

	err = serve(ctx, cfg, log, nil)
	if errors.Is(err, errRestart) {
		stop()
		return restartProgram(log)
	}
	if err != nil {
		log.Error("server failed", "error", err)
		return exitError
	}
	return exitOK
}
