package sysservice

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ringmaster217/fractal/internal/config"
)

// Shell is what Prepare takes from the machine and the shell installing.
type Shell struct {
	DataRoot    string   // where the data and work directories go by default
	UserProfile string   // of who is installing; "" if not to be warned of
	Environ     []string // "NAME=value"
	LookPath    func(string) (string, error)
}

// Setup is a service ready to be installed.
type Setup struct {
	Role        Role
	Args        []string // after the program on the service's command line
	Dir         string   // the data or work directory
	Token       string   // of a worker, to be kept in TokenFile; do not log it
	Tools       []string // the programs found, as Args name them
	BrowseRoots []string // of the server
	Port        string   // that others reach the server on; "" if they are not to
	Warnings    []string
}

// TokenFile is where the service of a worker reads its token.
func (s Setup) TokenFile() string { return filepath.Join(s.Dir, "token") }

var toolFlags = []struct{ flag, program string }{
	{"ffmpeg-path", "ffmpeg"},
	{"ffprobe-path", "ffprobe"},
	{"whisper-cli-path", "whisper-cli"},
	{"fpcalc-path", "fpcalc"},
}

// Prepare turns the flags given to "service install" into the command line of
// the service, which has neither the shell's environment, its PATH nor its
// directory. It checks them as the service will, and returns flag.ErrHelp when
// they ask for help.
func Prepare(role Role, args []string, shell Shell) (Setup, error) {
	flags, err := ParseFlags(args)
	if err != nil {
		return Setup{}, err
	}
	s := Setup{Role: role}
	warn := func(format string, a ...any) { s.Warnings = append(s.Warnings, fmt.Sprintf(format, a...)) }

	for _, entry := range shell.Environ {
		name, value, _ := strings.Cut(entry, "=")
		rest, ours := strings.CutPrefix(name, "FRACTAL_")
		if !ours || value == "" {
			continue
		}
		flagName := strings.ToLower(strings.ReplaceAll(rest, "_", "-"))
		if _, given := flags.Get(flagName); !given {
			warn("%s is set in this shell, which the service does not see: pass --%s to keep it", name, flagName)
		}
	}

	// The service starts in the system directory.
	absolute := func(name string) error {
		value, ok := flags.Get(name)
		if !ok || value == "" {
			return nil
		}
		path, err := filepath.Abs(value)
		if err != nil {
			return fmt.Errorf("--%s: %w", name, err)
		}
		flags.Set(name, path)
		return nil
	}
	if dir, _ := flags.Get(role.DirFlag); dir == "" {
		flags.Set(role.DirFlag, filepath.Join(shell.DataRoot, role.Name))
	}
	for _, name := range []string{role.DirFlag, "models-dir", "token-file"} {
		if err := absolute(name); err != nil {
			return Setup{}, err
		}
	}
	s.Dir, _ = flags.Get(role.DirFlag)

	for _, tool := range toolFlags {
		program, given := flags.Get(tool.flag)
		if !given {
			program = tool.program
		}
		path, err := shell.LookPath(program)
		if err == nil {
			path, err = filepath.Abs(path)
		}
		if err != nil {
			if given {
				return Setup{}, fmt.Errorf("--%s: %w", tool.flag, err)
			}
			warn("%s was not found; if you need it, install it for all users and install the service again", tool.program)
			continue
		}
		flags.Set(tool.flag, path)
		s.Tools = append(s.Tools, path)
		// Where winget and the like put things, unless told to install for the machine.
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			target = path
		}
		if within(shell.UserProfile, path) || within(shell.UserProfile, target) {
			warn("%s is in your user folder (%s), which the service account cannot read; install it for all users", tool.program, path)
		}
	}

	if role == Worker {
		if s.Token, err = token(flags); err != nil {
			return Setup{}, err
		}
		// Anyone on the machine can read a service's command line.
		flags.Delete("token")
		flags.Delete("token-file")
	}

	check := flags.Args()
	none := func(string) (string, bool) { return "", false }
	if role == Worker {
		if _, err := config.ParseWorker(append(check, "--token=unused"), none, io.Discard); err != nil {
			return Setup{}, err
		}
		flags.Set("token-file", s.TokenFile())
	} else {
		cfg, err := config.Parse(check, none, io.Discard)
		if err != nil {
			return Setup{}, err
		}
		if len(cfg.BrowseRoots) == 0 {
			warn("no --browse-roots: there will be nothing to add as a library")
		}
		s.BrowseRoots = cfg.BrowseRoots
		s.Port = remotePort(cfg.Listen)
	}
	s.Args = append([]string{role.Command}, flags.Args()...)
	return s, nil
}

// token is what --token or --token-file give, the former winning as it does for
// "worker".
func token(flags Flags) (string, error) {
	if t, _ := flags.Get("token"); strings.TrimSpace(t) != "" {
		return strings.TrimSpace(t), nil
	}
	file, _ := flags.Get("token-file")
	if file == "" {
		return "", errors.New("--token or --token-file is required")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	if t := strings.TrimSpace(string(data)); t != "" {
		return t, nil
	}
	return "", errors.New("the token file is empty")
}

func within(dir, path string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && !slices.Contains([]string{"..", "."}, rel) && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// remotePort is the port of listen, or "" if only this machine reaches it.
func remotePort(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return ""
	}
	return port
}
