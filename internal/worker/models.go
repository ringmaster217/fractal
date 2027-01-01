package worker

// Fetching the whisper.cpp models a worker lacks (spec section 7.3). Only
// those in the catalog are fetched, as only they can be checked.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// modelSource is where a model comes from and what it must be.
type modelSource struct {
	url    string
	size   int64
	sha256 string
}

const (
	// stallTimeout is how long a download may go without a byte. The lease of
	// its task would otherwise be extended for ever.
	stallTimeout = time.Minute
	// stalePart is when a partial download is taken to have been left by a
	// program that died.
	stalePart = 24 * time.Hour
)

var errStalled = errors.New("the download stalled")

// Downloader fetches models into a models directory, one at a time. A nil
// Downloader fetches nothing.
type Downloader struct {
	catalog map[string]modelSource
	client  *http.Client
	stall   time.Duration
	turn    chan struct{}
}

// NewDownloader fetches from Hugging Face.
func NewDownloader() *Downloader { return newDownloader(catalog, http.DefaultClient, stallTimeout) }

func newDownloader(catalog map[string]modelSource, client *http.Client, stall time.Duration) *Downloader {
	return &Downloader{catalog: catalog, client: client, stall: stall, turn: make(chan struct{}, 1)}
}

// speechModels names the models of speech that can be fetched.
func (d *Downloader) speechModels() []string {
	if d == nil {
		return nil
	}
	var out []string
	for name := range d.catalog {
		if !strings.HasPrefix(name, "silero-") {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func (d *Downloader) has(name string) bool {
	if d == nil {
		return false
	}
	_, ok := d.catalog[name]
	return ok
}

func modelPath(dir, name string) string { return filepath.Join(dir, "ggml-"+name+".bin") }

// fetch puts the model of that name in dir, unless it is there, and returns
// its path. Nothing is left behind of a file that is not what it should be.
func (d *Downloader) fetch(ctx context.Context, dir, name string, logf func(string, ...any)) (string, error) {
	if !d.has(name) {
		return "", fmt.Errorf("%q is not a model that can be downloaded", name)
	}
	select {
	case d.turn <- struct{}{}:
		defer func() { <-d.turn }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	path := modelPath(dir, name)
	if _, err := os.Stat(path); err == nil {
		return path, nil // fetched while this waited
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", err
	}
	removeStaleParts(dir)
	part, err := os.CreateTemp(dir, "ggml-"+name+".*.part")
	if err != nil {
		return "", err
	}
	defer func() {
		// Both fail harmlessly once the file has its name.
		_ = part.Close()
		_ = os.Remove(part.Name())
	}()
	src := d.catalog[name]
	logf("downloading %s (%d MB) from %s", filepath.Base(path), (src.size+999_999)/1_000_000, src.url)
	if err := d.copy(ctx, part, src, logf); err != nil {
		return "", err
	}
	// Readable as a model copied in by hand would be, and on disk before it is
	// taken for one.
	if err := errors.Join(part.Chmod(0o644), part.Sync(), part.Close()); err != nil {
		return "", err
	}
	if err := os.Rename(part.Name(), path); err != nil {
		return "", err
	}
	logf("downloaded %s", filepath.Base(path))
	return path, nil
}

// copy writes the file of src to w, and checks it.
func (d *Downloader) copy(ctx context.Context, w io.Writer, src modelSource, logf func(string, ...any)) (err error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	watch := time.AfterFunc(d.stall, func() { cancel(errStalled) })
	defer watch.Stop()
	defer func() {
		if err != nil && errors.Is(context.Cause(ctx), errStalled) {
			err = fmt.Errorf("%w: nothing came for %s", errStalled, d.stall)
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.url, nil)
	if err != nil {
		return err
	}
	res, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the download was answered with %s", res.Status)
	}
	sum := sha256.New()
	progress := &downloadProgress{total: src.size, logf: logf, moved: func() { watch.Reset(d.stall) }}
	// One byte more than there should be shows a file that is too long.
	n, err := io.Copy(io.MultiWriter(w, sum, progress), io.LimitReader(res.Body, src.size+1))
	if err != nil {
		return err
	}
	if n != src.size {
		return fmt.Errorf("the download is not %d bytes long", src.size)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != src.sha256 {
		return fmt.Errorf("the download has the SHA-256 %s, not %s", got, src.sha256)
	}
	return nil
}

// downloadProgress counts what passes, logging every tenth of it.
type downloadProgress struct {
	done, total int64
	tenth       int64
	moved       func()
	logf        func(string, ...any)
}

func (p *downloadProgress) Write(b []byte) (int, error) {
	p.moved()
	p.done += int64(len(b))
	if tenth := p.done * 10 / max(p.total, 1); tenth > p.tenth && tenth < 10 {
		p.tenth = tenth
		p.logf("downloaded %d%%", tenth*10)
	}
	return len(b), nil
}

func removeStaleParts(dir string) {
	parts, _ := filepath.Glob(filepath.Join(dir, "ggml-*.part"))
	for _, part := range parts {
		if info, err := os.Stat(part); err == nil && time.Since(info.ModTime()) > stalePart {
			_ = os.Remove(part)
		}
	}
}
