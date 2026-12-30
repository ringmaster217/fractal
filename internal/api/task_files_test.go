package api

import (
	"crypto/md5"
	"encoding/base64"
	"errors"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// send is do with a body of bytes and extra headers.
func (e *authEnv) send(method, path, token, body string, headers map[string]string) response {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.RemoteAddr = "192.0.2.1:4000"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return response{rec}
}

func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == ".fractal-storage" {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestTaskFiles(t *testing.T) {
	e := newLeaseEnv(t)
	source := filepath.Join(e.root, "films", "Arrival (2016).mkv")
	if err := os.WriteFile(source, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	job := e.queue("Arrival (2016).mkv", "")
	w := e.agent("tower", software)
	l := e.leaseTask(w, `{}`)[0]
	base := "/v1/transcodeJobs/" + job.Id + "/tasks/" + l.TaskId
	out := filepath.Join(e.root, "out", "ssd")
	clean := func() {
		t.Helper()
		if err := e.workers.Clean(t.Context()); err != nil {
			t.Fatal(err)
		}
	}

	// The source, whole and resumed.
	whole := e.send("GET", base+"/input", w.WorkerToken, "", nil)
	if whole.Code != 200 || whole.body() != "0123456789" || whole.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("input: %d %q", whole.Code, whole.body())
	}
	rest := e.send("GET", base+"/input", w.WorkerToken, "",
		map[string]string{"Range": "bytes=6-", "If-Range": whole.Header().Get("ETag")})
	if rest.Code != 206 || rest.body() != "6789" {
		t.Errorf("resumed: %d %q", rest.Code, rest.body())
	}
	// A source replaced by a link out of the browse roots is not followed.
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Rename(source, source+".bak"), os.Symlink(secret, source)); err != nil {
		t.Fatal(err)
	}
	e.errStatus(e.get(base+"/input", w.WorkerToken), 403, "PERMISSION_DENIED")
	if err := os.Remove(source); err != nil {
		t.Fatal(err)
	}
	e.errStatus(e.get(base+"/input", w.WorkerToken), 404, "NOT_FOUND")
	if err := os.Rename(source+".bak", source); err != nil {
		t.Fatal(err)
	}
	e.errStatus(e.get(base+"/input", e.token), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/transcodeJobs/"+job.Id+"/tasks/t_nope/input", w.WorkerToken), 404, "NOT_FOUND")
	other := e.agent("other", software)
	e.errStatus(e.get(base+"/input", other.WorkerToken), 409, "ABORTED")

	upload := func(file, content string) response {
		t.Helper()
		sum := md5.Sum([]byte(content))
		return e.send("POST", base+"/output/"+file, w.WorkerToken, content,
			map[string]string{"Content-MD5": base64.StdEncoding.EncodeToString(sum[:])})
	}
	for _, bad := range []string{"../escape", "a/../../escape", "%2e%2e/escape", "..%2Fescape", ".hidden", "a//b", "/abs"} {
		if r := upload(bad, "x"); r.Code != 400 {
			t.Errorf("%s: %d %s", bad, r.Code, r.body())
		}
	}
	e.errField(upload("notes.txt", "x"), "path")
	e.errField(e.send("POST", base+"/output/init.mp4", w.WorkerToken, "data",
		map[string]string{"Content-MD5": base64.StdEncoding.EncodeToString(make([]byte, 16))}), "Content-MD5")
	e.errField(e.send("POST", base+"/output/init.mp4", w.WorkerToken, "data", map[string]string{"Content-MD5": "zz"}), "Content-MD5")
	if got := filesUnder(t, out); len(got) != 0 {
		t.Errorf("left behind: %v", got)
	}

	// Nothing shows until it is finalized, and a gap is not finalized.
	e.status(upload("init.mp4", "old"), 200)
	e.status(upload("init.mp4", "init"), 200)
	e.status(upload("seg-00002.m4s", "two"), 200)
	e.errStatus(e.post(base+"/output:finalize", w.WorkerToken, `{}`), 400, "FAILED_PRECONDITION")
	e.status(upload("seg-00001.m4s", "one"), 200)
	for _, f := range filesUnder(t, out) {
		if !strings.HasPrefix(f, ".staging/") {
			t.Errorf("visible before finalize: %s", f)
		}
	}
	e.errStatus(e.post(base+"/output:finalize", w.WorkerToken, `{"files":[{"path":"init.mp4","sizeBytes":"4"}]}`),
		400, "FAILED_PRECONDITION")
	final := decode(e.authEnv, e.post(base+"/output:finalize", w.WorkerToken, `{}`), &fractalv1.FinalizeTaskOutputResponse{})
	if final.FileCount != 3 || final.SizeBytes != 10 {
		t.Errorf("finalized: %v", final)
	}
	placed := filepath.Join(out, filepath.FromSlash(l.Output.ExpectedLayout))
	if got := filesUnder(t, placed); strings.Join(got, " ") != "init.mp4 seg-00001.m4s seg-00002.m4s" {
		t.Errorf("placed: %v", got)
	}
	again := decode(e.authEnv, e.post(base+"/output:finalize", w.WorkerToken, `{}`), &fractalv1.FinalizeTaskOutputResponse{})
	if again.FileCount != 3 {
		t.Errorf("repeated: %v", again)
	}
	e.errStatus(upload("init.mp4", "late"), 400, "FAILED_PRECONDITION")

	// The log.
	e.errStatus(e.get(base+"/log", e.token), 404, "NOT_FOUND")
	e.status(upload("task.log", "frame 1\n"), 200)
	e.status(upload("task.log", "frame 1\nframe 2\n"), 200)
	logged := e.get(base+"/log", e.token)
	if logged.body() != "frame 1\nframe 2" || !strings.HasPrefix(logged.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("log: %q %v", logged.body(), logged.Header())
	}
	if tail := e.send("GET", base+"/log", e.token, "", map[string]string{"Range": "bytes=-8"}); tail.Code != 206 || tail.body() != "frame 2" {
		t.Errorf("tail: %d %q", tail.Code, tail.body())
	}
	if got := e.task(l).LogPath; got != base+"/log" {
		t.Errorf("log path: %s", got)
	}
	e.errStatus(e.get(base+"/log", w.WorkerToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/transcodeJobs/j_nope/tasks/t_nope/log", e.token), 404, "NOT_FOUND")

	// A worker that lost its lease gets nowhere, and what it staged goes.
	e.status(e.post(leasePath(l, "complete"), w.WorkerToken, completion(l, 2)), 200)
	e.errStatus(upload("init.mp4", "x"), 409, "ABORTED")
	l = e.leaseTask(w, `{}`)[0]
	base = "/v1/transcodeJobs/" + job.Id + "/tasks/" + l.TaskId
	e.status(upload("init.mp4", "half"), 200)
	clean()
	if got := filesUnder(t, filepath.Join(out, ".staging")); len(got) != 1 {
		t.Errorf("a live lease's staging: %v", got)
	}
	e.clock.Advance(2 * time.Minute)
	e.errStatus(upload("seg-00001.m4s", "x"), 409, "ABORTED")
	e.errStatus(e.post(base+"/output:finalize", w.WorkerToken, `{}`), 409, "ABORTED")
	e.errStatus(e.get(base+"/input", w.WorkerToken), 409, "ABORTED")
	e.sweep()
	clean()
	if got := filesUnder(t, filepath.Join(out, ".staging")); len(got) != 0 {
		t.Errorf("abandoned staging: %v", got)
	}

	// An unmounted location is not written to.
	e.heartbeat(w)
	l = e.leaseTask(w, `{}`)[0]
	base = "/v1/transcodeJobs/" + job.Id + "/tasks/" + l.TaskId
	if err := os.Remove(filepath.Join(out, ".fractal-storage")); err != nil {
		t.Fatal(err)
	}
	e.errStatus(upload("init.mp4", "x"), 503, "UNAVAILABLE")
}
