package worker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// modelHost serves models, each holding its own name, and notes what was asked
// for.
type modelHost struct {
	*Downloader
	mu    sync.Mutex
	asked []string
	gone  bool // every request fails
}

func content(name string) string { return strings.Repeat(name+"\n", 100) }

func sourceOf(url, body string) modelSource {
	sum := sha256.Sum256([]byte(body))
	return modelSource{url: url, size: int64(len(body)), sha256: hex.EncodeToString(sum[:])}
}

func newModelHost(t *testing.T, names ...string) *modelHost {
	t.Helper()
	h := &modelHost{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		name := strings.TrimPrefix(r.URL.Path, "/")
		h.asked = append(h.asked, name)
		if h.gone {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(content(name)))
	}))
	t.Cleanup(server.Close)
	catalog := map[string]modelSource{}
	for _, name := range names {
		catalog[name] = sourceOf(server.URL+"/"+name, content(name))
	}
	h.Downloader = newDownloader(catalog, server.Client(), time.Minute)
	return h
}

func (h *modelHost) requests() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.asked)
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestFetch(t *testing.T) {
	host := newModelHost(t, "tiny", "silero-v5.1.2")
	dir := filepath.Join(t.TempDir(), "models") // not made yet
	var log strings.Builder
	logf := func(format string, args ...any) { fmt.Fprintf(&log, format+"\n", args...) }
	for range 2 {
		path, err := host.fetch(t.Context(), dir, "tiny", logf)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != content("tiny") {
			t.Fatalf("%s holds %q (%v)", path, got, err)
		}
	}
	if got := host.requests(); len(got) != 1 {
		t.Errorf("asked %v, want once", got)
	}
	if got := files(t, dir); !slices.Equal(got, []string{"ggml-tiny.bin"}) {
		t.Errorf("files %v", got)
	}
	for _, want := range []string{"downloading ggml-tiny.bin", "downloaded ggml-tiny.bin"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log.String())
		}
	}
	if got := host.speechModels(); !slices.Equal(got, []string{"tiny"}) {
		t.Errorf("speech models %v: voice activity is not one", got)
	}
}

func TestFetchRefuses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("the model"))
	}))
	t.Cleanup(server.Close)
	good := sourceOf(server.URL, "the model")
	wrong := sourceOf(server.URL, "not model")
	short, long := good, good
	short.size, long.size = good.size+1, good.size-1
	missing := good
	missing.url += "/missing"
	d := newDownloader(map[string]modelSource{"wrong": wrong, "short": short, "long": long, "missing": missing},
		server.Client(), time.Minute)
	for name, want := range map[string]string{
		"wrong": "SHA-256", "short": "bytes long", "long": "bytes long", "missing": "404", "unknown": "not a model",
	} {
		dir := t.TempDir()
		_, err := d.fetch(t.Context(), dir, name, func(string, ...any) {})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
		if got := files(t, dir); len(got) != 0 {
			t.Errorf("%s left %v", name, got)
		}
	}
}

func TestFetchGivesUp(t *testing.T) {
	// Half of the model comes, and then nothing.
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("the "))
		_ = http.NewResponseController(w).Flush()
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	catalog := map[string]modelSource{"tiny": sourceOf(server.URL, "the model")}

	dir := t.TempDir()
	d := newDownloader(catalog, server.Client(), 100*time.Millisecond)
	if _, err := d.fetch(t.Context(), dir, "tiny", func(string, ...any) {}); !errors.Is(err, errStalled) {
		t.Errorf("a stalled download: %v", err)
	}

	d = newDownloader(catalog, server.Client(), time.Minute)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := d.fetch(ctx, dir, "tiny", func(string, ...any) {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a cancelled download: %v", err)
	}

	// Nor does it wait for another's turn once it is not wanted.
	d.turn <- struct{}{}
	if _, err := d.fetch(ctx, dir, "tiny", func(string, ...any) {}); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting for a turn: %v", err)
	}
	if got := files(t, dir); len(got) != 0 {
		t.Errorf("left %v", got)
	}
}

func TestStaleParts(t *testing.T) {
	host := newModelHost(t, "tiny")
	dir := t.TempDir()
	old, fresh := filepath.Join(dir, "ggml-base.1.part"), filepath.Join(dir, "ggml-base.2.part")
	for _, path := range []string{old, fresh} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	long := time.Now().Add(-2 * stalePart)
	if err := os.Chtimes(old, long, long); err != nil {
		t.Fatal(err)
	}
	if _, err := host.fetch(t.Context(), dir, "tiny", func(string, ...any) {}); err != nil {
		t.Fatal(err)
	}
	if got := files(t, dir); !slices.Equal(got, []string{"ggml-base.2.part", "ggml-tiny.bin"}) {
		t.Errorf("files %v", got)
	}
}

