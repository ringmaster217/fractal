package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The programs of these tests are the test binary with a version written after
// its end, which the system ignores when it runs it.
const trailer = "\x00fractal-test-version="

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		data, err := os.ReadFile(exe)
		if err != nil {
			os.Exit(1)
		}
		tail := data[max(len(data)-64, 0):]
		_, version, ok := bytes.Cut(tail, []byte(trailer))
		if !ok {
			os.Exit(1)
		}
		fmt.Printf("fractal %s\n", version)
		os.Exit(0)
	}
	// The race detector waits a second before a program of it exits.
	_ = os.Setenv("GORACE", "atexit_sleep_ms=0")
	os.Exit(m.Run())
}

var self = sync.OnceValue(func() []byte {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		panic(err)
	}
	return data
})

// program is a program that says it is version.
func program(version string) []byte {
	return append(append(bytes.Clone(self()), trailer...), version...)
}

func programName() string {
	if runtime.GOOS == "windows" {
		return "fractal.exe"
	}
	return "fractal"
}

// installed writes a program of version to a directory of its own.
func installed(t *testing.T, version string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), programName())
	if err := os.WriteFile(path, program(version), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func says(t *testing.T, path, version string) {
	t.Helper()
	if err := probe(t.Context(), path, version); err != nil {
		t.Errorf("%s: %v", filepath.Base(path), err)
	}
}

// onlyFiles checks that dir holds these files and nothing else.
func onlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("the directory holds %v, want %v", got, names)
	}
}

func archive(t *testing.T, tag string, content []byte) []byte {
	t.Helper()
	name := asset(tag, runtime.GOOS, runtime.GOARCH)
	entry := strings.TrimSuffix(strings.TrimSuffix(name, ".zip"), ".tar.gz") + "/" + programName()
	var out bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&out)
		f, err := zw.Create(entry)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(content)
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	zw, _ := gzip.NewWriterLevel(&out, gzip.NoCompression)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: entry, Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(content)
	if err := errors.Join(tw.Close(), zw.Close()); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// releases is a fake of GitHub's releases.
type releases struct {
	t       *testing.T
	key     ed25519.PublicKey
	private ed25519.PrivateKey
	server  *httptest.Server

	mu        sync.Mutex
	latest    string
	files     map[string][]byte // "tag/name"
	downloads int
}

func newReleases(t *testing.T) *releases {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &releases{t: t, key: public, private: private, files: map[string][]byte{}}
	r.server = httptest.NewServer(r)
	t.Cleanup(r.server.Close)
	return r
}

func (r *releases) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch path := req.URL.Path; {
	case path == "/latest":
		if r.latest == "" {
			http.NotFound(w, req)
			return
		}
		http.Redirect(w, req, "/tag/"+r.latest, http.StatusFound)
	case strings.HasPrefix(path, "/download/"):
		data, ok := r.files[strings.TrimPrefix(path, "/download/")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		if strings.HasSuffix(path, ".gz") || strings.HasSuffix(path, ".zip") {
			r.downloads++
		}
		_, _ = w.Write(data)
	default:
		http.NotFound(w, req)
	}
}

// publish makes a signed release of tag, holding content, the latest one.
func (r *releases) publish(tag string, content []byte) {
	name := asset(tag, runtime.GOOS, runtime.GOARCH)
	data := archive(r.t, tag, content)
	sums := fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(data), name)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.latest = tag
	r.files[tag+"/"+name] = data
	r.files[tag+"/"+SumsFile] = sums
	r.files[tag+"/"+SignatureFile] = Sign(r.private, sums)
}

func (r *releases) options(binary, version string) Options {
	return Options{
		Version: version, Binary: binary, Releases: &Releases{URL: r.server.URL}, Key: r.key,
		IdlePoll: 5 * time.Millisecond,
	}
}

func TestIsRelease(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.1.0": true, "v12.30.4": true,
		"": false, "dev": false, "0.1.0": false, "v1": false, "v1.2": false, "v1.2.3-rc.1": false,
		"v0.1.0-3-gabc1234": false, "v0.1.0-dirty": false, "v1.2.3+build": false, "v01.2.3": false,
	} {
		if got := IsRelease(v); got != want {
			t.Errorf("IsRelease(%q) = %v, want %v", v, got, want)
		}
	}
}

func TestInstall(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.10.0", program("v1.10.0"))
	binary := installed(t, "v1.9.0")
	var prepared string
	opts := r.options(binary, "v1.9.0")
	opts.Prepare = func(_ context.Context, version string) error {
		prepared = version
		says(t, binary, "v1.9.0") // not yet replaced
		return nil
	}
	u := New(opts)
	if !u.Once(t.Context()) {
		t.Fatalf("not installed: %+v", u.Status())
	}
	says(t, binary, "v1.10.0")
	says(t, binary+".old", "v1.9.0")
	onlyFiles(t, filepath.Dir(binary), programName(), programName()+".old")
	s := u.Status()
	if prepared != "v1.10.0" || s.State != StateRestarting || s.Latest != "v1.10.0" ||
		s.ReleaseURL != r.server.URL+"/tag/v1.10.0" || s.Err != nil {
		t.Errorf("prepared %q, status %+v", prepared, s)
	}
}

