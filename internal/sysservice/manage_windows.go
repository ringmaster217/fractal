package sysservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	// stopWait is how long "stop" and "uninstall" wait for a service to stop.
	stopWait = 90 * time.Second
	// shutdownWait is how long Windows, shutting down, is to give a service.
	shutdownWait = time.Minute
	// The well-known SIDs of the system and of the administrators, which are
	// named differently from one language of Windows to another.
	systemSID         = "*S-1-5-18"
	administratorsSID = "*S-1-5-32-544"
)

// Install installs the service of role with the flags of its subcommand, using
// a copy of program, and reports what it did to out.
func Install(ctx context.Context, role Role, args []string, program string, out io.Writer) error {
	programData, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return err
	}
	profile, _ := os.UserHomeDir()
	s, err := Prepare(role, args, Shell{
		DataRoot: programData, UserProfile: profile, Environ: os.Environ(), LookPath: exec.LookPath,
	})
	if err != nil {
		return err
	}
	dir, err := programDir(role)
	if err != nil {
		return err
	}

	m, err := connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	if old, err := m.OpenService(role.Name); err == nil {
		_ = old.Close()
		return fmt.Errorf("the service %s is installed already: uninstall it first", role.Name)
	}
	for _, warning := range s.Warnings {
		_, _ = fmt.Fprintf(out, "warning: %s\n", warning)
	}
	// Anyone may make folders in ProgramData: one made there by someone else
	// could hold whatever they chose.
	if err := checkDir(s, checkOwner); err != nil {
		return err
	}

	// Only administrators may write under Program Files, so what is made there
	// needs no permissions of its own yet.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	installed := filepath.Join(dir, "fractal.exe")
	if err := copyProgram(program, installed, nil); err != nil {
		return fmt.Errorf("copying the program to %s: %w", installed, err)
	}
	service, err := m.CreateService(role.Name, installed, mgr.Config{
		DisplayName: role.DisplayName, Description: role.Description,
		StartType: mgr.StartAutomatic, ServiceStartName: role.Account(),
	}, s.Args...)
	if err != nil {
		return fmt.Errorf("creating the service: %w", err)
	}
	defer func() { _ = service.Close() }()
	// The account exists, to be granted things, once the service does.
	if err := configure(ctx, service, s, dir); err != nil {
		return errors.Join(err, service.Delete())
	}

	_, _ = fmt.Fprintf(out, "Installed the service %s, which runs as %s.\nProgram: %s\nFiles:   %s\n",
		role.Name, role.Account(), installed, s.Dir)
	if s.Port != "" {
		if err := allow(ctx, role, installed); err != nil {
			_, _ = fmt.Fprintf(out, "warning: the firewall was not opened: %v\n", err)
		} else {
			_, _ = fmt.Fprintln(out, "The firewall lets it be reached from private and domain networks, not public ones.")
		}
	}
	_, _ = fmt.Fprintf(out, "Start it with: fractal service start %s\n", role.Command)
	return nil
}

// configure sets up the service that was just created, and its directories.
func configure(ctx context.Context, service *mgr.Service, s Setup, programDir string) error {
	restart := func(after time.Duration) mgr.RecoveryAction {
		return mgr.RecoveryAction{Type: mgr.ServiceRestart, Delay: after}
	}
	// The last one repeats. The count of failures starts again after a day.
	if err := service.SetRecoveryActions([]mgr.RecoveryAction{
		restart(5 * time.Second), restart(30 * time.Second), restart(time.Minute),
	}, 86400); err != nil {
		return fmt.Errorf("setting what happens on failure: %w", err)
	}
	// An update ends the program with an error, to be started again.
	if err := service.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return fmt.Errorf("setting what happens on failure: %w", err)
	}
	timeout := struct{ milliseconds uint32 }{uint32(shutdownWait.Milliseconds())}
	if err := windows.ChangeServiceConfig2(service.Handle, windows.SERVICE_CONFIG_PRESHUTDOWN_INFO,
		(*byte)(unsafe.Pointer(&timeout))); err != nil {
		return fmt.Errorf("setting the shutdown time: %w", err)
	}

	account := s.Role.Account()
	// Only its service and administrators may read the database and token.
	for _, args := range [][]string{
		{s.Dir, "/setowner", administratorsSID, "/T", "/L"},
		{s.Dir, "/reset"},
		{s.Dir, "/inheritance:r", "/grant:r", systemSID + ":(OI)(CI)F", administratorsSID + ":(OI)(CI)F", account + ":(OI)(CI)M"},
		{filepath.Join(s.Dir, "*"), "/reset", "/T", "/L"},
		// So that it can update itself.
		{programDir, "/grant:r", account + ":(OI)(CI)M"},
	} {
		if err := system(ctx, "icacls.exe", append(args, "/Q")...); err != nil {
			return fmt.Errorf("setting permissions: %w", err)
		}
	}
	if s.Token != "" {
		if err := writeFile(s.TokenFile(), strings.NewReader(s.Token+"\n"), 0o600, nil); err != nil {
			return fmt.Errorf("writing the token file: %w", err)
		}
	}
	return nil
}

