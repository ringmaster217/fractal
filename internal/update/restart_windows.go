package update

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const (
	// restartCode is the exit code of a supervised program that wants to be
	// started again.
	restartCode = 75
	// supervisedEnv is set for a program that another one started again.
	supervisedEnv = "FRACTAL_SUPERVISED"
)

// Restart starts binary again with the same arguments. Windows cannot replace a
// process, so the first one stays as the supervisor: it runs the new program,
// and each program after it asks to be restarted by exiting with restartCode.
// Close what has to be closed first: on success it does not return.
func Restart(binary string) error {
	if os.Getenv(supervisedEnv) != "" {
		os.Exit(restartCode)
	}
	// Ctrl+C reaches the whole console: the program under supervision stops
	// itself, and this one waits for it.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
	for {
		cmd := exec.Command(binary, os.Args[1:]...) //nolint:gosec // The program, started again.
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		cmd.Env = append(os.Environ(), supervisedEnv+"=1")
		err := cmd.Run()
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit):
			if exit.ExitCode() != restartCode {
				os.Exit(exit.ExitCode())
			}
		case err != nil:
			return fmt.Errorf("restarting %s: %w", binary, err)
		default:
			os.Exit(0)
		}
	}
}
