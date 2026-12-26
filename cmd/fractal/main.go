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
)

// version is set with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage: fractal <command> [flags]

Commands:
  serve    run the server ("fractal serve -h" lists its flags)
  worker   run a remote transcode worker
  version  print the version
`

// Exit codes.
const (
	exitOK = iota
	exitError
	exitUsage
)

func main() {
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
		_, _ = fmt.Fprintln(stderr, "fractal worker: not implemented yet")
		return exitError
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

	options := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler = slog.NewTextHandler(stderr, options)
	if cfg.LogFormat == "json" {
		handler = slog.NewJSONHandler(stderr, options)
	}
	log := slog.New(handler)

	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	// Stop catching signals once one has arrived, so a second one kills the
	// process without waiting for shutdown.
	context.AfterFunc(ctx, stop)

	if err := serve(ctx, cfg, log, nil); err != nil {
		log.Error("server failed", "error", err)
		return exitError
	}
	return exitOK
}