// checkOwner requires that the system, an administrator or whoever is
// installing owns path.
func checkOwner(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || owner.IsWellKnown(windows.WinLocalSystemSid) ||
		owner.Equals(user.User.Sid) {
		return nil
	}
	return fmt.Errorf("%s belongs to another user: remove it, or name another folder", path)
}

// Uninstall stops and removes the service of role, its firewall rule and its
// copy of the program. Its data stays.
func Uninstall(ctx context.Context, role Role, out io.Writer) error {
	err := withService(role, func(service *mgr.Service) error {
		if err := stop(ctx, service); err != nil {
			return err
		}
		return service.Delete()
	})
	if err != nil {
		return err
	}
	_ = disallow(ctx, role) // there may be no rule
	_, _ = fmt.Fprintf(out, "Removed the service %s. Its files are kept.\n", role.Name)

	dir, err := programDir(role)
	if err != nil {
		return err
	}
	removeProgram(dir, out)
	_ = os.Remove(filepath.Dir(dir))
	return nil
}

// Start starts the service of role.
func Start(_ context.Context, role Role) error {
	return withService(role, func(service *mgr.Service) error { return service.Start() })
}

// Stop stops the service of role, and waits for it to have stopped.
func Stop(ctx context.Context, role Role) error {
	return withService(role, func(service *mgr.Service) error { return stop(ctx, service) })
}

// Status says whether the service of role is installed and running.
func Status(_ context.Context, role Role) (string, error) {
	var state string
	err := withService(role, func(service *mgr.Service) error {
		status, err := service.Query()
		if err != nil {
			return err
		}
		switch status.State {
		case svc.Stopped:
			state = "stopped"
		case svc.StartPending:
			state = "starting"
		case svc.StopPending:
			state = "stopping"
		case svc.Running:
			state = "running"
		default:
			state = "paused"
		}
		return nil
	})
	if errors.Is(err, errNotInstalled) {
		return "not installed", nil
	}
	return state, err
}

func stop(ctx context.Context, service *mgr.Service) error {
	status, err := service.Query()
	if err != nil || status.State == svc.Stopped {
		return err
	}
	if status.State != svc.StopPending {
		if _, err := service.Control(svc.Stop); err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) {
			return fmt.Errorf("stopping the service: %w", err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	for {
		status, err := service.Query()
		if err != nil || status.State == svc.Stopped {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.New("the service is taking too long to stop")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func connect() (*mgr.Mgr, error) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, errors.New("run this from an elevated (Administrator) prompt")
	}
	return m, err
}

func withService(role Role, do func(*mgr.Service) error) error {
	m, err := connect()
	if err != nil {
		return err
	}
	defer func() { _ = m.Disconnect() }()
	service, err := m.OpenService(role.Name)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return errNotInstalled
	}
	if err != nil {
		return err
	}
	defer func() { _ = service.Close() }()
	return do(service)
}

func programDir(role Role) (string, error) {
	files, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	return filepath.Join(files, "Fractal", role.Folder), nil
}

// allow lets other machines reach the program of the server.
func allow(ctx context.Context, role Role, program string) error {
	_ = disallow(ctx, role) // of an earlier install
	return system(ctx, "netsh.exe", "advfirewall", "firewall", "add", "rule", "name="+role.DisplayName,
		"dir=in", "action=allow", "program="+program, "profile=private,domain", "enable=yes")
}

func disallow(ctx context.Context, role Role) error {
	return system(ctx, "netsh.exe", "advfirewall", "firewall", "delete", "rule", "name="+role.DisplayName)
}

// system runs a program of Windows itself, not one found on the PATH.
func system(ctx context.Context, program string, args ...string) error {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	out, err := exec.CommandContext(ctx, filepath.Join(dir, program), args...).CombinedOutput() //nolint:gosec // Windows' own.
	if err != nil {
		return fmt.Errorf("%s: %w: %s", program, err, strings.TrimSpace(string(out)))
	}
	return nil
}
