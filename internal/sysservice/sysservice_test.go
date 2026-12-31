package sysservice

import (
	"bytes"
	"errors"
	"flag"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ringmaster217/fractal/internal/config"
)

// The flags that take no value are those the help of "serve" and "worker" shows
// without one.
func TestBoolFlags(t *testing.T) {
	var help bytes.Buffer
	noEnv := func(string) (string, bool) { return "", false }
	_, _ = config.Parse([]string{"-h"}, noEnv, &help)
	_, _ = config.ParseWorker([]string{"-h"}, noEnv, &help)
	found := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^  -([a-z-]+)$`).FindAllStringSubmatch(help.String(), -1) {
		found[m[1]] = true
	}
	for name := range found {
		if !boolFlags[name] {
			t.Errorf("--%s takes no value, and boolFlags lacks it", name)
		}
	}
	if len(found) != len(boolFlags) {
		t.Errorf("help shows %v without values, boolFlags has %v", found, boolFlags)
	}
}

func TestParseFlags(t *testing.T) {
	flags, err := ParseFlags([]string{"-listen", ":1", "--takeover", "--auto-update=false", "--cors-origins=a",
		"--cors-origins", "b", "--name", "-x"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--listen=:1", "--takeover=true", "--auto-update=false", "--cors-origins=a", "--cors-origins=b", "--name=-x"}
	if got := flags.Args(); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, args := range [][]string{{"secret"}, {"--", "secret"}, {"---x"}, {"-"}, {"--name"}} {
		if _, err := ParseFlags(args); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: error = %v", args, err)
		}
	}
	if _, err := ParseFlags([]string{"--help"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("--help: %v", err)
	}
}

// shell finds the tools named, in bin.
func shell(dir string, tools ...string) Shell {
	return Shell{
		DataRoot:    filepath.Join(dir, "data"),
		UserProfile: filepath.Join(dir, "home"),
		LookPath: func(program string) (string, error) {
			if filepath.IsAbs(program) {
				return program, nil
			}
			if slices.Contains(tools, program) {
				return filepath.Join(dir, "bin", program), nil
			}
			return "", fs.ErrNotExist
		},
	}
}

func TestPrepareServer(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "media")
	sh := shell(dir, "ffmpeg", "ffprobe")
	sh.Environ = []string{"FRACTAL_LISTEN=:9000", "FRACTAL_LOG_LEVEL=debug", "OTHER=1"}
	s, err := Prepare(Server, []string{"--browse-roots", media, "--log-level", "warn"}, sh)
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(dir, "data", "fractal")
	want := []string{
		"serve", "--browse-roots=" + media, "--log-level=warn", "--data-dir=" + data,
		"--ffmpeg-path=" + filepath.Join(dir, "bin", "ffmpeg"), "--ffprobe-path=" + filepath.Join(dir, "bin", "ffprobe"),
	}
	if !slices.Equal(s.Args, want) {
		t.Errorf("args = %q, want %q", s.Args, want)
	}
	if s.Dir != data || s.Port != "8080" || s.Token != "" || !slices.Equal(s.BrowseRoots, []string{media}) || len(s.Tools) != 2 {
		t.Errorf("setup = %+v", s)
	}
	warnings := strings.Join(s.Warnings, "\n")
	for _, part := range []string{"FRACTAL_LISTEN", "whisper-cli was not found", "fpcalc was not found"} {
		if !strings.Contains(warnings, part) {
			t.Errorf("warnings lack %q:\n%s", part, warnings)
		}
	}
	if strings.Contains(warnings, "FRACTAL_LOG_LEVEL") {
		t.Errorf("warned of a variable that a flag overrides:\n%s", warnings)
	}
}

func TestPrepareServerChecks(t *testing.T) {
	dir := t.TempDir()
	s, err := Prepare(Server, []string{"--listen", "127.0.0.1:8080", "--data-dir", "relative",
		"--ffmpeg-path", filepath.Join(dir, "home", "ffmpeg")}, shell(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(s.Dir) || s.Port != "" {
		t.Errorf("setup = %+v", s)
	}
	for _, part := range []string{"in your user folder", "no --browse-roots"} {
		if !strings.Contains(strings.Join(s.Warnings, "\n"), part) {
			t.Errorf("warnings lack %q: %q", part, s.Warnings)
		}
	}
	for name, args := range map[string][]string{
		"unknown flag":  {"--bogus", "1"},
		"bad value":     {"--log-format", "xml"},
		"relative root": {"--browse-roots", "media"},
		"missing tool":  {"--ffmpeg-path", "nowhere"},
	} {
		if _, err := Prepare(Server, args, shell(dir)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestPrepareWorker(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "token.txt")
	if err := os.WriteFile(file, []byte("wet_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for token, args := range map[string][]string{
		"wet_flag": {"--server", "http://host:8080", "--token", "wet_flag", "--token-file", file},
		"wet_file": {"--server", "http://host:8080", "--token-file", file},
	} {
		s, err := Prepare(Worker, args, shell(dir))
		if err != nil {
			t.Fatal(err)
		}
		if s.Token != token || s.Port != "" || s.Dir != filepath.Join(dir, "data", "fractal-worker") {
			t.Errorf("setup = %+v", s)
		}
		line := strings.Join(s.Args, " ")
		if strings.Contains(line, token) || strings.Count(line, "--token") != 1 ||
			!slices.Contains(s.Args, "--token-file="+s.TokenFile()) {
			t.Errorf("args = %q", s.Args)
		}
		// What the service will be given is what "worker" accepts.
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.TokenFile(), []byte(s.Token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.ParseWorker(s.Args[1:], func(string) (string, bool) { return "", false }, io.Discard)
		if err != nil || cfg.Token != token || cfg.WorkDir != s.Dir {
			t.Errorf("parsed %q: %v", s.Args, err)
		}
	}
	for name, args := range map[string][]string{
		"no token":  {"--server", "http://host"},
		"no server": {"--token", "t"},
		"no file":   {"--server", "http://host", "--token-file", filepath.Join(dir, "missing")},
	} {
		if _, err := Prepare(Worker, args, shell(dir)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestLogFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "fractal.log")
	write := func(l *LogFile, s string) {
		t.Helper()
		if _, err := l.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path, want string) {
		t.Helper()
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", filepath.Base(path), got, err, want)
		}
	}
	l, err := OpenLog(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	write(l, "aaaa\n")
	write(l, "bbbb\n")
	read(path, "aaaa\nbbbb\n")
	write(l, "cccc\n")
	read(path, "cccc\n")
	read(path+".1", "aaaa\nbbbb\n")
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	// Opened again, it counts what is there.
	l, err = OpenLog(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	write(l, "dddd\n")
	write(l, "eeee\n")
	read(path, "eeee\n")
	read(path+".1", "cccc\ndddd\n")
}

func TestUnit(t *testing.T) {
	u := unit{
		role: Server, user: "fractal", groups: []string{"video", "render"}, program: "/opt/fractal/server/fractal",
		args: []string{"serve", `--browse-roots=/srv/My Films:/srv/100%:/srv/$HOME:/srv/a"b\c`},
	}
	text, err := u.file()
	if err != nil {
		t.Fatal(err)
	}
	want := `ExecStart="/opt/fractal/server/fractal" "serve" "--browse-roots=/srv/My Films:/srv/100%%:/srv/$$HOME:/srv/a\"b\\c"`
	for _, line := range []string{unitMarker, want, "User=fractal", "SupplementaryGroups=video render", "KillMode=mixed"} {
		if !strings.Contains(text, line+"\n") {
			t.Errorf("the unit lacks %q:\n%s", line, text)
		}
	}
	u.args = []string{"serve", "--name=a\nUser=root"}
	if _, err := u.file(); err == nil {
		t.Error("a line break was let in")
	}
}

