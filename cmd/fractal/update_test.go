package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
	"github.com/ringmaster217/fractal/internal/update"
)

// buildRelease builds this program as the release version, verifying releases
// with key.
func buildRelease(t *testing.T, version string, key ed25519.PublicKey) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "fractal")
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", out, "-ldflags",
		"-X main.version="+version+" -X main.updateInterval=200ms"+
			" -X github.com/ringmaster217/fractal/internal/update.publicKey="+base64.StdEncoding.EncodeToString(key), ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building %s: %v\n%s", version, err, output)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// releaseServer publishes program as the signed release tag, once latest names
// it.
func releaseServer(t *testing.T, tag string, program []byte, private ed25519.PrivateKey, latest *atomic.Value) *httptest.Server {
	t.Helper()
	name := fmt.Sprintf("fractal-%s-%s-%s", tag, runtime.GOOS, runtime.GOARCH)
	var archive bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&archive, gzip.BestSpeed)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: name + "/fractal", Mode: 0o755, Size: int64(len(program)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = tw.Write(program)
	_, _ = tw.Close(), zw.Close()
	sums := fmt.Appendf(nil, "%x  %s.tar.gz\n", sha256.Sum256(archive.Bytes()), name)
	files := map[string][]byte{
		"/download/" + tag + "/" + name + ".tar.gz":     archive.Bytes(),
		"/download/" + tag + "/" + update.SumsFile:      sums,
		"/download/" + tag + "/" + update.SignatureFile: update.Sign(private, sums),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			http.Redirect(w, r, "/tag/"+latest.Load().(string), http.StatusFound)
			return
		}
		data, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// startProgram writes program to a directory of its own and runs it with env.
func startProgram(t *testing.T, program []byte, command string, env ...string) (dir string, exited <-chan error) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "fractal")
	if err := os.WriteFile(path, program, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), path, command)
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "FRACTAL_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, env...)
	out := &lockedBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done, finished := make(chan error, 1), make(chan struct{})
	go func() {
		done <- cmd.Wait()
		close(finished)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case <-finished:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
			<-finished
		}
		if t.Failed() {
			t.Logf("%s output:\n%s", command, out.String())
		}
	})
	return dir, done
}

// A server and a remote worker of one release find the next one and become it,
// the server once nothing is being watched and the worker after its server.
func TestSelfUpdate(t *testing.T) {
	if runtime.GOOS == "windows" || testing.Short() {
		t.Skip("builds the program twice and restarts it in place")
	}
	mediatest.Require(t, "ffmpeg", "ffprobe")
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	old, next := buildRelease(t, "v1.0.0", public), buildRelease(t, "v1.1.0", public)
	var latest atomic.Value
	latest.Store("v1.0.0")
	releases := releaseServer(t, "v1.1.0", next, private, &latest)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mediatest.Clip(t, filepath.Join(root, "media", "Arrival (2016).mkv"), mediatest.Options{})
	// The same address after the restart.
	ln := listen(t)
	address := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(t.TempDir(), "data")
	serverDir, serverExited := startProgram(t, old, "serve", "FRACTAL_LISTEN="+address, "FRACTAL_DATA_DIR="+data,
		"FRACTAL_BROWSE_ROOTS="+root, "FRACTAL_UPDATE_URL="+releases.URL)
	url := "http://" + address

	// ask reports false while the server does not answer.
	ask := func(path string, out any) bool {
		body, err := send(t, "GET", url+path, "", "")
		return err == nil && json.Unmarshal([]byte(body), out) == nil
	}
	serverVersion := func() string {
		var info struct{ Version string }
		ask("/v1/serverInfo", &info)
		return info.Version
	}
	eventually(t, 30*time.Second, "the server", func() bool { return serverVersion() == "v1.0.0" })

	s := &workerServer{t: t, url: url, token: setupOwner(t, url)}
	s.call("POST", "/v1/libraries?id=films", fmt.Sprintf(
		`{"displayName":"Films","contentType":"MOVIES","directories":[%q],"enabled":true}`, filepath.Join(root, "media")), nil)
	s.call("POST", "/v1/libraries/films:scan", `{}`, nil)
	movies := &fractalv1.ListMoviesResponse{}
	eventually(t, 30*time.Second, "the scan", func() bool {
		s.call("GET", "/v1/movies", "", movies)
		return len(movies.Movies) == 1
	})
	session := &fractalv1.CreatePlaybackSessionResponse{}
	s.call("POST", "/v1/movies/"+movies.Movies[0].Id+":createPlaybackSession", `{"deviceName":"tv","deviceId":"tv"}`, session)

	created := &fractalv1.CreatePersistentWorkerResponse{}
	s.call("POST", "/v1/workers?id=w_remote", `{"displayName":"remote","workerClass":"PERSISTENT"}`, created)
	workerDir, workerExited := startProgram(t, old, "worker", "FRACTAL_SERVER="+url,
		"FRACTAL_TOKEN="+created.RegistrationToken, "FRACTAL_WORK_DIR="+t.TempDir(), "FRACTAL_UPDATE_URL="+releases.URL)
	workerVersion := func() string {
		body, err := send(t, "GET", url+"/v1/workers/w_remote", s.token, "")
		var w struct{ Version, State string }
		if err != nil || json.Unmarshal([]byte(body), &w) != nil || w.State == "OFFLINE" {
			return ""
		}
		return w.Version
	}
	eventually(t, 30*time.Second, "the worker", func() bool { return workerVersion() == "v1.0.0" })

	latest.Store("v1.1.0")
	s.call("POST", "/v1/softwareUpdate:check", `{}`, nil)
	state := &fractalv1.SoftwareUpdate{}
	eventually(t, 60*time.Second, "the download", func() bool {
		s.call("GET", "/v1/softwareUpdate", "", state)
		return state.State == fractalv1.SoftwareUpdate_WAITING_FOR_IDLE
	})
	if got := serverVersion(); got != "v1.0.0" {
		t.Fatalf("the server is %q while something is being watched", got)
	}

	s.call("POST", "/v1/playbackSessions/"+session.Session.Id+":terminate", `{}`, nil)
	eventually(t, 60*time.Second, "the server's update", func() bool { return serverVersion() == "v1.1.0" })
	eventually(t, 60*time.Second, "the worker's update", func() bool { return workerVersion() == "v1.1.0" })

	// Both processes went on as themselves.
	select {
	case err := <-serverExited:
		t.Errorf("the server exited: %v", err)
	case err := <-workerExited:
		t.Errorf("the worker exited: %v", err)
	default:
	}
	for name, dir := range map[string]string{"server": serverDir, "worker": workerDir} {
		for file, want := range map[string][]byte{"fractal": next, "fractal.old": old} {
			if got, err := os.ReadFile(filepath.Join(dir, file)); err != nil || !bytes.Equal(got, want) {
				t.Errorf("the %s's %s is not the program expected: %v", name, file, err)
			}
		}
	}
	if backups, err := filepath.Glob(filepath.Join(data, "backups", "fractal-*-v1.0.0.db")); err != nil || len(backups) != 1 {
		t.Errorf("backups: %v %v", backups, err)
	}
}
