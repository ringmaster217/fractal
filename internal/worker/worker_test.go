package worker

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	h, err := NewHTTP(srv.URL, "wrt_x", t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	h.retryPause = time.Millisecond
	path, done, err := h.sources.get(t.Context(), "j_1.mkv", "/input", int64(len(source)))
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

func TestSourceCache(t *testing.T) {
	var fetched []string
	c := &sourceCache{dir: t.TempDir(), limit: 25, fetch: func(_ context.Context, url, file string) error {
		fetched = append(fetched, url)
		return os.WriteFile(file, make([]byte, 10), 0o600)
	}}
	get := func(name string) func() {
		t.Helper()
		_, done, err := c.get(t.Context(), name, name, 10)
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	get("a")()
	get("b")()
	get("a")()       // kept
	held := get("c") // b, the least recently used, goes
	get("a")()
	get("d")() // a goes, as c is in use
	held()
	get("c")()
	get("d")()
	if got := strings.Join(fetched, " "); got != "a b c d" {
		t.Errorf("fetched %s", got)
	}
	get("a")()
	if got := strings.Join(fetched, " "); got != "a b c d a" {
		t.Errorf("fetched %s", got)
	}
	if files, err := filepath.Glob(filepath.Join(c.dir, "*")); err != nil || len(files) != 2 {
		t.Errorf("files: %v %v", files, err)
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
