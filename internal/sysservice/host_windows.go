package sysservice

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

// logSize is how large a service's log grows before it is moved aside.
const logSize = 10 << 20

// IsService reports whether the service control manager started the program.
func IsService() bool {
	is, err := svc.IsWindowsService()
	return err == nil && is
}

// Host runs the program as the service it was started as. args is the command
// line after the program. run does the work until its context ends, logging to
// out, and returns the program's exit code. A code other than 0 that was not
// asked for counts as a failure, after which the service is started again.
func Host(args []string, run func(ctx context.Context, out io.Writer) int) int {
	role := Server
	var flags Flags
	if len(args) > 0 {
		if r, ok := RoleFor(args[0]); ok {
			role = r
			flags, _ = ParseFlags(args[1:])
		}
	}
	dir, _ := flags.Get(role.DirFlag)
	if dir == "" {
		if data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0); err == nil {
			dir = filepath.Join(data, role.Name)
		}
	}

	// A service has no console: what is not in a file is lost.
	out := io.Discard
	if log, err := OpenLog(filepath.Join(dir, "logs", role.Name+".log"), logSize); err == nil {
		defer func() { _ = log.Close() }()
		out = log
	}
	// Panics have a file of their own, as an open log cannot be moved aside.
	crash := filepath.Join(dir, "logs", role.Name+"-crash.log")
	if f, err := os.OpenFile(crash, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600); err == nil {
		_ = debug.SetCrashOutput(f, debug.CrashOptions{}) // keeps a handle of its own
		_ = f.Close()
	}
	if err := killChildrenOnExit(); err != nil {
		_, _ = io.WriteString(out, "the programs it starts may outlive the service: "+err.Error()+"\n")
	}

	h := &handler{run: func(ctx context.Context) int { return run(ctx, out) }}
	if err := svc.Run(role.Name, h); err != nil {
		_, _ = io.WriteString(out, "running as a service: "+err.Error()+"\n")
		return 1
	}
	return h.code
}

// killChildrenOnExit puts this process in a job object, which the programs it
// starts join, so that no ffmpeg is left behind when it ends.
func killChildrenOnExit() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return err
	}
	// The handle is left open: it closes, and the job with it, when this
	// process ends.
	return windows.AssignProcessToJobObject(job, windows.CurrentProcess())
}

type handler struct {
	run  func(context.Context) int
	code int // what run returned
}

// Execute implements svc.Handler.
func (h *handler) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	status <- svc.Status{State: svc.StartPending}
	done := make(chan int, 1)
	go func() { done <- h.run(ctx) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptPreShutdown}

	stopping := false
	var checkpoint uint32
	// Told often that stopping goes on, the manager lets it take its time.
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	pending := func() {
		checkpoint++
		status <- svc.Status{State: svc.StopPending, CheckPoint: checkpoint, WaitHint: 10_000}
	}
	for {
		select {
		case h.code = <-done:
			if stopping || h.code == 0 {
				h.code = 0
				return false, 0
			}
			return true, uint32(h.code) //nolint:gosec // Exit codes are small.
		case r := <-requests:
			switch r.Cmd {
			case svc.Interrogate:
				status <- r.CurrentStatus
			case svc.Stop, svc.PreShutdown:
				stopping = true
				cancel()
				pending()
			}
		case <-tick.C:
			if stopping {
				pending()
			}
		}
	}
}