// systemd accepts what is written, where there is a systemd to ask.
func TestUnitVerifies(t *testing.T) {
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("no systemd-analyze")
	}
	program, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no true")
	}
	text, err := unit{role: Worker, user: "root", program: program, args: []string{"worker", `--name=a "b" %h $c \d`}}.file()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fractal-worker.service")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), analyze, "verify", "--man=no", path).CombinedOutput()
	// It also grumbles about other units of the machine it runs on.
	if strings.Contains(string(out), "fractal-worker") || (err != nil && len(out) == 0) {
		t.Errorf("systemd-analyze: %v\n%s", err, out)
	}
}

func TestCheckDir(t *testing.T) {
	trusted := func(string) error { return nil }
	base := t.TempDir()
	dir := func(name string, files ...string) string {
		t.Helper()
		path := filepath.Join(base, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if err := os.WriteFile(filepath.Join(path, f), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	for name, s := range map[string]Setup{
		"missing":   {Role: Server, Dir: filepath.Join(base, "new", "data")},
		"empty":     {Role: Server, Dir: dir("empty")},
		"installed": {Role: Worker, Dir: dir("installed", marker, "x")},
		"database":  {Role: Server, Dir: dir("database", "fractal.db")},
	} {
		if err := checkDir(s, trusted); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := os.Stat(filepath.Join(s.Dir, marker)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, s := range map[string]Setup{
		"other files":       {Role: Server, Dir: dir("other", "x")},
		"a server's folder": {Role: Worker, Dir: dir("server", "fractal.db")},
		"a file":            {Role: Server, Dir: filepath.Join(dir("parent", "file"), "file")},
	} {
		if err := checkDir(s, trusted); err == nil {
			t.Errorf("%s: taken over", name)
		}
	}
	refuse := func(string) error { return errors.New("another's") }
	if err := checkDir(Setup{Role: Server, Dir: dir("theirs")}, refuse); err == nil {
		t.Error("another's folder was taken over")
	}
}

func TestCopyAndRemoveProgram(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "downloaded")
	outside := filepath.Join(base, "outside")
	for _, f := range []string{from, outside} {
		if err := os.WriteFile(f, []byte(filepath.Base(f)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(base, "program")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "fractal")
	// A link where the program goes is replaced, not written through.
	if err := os.Symlink(outside, to); err != nil {
		t.Skip("no links here")
	}
	if err := copyProgram(from, to, nil); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{to: "downloaded", outside: "outside"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", filepath.Base(path), got, err)
		}
	}
	// The program that is there already is left.
	if err := copyProgram(to, to, nil); err != nil {
		t.Fatal(err)
	}
	removeProgram(dir, io.Discard)
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the folder is still there: %v", err)
	}
}