func TestResolveModel(t *testing.T) {
	const (
		f16  = fractalv1.TranscriptionSettings_FLOAT16
		int8 = fractalv1.TranscriptionSettings_INT8
	)
	all := []string{"base", "base-q5_1", "base-q8_0", "large-v3", "large-v3-q5_0", "distil-large-v3"}
	for name, c := range map[string]struct {
		local   []string // model names already there
		model   string
		compute fractalv1.TranscriptionSettings_ComputeType
		offline bool // downloads are off
		gone    bool // downloads fail
		want    string
		fetched string
		fails   bool
	}{
		"fetched":                  {model: "base", compute: f16, want: "base", fetched: "base"},
		"there":                    {local: []string{"base"}, model: "base", compute: f16, want: "base"},
		"quantized fetched":        {model: "base", compute: int8, want: "base-q8_0", fetched: "base-q8_0"},
		"fewer bits":               {model: "large-v3", compute: int8, want: "large-v3-q5_0", fetched: "large-v3-q5_0"},
		"quantized by hand":        {local: []string{"base-q5_1"}, model: "base", compute: int8, want: "base-q5_1"},
		"plain does not do":        {local: []string{"base"}, model: "base", compute: int8, want: "base-q8_0", fetched: "base-q8_0"},
		"quantized does not do":    {local: []string{"base-q8_0"}, model: "base", compute: f16, want: "base", fetched: "base"},
		"no quantized one":         {model: "distil-large-v3", compute: int8, want: "distil-large-v3", fetched: "distil-large-v3"},
		"no quantized one, there":  {local: []string{"distil-large-v3"}, model: "distil-large-v3", compute: int8, want: "distil-large-v3"},
		"named quantized":          {model: "base-q5_1", compute: f16, want: "base-q5_1", fetched: "base-q5_1"},
		"plain stands in":          {local: []string{"base"}, model: "base", compute: int8, gone: true, want: "base", fetched: "base-q8_0"},
		"quantized stands in":      {local: []string{"base-q8_0"}, model: "base", compute: f16, gone: true, want: "base-q8_0", fetched: "base"},
		"nothing stands in":        {model: "base", compute: f16, gone: true, fetched: "base", fails: true},
		"offline":                  {local: []string{"base"}, model: "base", compute: int8, offline: true, want: "base"},
		"offline without":          {model: "base", compute: f16, offline: true, fails: true},
		"by hand, not to be had":   {local: []string{"mine"}, model: "mine", compute: f16, want: "mine"},
		"not to be had, not there": {model: "mine", compute: f16, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, local := range c.local {
				if err := os.WriteFile(modelPath(dir, local), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			host := newModelHost(t, all...)
			host.gone = c.gone
			job := &Job{Tools: Tools{ModelsDir: dir, Downloads: host.Downloader}}
			if c.offline {
				job.Tools.Downloads = nil
			}
			got, _, err := resolveModel(t.Context(), job, c.model, c.compute)
			switch {
			case c.fails:
				if err == nil {
					t.Errorf("got %s, want an error", got)
				}
			case err != nil:
				t.Fatal(err)
			case got != modelPath(dir, c.want):
				t.Errorf("got %s, want %s", got, c.want)
			}
			if asked := strings.Join(host.requests(), " "); asked != c.fetched {
				t.Errorf("fetched %q, want %q", asked, c.fetched)
			}
		})
	}
}

func TestVoiceModel(t *testing.T) {
	host := newModelHost(t, vadName)
	dir := t.TempDir()
	job := &Job{Tools: Tools{ModelsDir: dir}}
	if got, err := voiceModel(t.Context(), job); got != "" || err != nil {
		t.Errorf("with downloads off: %q, %v", got, err)
	}
	job.Tools.Downloads = host.Downloader
	host.gone = true
	if got, err := voiceModel(t.Context(), job); got != "" || err != nil {
		t.Errorf("when it cannot be fetched: %q, %v", got, err)
	}
	host.gone = false
	for range 2 {
		if got, err := voiceModel(t.Context(), job); got != modelPath(dir, vadName) || err != nil {
			t.Errorf("got %q, %v", got, err)
		}
	}
	if got := host.requests(); len(got) != 2 {
		t.Errorf("asked %v, want one failure and one success", got)
	}
}

func TestCatalog(t *testing.T) {
	d := NewDownloader()
	// Every model that can be chosen by name is there to be had.
	for _, name := range []string{
		"tiny", "tiny.en", "base", "base.en", "small", "small.en", "medium", "medium.en",
		"large-v2", "large-v3", "large-v3-turbo", "distil-large-v3", vadName,
	} {
		if !d.has(name) {
			t.Errorf("no %s", name)
		}
	}
	for name, src := range catalog {
		if !strings.HasPrefix(src.url, "https://huggingface.co/") || !strings.HasSuffix(src.url, "/ggml-"+name+".bin") ||
			src.size <= 0 || len(src.sha256) != 2*sha256.Size {
			t.Errorf("%s: %+v", name, src)
		}
	}
}

func TestDetectDownloads(t *testing.T) {
	present, err := exec.LookPath("true")
	if err != nil {
		t.Skip("no program to stand in for whisper-cli")
	}
	tools := Tools{WhisperCLI: present, ModelsDir: t.TempDir(), Downloads: newModelHost(t, "tiny", vadName).Downloader}
	got := Detect(t.Context(), DetectOptions{Tools: tools})
	if !slices.Equal(got.DownloadableWhisperModels, []string{"tiny"}) || len(got.WhisperModels) != 0 {
		t.Errorf("got %v", got)
	}
	tools.Downloads = nil
	if got := Detect(t.Context(), DetectOptions{Tools: tools}); len(got.DownloadableWhisperModels) != 0 {
		t.Errorf("with downloads off: %v", got.DownloadableWhisperModels)
	}
}
