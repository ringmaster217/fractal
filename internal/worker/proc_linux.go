package worker

import (
	"os/exec"
	"syscall"
)

// isolate gives a subprocess its own process group, so that a signal meant for
// the worker is not also given to it, and ties its life to the worker's.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
}