func TestRefusedReleases(t *testing.T) {
	const tag = "v1.1.0"
	name := asset(tag, runtime.GOOS, runtime.GOARCH)
	for what, spoil := range map[string]func(r *releases){
		"signed by another key": func(r *releases) {
			_, other, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			r.files[tag+"/"+SignatureFile] = Sign(other, r.files[tag+"/"+SumsFile])
		},
		"not signed": func(r *releases) { delete(r.files, tag+"/"+SignatureFile) },
		"checksums changed after signing": func(r *releases) {
			r.files[tag+"/"+SumsFile] = append(r.files[tag+"/"+SumsFile], '\n')
		},
		"another archive": func(r *releases) { r.files[tag+"/"+name] = archive(t, tag, program("v6.6.6")) },
		// An old release, signed and all, offered under a newer tag.
		"the checksums of another release": func(r *releases) {
			old := asset("v1.0.5", runtime.GOOS, runtime.GOARCH)
			sums := fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(r.files[tag+"/"+name]), old)
			r.files[tag+"/"+SumsFile] = sums
			r.files[tag+"/"+SignatureFile] = Sign(r.private, sums)
		},
	} {
		t.Run(what, func(t *testing.T) {
			r := newReleases(t)
			r.publish(tag, program(tag))
			spoil(r)
			refused(t, r)
		})
	}
	t.Run("a program of another version", func(t *testing.T) {
		r := newReleases(t)
		r.publish(tag, program("v1.0.5"))
		refused(t, r)
	})
	t.Run("a program that does not run", func(t *testing.T) {
		r := newReleases(t)
		r.publish(tag, []byte("not a program"))
		refused(t, r)
	})
}

func refused(t *testing.T, r *releases) {
	t.Helper()
	binary := installed(t, "v1.0.0")
	u := New(r.options(binary, "v1.0.0"))
	if u.Once(t.Context()) {
		t.Fatal("installed")
	}
	says(t, binary, "v1.0.0")
	onlyFiles(t, filepath.Dir(binary), programName())
	if s := u.Status(); s.Err == nil || s.State != StateAvailable {
		t.Errorf("status %+v", s)
	}
}

func TestBlockers(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	for name, tc := range map[string]struct {
		change func(t *testing.T, o *Options)
		want   Blocker
		state  State
	}{
		"a development build": {func(_ *testing.T, o *Options) { o.Version = "v1.0.0-2-gabc" }, BlockerNotRelease, StateUnknown},
		"a container":         {func(_ *testing.T, o *Options) { o.Container = true }, BlockerContainer, StateAvailable},
		// Not nil, which would take the compiled-in key.
		"no key": {func(_ *testing.T, o *Options) { o.Key = ed25519.PublicKey{} }, BlockerNoKey, StateAvailable},
		"a read-only directory": {func(t *testing.T, o *Options) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("permissions do not stop a write here")
			}
			dir := filepath.Dir(o.Binary)
			if err := os.Chmod(dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		}, BlockerNotWritable, StateAvailable},
	} {
		t.Run(name, func(t *testing.T) {
			binary := installed(t, "v1.0.0")
			opts := r.options(binary, "v1.0.0")
			tc.change(t, &opts)
			u := New(opts)
			if u.Once(t.Context()) {
				t.Fatal("installed")
			}
			says(t, binary, "v1.0.0")
			if s := u.Status(); s.Blocker != tc.want || s.State != tc.state {
				t.Errorf("status %+v, want blocker %d and state %d", s, tc.want, tc.state)
			}
			if _, err := u.Install(); !errors.Is(err, ErrBlocked) {
				t.Errorf("Install: %v", err)
			}
		})
	}
}

func TestOlderReleases(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))

	// The server only moves forward.
	binary := installed(t, "v1.2.0")
	u := New(r.options(binary, "v1.2.0"))
	if u.Once(t.Context()) {
		t.Fatal("installed an older release")
	}
	if s := u.Status(); s.State != StateUpToDate {
		t.Errorf("status %+v", s)
	}
	if _, err := u.Install(); !errors.Is(err, ErrNoUpdate) {
		t.Errorf("Install: %v", err)
	}

	// A worker runs what its server runs.
	opts := r.options(binary, "v1.2.0")
	opts.Match = true
	if !New(opts).Once(t.Context()) {
		t.Fatal("did not match the older release")
	}
	says(t, binary, "v1.1.0")

	// And leaves a server that is not a release alone.
	opts = r.options(installed(t, "v1.0.0"), "v1.0.0")
	opts.Match = true
	opts.Target = func(context.Context) (string, error) { return "dev", nil }
	u = New(opts)
	if u.Once(t.Context()) || u.Status().State != StateUnknown {
		t.Errorf("moved to a development build: %+v", u.Status())
	}
}

