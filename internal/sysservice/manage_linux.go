package sysservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

const (
	unitDir     = "/etc/systemd/system"
	programRoot = "/opt/fractal"
	dataRoot    = "/var/lib"
)

// Install installs the service of role with the flags of its subcommand, using
// a copy of program, and reports what it did to out.
func Install(ctx context.Context, role Role, args []string, program string, out io.Writer) error {
	// --user is install's own, and the rest are the service's.
	flags, err := ParseFlags(args)
	if err != nil {
		return err
	}
	name, named := flags.Get("user")
	flags.Delete("user")
	if !named {
		name = role.Name
	}
	s, err := Prepare(role, flags.Args(), Shell{DataRoot: dataRoot, Environ: os.Environ(), LookPath: exec.LookPath})
	if err != nil {
		return err
	}
	if err := requireRoot(); err != nil {
		return err
	}
	if installed(ctx, role) {
		return fmt.Errorf("the service %s is installed already: uninstall it, or remove a unit written by hand", role.Name)
	}
	account, found, err := lookupUser(ctx, name)
	if err != nil {
		return err
	}
	if !found && named {
		return fmt.Errorf("there is no user %q", name)
	}
	for _, warning := range s.Warnings {
		_, _ = fmt.Fprintf(out, "warning: %s\n", warning)
	}
	// Before anything is changed for a folder that will be refused.
	if err := checkDir(s, func(path string) error { return checkOwner(path, account, found) }); err != nil {
		return err
	}
	if !found {
		if account, err = addUser(ctx, name, s.Dir); err != nil {
			return err
		}
	}

	dir := filepath.Join(programRoot, role.Folder)
	installedProgram := filepath.Join(dir, "fractal")
	if err := makeProgramDir(dir, account); err != nil {
		return err
	}
	// The account owns the program, to be able to update it.
	if err := copyProgram(program, installedProgram, &account); err != nil {
		return fmt.Errorf("copying the program to %s: %w", installedProgram, err)
	}
	if err := giveDir(s.Dir, account); err != nil {
		return fmt.Errorf("giving %s to %s: %w", s.Dir, name, err)
	}
	if s.Token != "" {
		if err := writeFile(s.TokenFile(), strings.NewReader(s.Token+"\n"), 0o600, &account); err != nil {
			return fmt.Errorf("writing the token file: %w", err)
		}
	}
	warnOfAccess(ctx, name, s, out)

	text, err := unit{
		role: role, user: name, groups: groupsOf(ctx, "video", "render"), program: installedProgram, args: s.Args,
	}.file()
	if err != nil {
		return err
	}
	if err := writeFile(unitPath(role), strings.NewReader(text), 0o644, nil); err != nil {
		return fmt.Errorf("writing the unit: %w", err)
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", role.Name + ".service"}} {
		if err := systemctl(ctx, args...); err != nil {
			err = errors.Join(err, os.Remove(unitPath(role)))
			return errors.Join(err, systemctl(ctx, "daemon-reload"))
		}
	}

	_, _ = fmt.Fprintf(out, "Installed the service %s, which runs as the user %s.\nProgram: %s\nFiles:   %s\n",
		role.Name, name, installedProgram, s.Dir)
	if s.Port != "" {
		_, _ = fmt.Fprintf(out, "Others reach it on TCP port %s: open that in your firewall, if you have one.\n", s.Port)
	}
	_, _ = fmt.Fprintf(out, "Start it with: sudo %s service start %s\nIts log:       journalctl -u %s\n",
		program, role.Command, role.Name)
	return nil
}

// Uninstall stops and removes the service of role and its copy of the program.
// Its data and its user stay.
func Uninstall(ctx context.Context, role Role, out io.Writer) error {
	if err := requireRoot(); err != nil {
		return err
	}
	text, err := os.ReadFile(unitPath(role))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errNotInstalled
	case err != nil:
		return err
	case !strings.HasPrefix(string(text), unitMarker):
		return fmt.Errorf("%s was not written by install: remove it yourself", unitPath(role))
	}
	if err := systemctl(ctx, "disable", "--now", role.Name+".service"); err != nil {
		return err
	}
	if err := os.Remove(unitPath(role)); err != nil {
		return err
	}
	if err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	_ = systemctl(ctx, "reset-failed", role.Name+".service") // it may not have failed
	_, _ = fmt.Fprintf(out, "Removed the service %s. Its files and its user are kept.\n", role.Name)
	removeProgram(filepath.Join(programRoot, role.Folder), out)
	_ = os.Remove(programRoot)
	return nil
}

// Start starts the service of role.
func Start(ctx context.Context, role Role) error { return control(ctx, "start", role) }

// Stop stops the service of role, and waits for it to have stopped.
func Stop(ctx context.Context, role Role) error { return control(ctx, "stop", role) }

func control(ctx context.Context, action string, role Role) error {
	if err := requireRoot(); err != nil {
		return err
	}
	if !installed(ctx, role) {
		return errNotInstalled
	}
	return systemctl(ctx, action, role.Name+".service")
}

