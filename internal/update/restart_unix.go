//go:build !windows

package update

import (
	"fmt"
	"os"
	"syscall"
)

// Restart replaces this process with binary, started with the same arguments
// and environment. It keeps its process ID, so what supervises it sees nothing.
// Close what has to be closed first: on success it does not return.
func Restart(binary string) error {
	err := syscall.Exec(binary, os.Args, os.Environ()) //nolint:gosec // The program, started again.
	return fmt.Errorf("restarting %s: %w", binary, err)
}