// run starts u.Run, whose result arrives on the channel.
func run(t *testing.T, u *Updater) <-chan bool {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- u.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-finished
	})
	return done
}

func waitFor(t *testing.T, u *Updater, state State) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); u.Status().State != state; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still %+v, want state %d", u.Status(), state)
		}
	}
}

func restarts(t *testing.T, done <-chan bool) {
	t.Helper()
	select {
	case restart := <-done:
		if !restart {
			t.Fatal("Run ended without an update")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("not installed")
	}
}

func TestRunWaitsForIdle(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	binary := installed(t, "v1.0.0")
	var idle atomic.Bool
	opts := r.options(binary, "v1.0.0")
	opts.Interval = func() time.Duration { return time.Hour }
	opts.Idle = func(context.Context) (bool, error) { return idle.Load(), nil }
	u := New(opts)
	done := run(t, u)
	waitFor(t, u, StateWaitingForIdle)
	says(t, binary, "v1.0.0")
	idle.Store(true)
	restarts(t, done)
	says(t, binary, "v1.1.0")
	if r.downloads != 1 {
		t.Errorf("downloaded %d times", r.downloads)
	}
}

func TestInstallDoesNotWait(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	binary := installed(t, "v1.0.0")
	var automatic atomic.Bool
	opts := r.options(binary, "v1.0.0")
	opts.Automatic = automatic.Load
	opts.Idle = func(context.Context) (bool, error) { return false, nil }
	u := New(opts)
	done := run(t, u)

	// It never checks by itself without an interval, and installs nothing
	// unasked while automatic is off.
	if s := u.Check(t.Context()); s.State != StateAvailable {
		t.Fatalf("status %+v", s)
	}
	says(t, binary, "v1.0.0")

	// Turned on, then off again: what was downloaded goes.
	automatic.Store(true)
	u.Changed()
	waitFor(t, u, StateWaitingForIdle)
	automatic.Store(false)
	u.Changed()
	waitFor(t, u, StateAvailable)
	onlyFiles(t, filepath.Dir(binary), programName())

	if _, err := u.Install(); err != nil {
		t.Fatal(err)
	}
	restarts(t, done)
	says(t, binary, "v1.1.0")
}

func TestStoppingRemovesTheDownload(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	binary := installed(t, "v1.0.0")
	opts := r.options(binary, "v1.0.0")
	opts.Interval = func() time.Duration { return time.Hour }
	opts.Idle = func(context.Context) (bool, error) { return false, nil }
	u := New(opts)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool)
	go func() { done <- u.Run(ctx) }()
	waitFor(t, u, StateWaitingForIdle)
	cancel()
	if <-done {
		t.Fatal("asked to restart")
	}
	onlyFiles(t, filepath.Dir(binary), programName())
}

func TestPrepareFails(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	binary := installed(t, "v1.0.0")
	opts := r.options(binary, "v1.0.0")
	opts.Prepare = func(context.Context, string) error { return errors.New("the disk is full") }
	u := New(opts)
	if u.Once(t.Context()) {
		t.Fatal("installed")
	}
	says(t, binary, "v1.0.0")
	onlyFiles(t, filepath.Dir(binary), programName())
	if s := u.Status(); s.Err == nil || !strings.Contains(s.Err.Error(), "the disk is full") {
		t.Errorf("status %+v", s)
	}
}

// A server and a worker may share the program: the second to update only has to
// restart.
func TestAlreadyReplaced(t *testing.T) {
	r := newReleases(t)
	r.publish("v1.1.0", program("v1.1.0"))
	binary := installed(t, "v1.1.0")
	u := New(r.options(binary, "v1.0.0"))
	if !u.Once(t.Context()) {
		t.Fatalf("status %+v", u.Status())
	}
	if r.downloads != 0 {
		t.Errorf("downloaded %d times", r.downloads)
	}
	onlyFiles(t, filepath.Dir(binary), programName())
}

func TestCheckFails(t *testing.T) {
	r := newReleases(t) // with no release
	u := New(r.options(installed(t, "v1.0.0"), "v1.0.0"))
	if s := u.Check(t.Context()); s.Err == nil || s.State != StateUnknown || !s.Checked.IsZero() {
		t.Errorf("status %+v", s)
	}
	r.publish("v1.0.0", program("v1.0.0"))
	if s := u.Check(t.Context()); s.Err != nil || s.State != StateUpToDate || s.Checked.IsZero() {
		t.Errorf("status %+v", s)
	}
}

func TestSwapKeepsTheProgram(t *testing.T) {
	binary := installed(t, "v1.0.0")
	if err := swap(binary, filepath.Join(filepath.Dir(binary), "missing")); err == nil {
		t.Fatal("swapped in a file that is not there")
	}
	says(t, binary, "v1.0.0")
}

func TestPublicKey(t *testing.T) {
	if _, err := PublicKey(); err != nil {
		t.Error(err)
	}
	if _, err := parsePublicKey("c2hvcnQ="); err == nil {
		t.Error("a short key was accepted")
	}
}
