package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"

	"github.com/ringmaster217/fractal/internal/sysservice"
)

const serviceUsage = `Usage: fractal service <action> serve|worker [flags]

Runs the server or the worker as a service: of Windows, or of systemd on
Linux. Use an elevated (Administrator) prompt on Windows, and sudo on Linux.

Actions:
  install    install the service, with the flags of "fractal serve" or
             "fractal worker" for it to run with
  start      start it
  stop       stop it
  status     say whether it is installed and running
  uninstall  stop and remove it, keeping its data

On Linux, "install" also takes --user NAME, to run the service as an existing
user instead of one of its own.
`

var serviceActions = []string{"install", "start", "stop", "status", "uninstall"}

func runService(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		_, _ = io.WriteString(stdout, serviceUsage)
		return exitOK
	}
	var role sysservice.Role
	known := len(args) >= 2 && slices.Contains(serviceActions, args[0])
	if known {
		role, known = sysservice.RoleFor(args[1])
	}
	// Only install takes flags.
	if !known || (args[0] != "install" && len(args) > 2) {
		_, _ = io.WriteString(stderr, serviceUsage)
		return exitUsage
	}
	err := serviceAction(ctx, args[0], role, args[2:], stdout)
	if errors.Is(err, flag.ErrHelp) {
		_, _ = fmt.Fprintf(stdout, "%s\nThe flags are those of \"fractal %s -h\".\n", serviceUsage, role.Command)
		return exitOK
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "fractal service %s: %v\n", args[0], err)
		return exitError
	}
	return exitOK
}

func serviceAction(ctx context.Context, action string, role sysservice.Role, args []string, stdout io.Writer) error {
	switch action {
	case "install":
		return sysservice.Install(ctx, role, args, executable, stdout)
	case "uninstall":
		return sysservice.Uninstall(ctx, role, stdout)
	case "start":
		return sysservice.Start(ctx, role)
	case "stop":
		return sysservice.Stop(ctx, role)
	default:
		state, err := sysservice.Status(ctx, role)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(stdout, "%s: %s\n", role.Name, state)
		return nil
	}
}