// Status says whether the service of role is installed and running.
func Status(ctx context.Context, role Role) (string, error) {
	if err := requireSystemd(); err != nil {
		return "", err
	}
	if !installed(ctx, role) {
		return "not installed", nil
	}
	// It fails for every state but active, having said which it is.
	out, err := exec.CommandContext(ctx, "systemctl", "is-active", role.Name+".service").Output() //nolint:gosec // A fixed program.
	state := strings.TrimSpace(string(out))
	switch state {
	case "active", "reloading":
		return "running", nil
	case "inactive":
		return "stopped", nil
	case "activating":
		return "starting", nil
	case "deactivating":
		return "stopping", nil
	case "":
		return "", fmt.Errorf("asking systemd: %w", err)
	default:
		return state, nil
	}
}

func unitPath(role Role) string { return filepath.Join(unitDir, role.Name+".service") }

// installed reports whether systemd has a unit of the role's name, wherever it
// came from.
func installed(ctx context.Context, role Role) bool {
	if _, err := os.Lstat(unitPath(role)); err == nil {
		return true
	}
	return systemctl(ctx, "cat", role.Name+".service") == nil
}

func requireSystemd() error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("this system is not running systemd")
	}
	return nil
}

func requireRoot() error {
	if err := requireSystemd(); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("run this as root, such as with sudo")
	}
	return nil
}

func systemctl(ctx context.Context, args ...string) error {
	return command(ctx, "systemctl", args...)
}

func command(ctx context.Context, program string, args ...string) error {
	out, err := exec.CommandContext(ctx, program, args...).CombinedOutput() //nolint:gosec // The system's own.
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", program, args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// lookupUser asks getent, which knows of users that are not in /etc/passwd.
func lookupUser(ctx context.Context, name string) (owner, bool, error) {
	if name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, ": \n") {
		return owner{}, false, fmt.Errorf("%q is not a user name", name)
	}
	out, err := exec.CommandContext(ctx, "getent", "passwd", name).Output() //nolint:gosec // The name is checked.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 {
		return owner{}, false, nil
	}
	if err != nil {
		return owner{}, false, fmt.Errorf("looking up the user %s: %w", name, err)
	}
	fields := strings.Split(strings.TrimSpace(string(out)), ":")
	if len(fields) < 4 || fields[0] != name {
		return owner{}, false, fmt.Errorf("looking up the user %s: unexpected answer", name)
	}
	uid, errUID := strconv.Atoi(fields[2])
	gid, errGID := strconv.Atoi(fields[3])
	return owner{uid, gid}, true, errors.Join(errUID, errGID)
}

// addUser makes the system user that a service runs as.
func addUser(ctx context.Context, name, home string) (owner, error) {
	shell, err := exec.LookPath("nologin")
	if err != nil {
		shell = "/bin/false"
	}
	if err := command(ctx, "useradd", "--system", "--user-group", "--no-create-home",
		"--home-dir", home, "--shell", shell, name); err != nil {
		return owner{}, fmt.Errorf("adding the user %s: %w", name, err)
	}
	account, found, err := lookupUser(ctx, name)
	if err == nil && !found {
		err = fmt.Errorf("the user %s was not added", name)
	}
	return account, err
}

// groupsOf returns those of the groups that there are: systemd does not start a
// service of a group that there is not.
func groupsOf(ctx context.Context, names ...string) []string {
	return slices.DeleteFunc(names, func(name string) bool {
		return command(ctx, "getent", "group", name) != nil
	})
}

// checkOwner requires that root, the service's user or whoever is installing
// owns path.
func checkOwner(path string, account owner, known bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("%s: cannot tell who owns it", path)
	}
	uid := int(stat.Uid)
	sudo, err := strconv.Atoi(os.Getenv("SUDO_UID"))
	if uid == 0 || (known && uid == account.uid) || (err == nil && uid == sudo) {
		return nil
	}
	return fmt.Errorf("%s belongs to another user: remove it, or name another folder", path)
}

// makeProgramDir makes the folder of a service's program, which its account
// writes to and everyone may pass through.
func makeProgramDir(dir string, account owner) error {
	for _, d := range []string{programRoot, dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o755); err != nil {
			return err
		}
	}
	return os.Lchown(dir, account.uid, account.gid)
}

// giveDir gives the directory and all in it to the account, and closes it to
// others. It does not leave the directory, whatever links it holds.
func giveDir(dir string, account owner) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.Chmod(".", 0o700); err != nil {
		return err
	}
	return fs.WalkDir(root.FS(), ".", func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return root.Lchown(path, account.uid, account.gid)
	})
}

// warnOfAccess says what the user will not be able to open.
func warnOfAccess(ctx context.Context, name string, s Setup, out io.Writer) {
	check := func(path, what string, tests ...string) {
		if _, err := os.Stat(path); err != nil {
			return // it may be on a drive not mounted yet
		}
		args := []string{"-u", name, "--", "test"}
		for i, t := range tests {
			if i > 0 {
				args = append(args, "-a")
			}
			args = append(args, t, path)
		}
		var exit *exec.ExitError
		if err := command(ctx, "runuser", args...); errors.As(err, &exit) {
			_, _ = fmt.Fprintf(out, "warning: the user %s cannot %s %s\n", name, what, path)
		}
	}
	check(s.Dir, "write to", "-w", "-x")
	for _, root := range s.BrowseRoots {
		check(root, "read", "-r", "-x")
	}
	for _, tool := range s.Tools {
		check(tool, "run", "-x")
	}
}
