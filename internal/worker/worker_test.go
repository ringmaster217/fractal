package worker

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// A download that is cut off carries on from where it stopped.
func TestDownloadResumes(t *testing.T) {
	source := []byte(strings.Repeat("0123456789", 10000))
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		if requests.Add(1) == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(source)))
			_, _ = w.Write(source[:len(source)/3])
			return // the connection closes short of the length
		}
		if r.Header.Get("If-Range") != `"v1"` || !strings.HasPrefix(r.Header.Get("Range"), "bytes=") {
			t.Errorf("headers: %v", r.Header)
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(source))
	}))
	defer srv.Close()
	h, err := NewHTTP(srv.URL, "wrt_x", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.retryPause = time.Millisecond
	path, done, err := h.sources.get(t.Context(), "m_1", ".mkv", "/input")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, source) {
		t.Errorf("got %d bytes, %v", len(got), err)
	}
	if requests.Load() != 2 {
		t.Errorf("requests: %d", requests.Load())
	}
}

// When the task that was downloading fails, the next carries on from what it
// got, with its own URL.
func TestDownloadTakenOver(t *testing.T) {
	source := []byte(strings.Repeat("0123456789", 10000))
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"v1"`)
		ranges = append(ranges, r.URL.Path+" "+r.Header.Get("Range"))
		switch {
		case r.URL.Path == "/second":
			http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(source))
		case r.Header.Get("Range") == "":
			w.Header().Set("Content-Length", strconv.Itoa(len(source)))
			_, _ = w.Write(source[:len(source)/2])
		default:
			w.WriteHeader(http.StatusConflict) // the lease has gone
		}
	}))
	defer srv.Close()
	h, err := NewHTTP(srv.URL, "wrt_x", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.retryPause = time.Millisecond
	lease := func(url string) *fractalv1.TaskLease {
		return &fractalv1.TaskLease{Input: &fractalv1.TaskLease_Input{Url: url, SourceId: "m_1.2.3", SourcePath: "/media/a.MKV"}}
	}
	// A server that answers so is not asked again.
	h.retryPause = time.Millisecond
	if _, _, err := h.Source(t.Context(), lease("/first")); err == nil {
		t.Fatal("the first download did not fail")
	}
	path, done, err := h.Source(t.Context(), lease("/second"))
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, source) || filepath.Base(path) != "m_1.2.3.mkv" {
		t.Errorf("%s: %d bytes, %v", path, len(got), err)
	}
	if want := "/second bytes=" + strconv.Itoa(len(source)/2) + "-"; ranges[len(ranges)-1] != want {
		t.Errorf("requests: %q", ranges)
	}
}

// newTestCache is a cache whose downloads write the URL, noting each.
func newTestCache(t *testing.T) (*sourceCache, func() string) {
	t.Helper()
	var (
		mu      sync.Mutex
		fetched []string
	)
	c := &sourceCache{dir: t.TempDir(), fetch: func(_ context.Context, url, file string, _ *string) error {
		mu.Lock()
		fetched = append(fetched, url)
		mu.Unlock()
		return os.WriteFile(file, []byte(url), 0o600)
	}}
	return c, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(fetched, " ")
	}
}

func TestSourceCache(t *testing.T) {
	c, fetched := newTestCache(t)
	get := func(id string) func() {
		t.Helper()
		_, done, err := c.get(t.Context(), id, ".mkv", id)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	files := func() string {
		t.Helper()
		got, err := os.ReadDir(c.dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range got {
			names = append(names, f.Name())
		}
		return strings.Join(names, " ")
	}
	get("a")()
	get("a")() // kept once read
	held := get("b")
	if got := files(); got != "b.mkv" { // a was idle
		t.Errorf("files: %s", got)
	}
	get("c")() // b is being read, and stays
	if got := files(); got != "b.mkv c.mkv" {
		t.Errorf("files: %s", got)
	}
	held()
	held() // harmless
	get("c")()
	get("b")() // nothing was downloaded, so nothing went
	if got := strings.Join(c.ids(), " "); got != "b c" {
		t.Errorf("held: %s", got)
	}
	get("d")()
	if got := files(); got != "d.mkv" {
		t.Errorf("files: %s", got)
	}
	if got := fetched(); got != "a b c d" {
		t.Errorf("fetched %s", got)
	}
}

// Tasks that want a source together download it once, and one that is stopped
// does not wait for it.
func TestSourceCacheConcurrent(t *testing.T) {
	c, fetched := newTestCache(t)
	write := c.fetch
	started, finish := make(chan struct{}), make(chan struct{})
	c.fetch = func(ctx context.Context, url, file string, etag *string) error {
		close(started) // panics if called twice
		<-finish
		return write(ctx, url, file, etag)
	}
	var tasks sync.WaitGroup
	get := func() {
		_, done, err := c.get(t.Context(), "a", ".mkv", "a")
		if err != nil {
			t.Error(err)
			return
		}
		done()
	}
	tasks.Go(get)
	<-started
	for range 3 {
		tasks.Go(get)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, _, err := c.get(ctx, "a", ".mkv", "a"); !errors.Is(err, context.Canceled) {
		t.Errorf("a stopped task: %v", err)
	}
	close(finish)
	tasks.Wait()
	if got := fetched(); got != "a" {
		t.Errorf("fetched %s", got)
	}
}

func TestReadProgress(t *testing.T) {
	var got []*fractalv1.Progress
	readProgress(strings.NewReader("fps=48.5\nout_time_us=1500000\nspeed=2.1x\ntotal_size=1000\nprogress=continue\n"+
		"speed=N/A\nout_time_us=9000000\nprogress=end\n"), 6*time.Second, func(p *fractalv1.Progress) {
		got = append(got, &fractalv1.Progress{
			Percent: p.Percent, SpeedFactor: p.SpeedFactor, FramesPerSecond: p.FramesPerSecond, OutputSizeBytes: p.OutputSizeBytes,
		})
	})
	if len(got) != 2 || got[0].Percent != 25 || got[0].SpeedFactor != 2.1 || got[0].FramesPerSecond != 48.5 ||
		got[0].OutputSizeBytes != 1000 || got[1].Percent != 100 {
		t.Errorf("got %v", got)
	}
}

func TestLogBuffer(t *testing.T) {
	var b logBuffer
	line := []byte(strings.Repeat("x", 999) + "\n")
	for range 3 * logLimit / len(line) {
		_, _ = b.Write(line)
	}
	_, _ = b.Write([]byte("the end\n"))
	data, n := b.snapshot()
	if len(data) > logLimit || !bytes.HasSuffix(data, []byte("the end\n")) || data[0] != 'x' || n <= 2*logLimit {
		t.Errorf("%d bytes of %d", len(data), n)
	}
}
