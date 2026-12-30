package transfer

// Reading and writing archives. One that is read is not to be trusted: only
// the names this package writes are accepted, only regular files, and no more
// than the limits allow.

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// Limits are the most an import reads; 0 means the default.
type Limits struct {
	Download int64 // the archive as fetched; default 1 GiB
	Expanded int64 // its files together; default 4 GiB
	Entries  int   // default 200,000
}

func (l Limits) withDefaults() Limits {
	if l.Download <= 0 {
		l.Download = 1 << 30
	}
	if l.Expanded <= 0 {
		l.Expanded = 4 << 30
	}
	if l.Entries <= 0 {
		l.Entries = 200_000
	}
	return l
}

const (
	maxLine     = 8 << 20
	maxManifest = 1 << 20
)

// recordFiles are the NDJSON files an archive may hold, by the name its
// records are counted under.
var recordFiles = []string{
	"settings", "libraries", "storageLocations", "transcodeProfiles", "workerPools", "workers", "users", "items", "shows",
	"watchStates", "subtitles", "markers", "movies", "tvShows", "seasons", "episodes", "transcodeJobs",
}

var subtitleName = regexp.MustCompile(`^subtitles/sub_[a-z0-9]{1,40}$`)

// writer writes an archive to a file.
type writer struct {
	file   *os.File
	sum    hash.Hash
	zstd   *zstd.Encoder
	tar    *tar.Writer
	now    time.Time
	counts map[string]int64
}

func newWriter(path string, now time.Time) (*writer, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	w := &writer{file: file, sum: sha256.New(), now: now, counts: map[string]int64{}}
	if w.zstd, err = zstd.NewWriter(io.MultiWriter(file, w.sum)); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	w.tar = tar.NewWriter(w.zstd)
	return w, nil
}

func (w *writer) add(name string, data []byte) error {
	err := w.tar.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(data)), ModTime: w.now, Typeflag: tar.TypeReg})
	if err != nil {
		return err
	}
	_, err = w.tar.Write(data)
	return err
}

// records writes a file of one record on each line.
func records[T any](w *writer, name string, list []T) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, r := range list {
		if err := enc.Encode(r); err != nil {
			return err
		}
	}
	w.counts[name] = int64(len(list))
	return w.add(name+".ndjson", b.Bytes())
}

// close finishes the archive and returns its size and checksum.
func (w *writer) close() (int64, string, error) {
	err := errors.Join(w.tar.Close(), w.zstd.Close(), w.file.Sync())
	info, serr := w.file.Stat()
	if err := errors.Join(err, serr, w.file.Close()); err != nil {
		return 0, "", err
	}
	return info.Size(), hex.EncodeToString(w.sum.Sum(nil)), nil
}

func badArchive(format string, args ...any) error {
	return apierr.FailedPrecondition("the archive cannot be imported: " + fmt.Sprintf(format, args...))
}

// unpack puts the files of the archive at path into dir, which is empty.
func unpack(path, dir string, limits Limits) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	z, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(64<<20))
	if err != nil {
		return badArchive("it is not zstd")
	}
	defer z.Close()
	t := tar.NewReader(z)
	var total int64
	seen := map[string]bool{}
	if err := os.Mkdir(filepath.Join(dir, "subtitles"), 0o700); err != nil {
		return err
	}
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return badArchive("it is damaged")
		}
		name := h.Name
		base, isRecords := strings.CutSuffix(name, ".ndjson")
		known := name == "manifest.json" || subtitleName.MatchString(name) || (isRecords && slices.Contains(recordFiles, base))
		switch {
		case h.Typeflag != tar.TypeReg:
			return badArchive("%q is not a plain file", name)
		case !known:
			return badArchive("it holds the unexpected file %q", name)
		case seen[name]:
			return badArchive("%q is in it twice", name)
		case len(seen) >= limits.Entries:
			return badArchive("it holds too many files")
		}
		seen[name] = true
		out, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(name)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		n, err := io.Copy(out, io.LimitReader(t, limits.Expanded-total+1))
		if cerr := out.Close(); cerr != nil {
			return cerr
		}
		if err != nil {
			return badArchive("it is damaged")
		}
		if total += n; total > limits.Expanded {
			return badArchive("it holds more than %d bytes", limits.Expanded)
		}
	}
}

// readManifest reads and checks what an unpacked archive says it is.
func readManifest(dir string) (manifest, error) {
	var m manifest
	info, err := os.Stat(filepath.Join(dir, "manifest.json"))
	if err != nil || info.Size() > maxManifest {
		return m, badArchive("it has no manifest")
	}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, badArchive("its manifest is not JSON")
	}
	if m.FormatVersion != FormatVersion {
		return m, apierr.FailedPrecondition(fmt.Sprintf("the archive is of format %.60q, and this server reads %q only",
			m.FormatVersion, FormatVersion))
	}
	return m, nil
}

// read calls fn with each line of one of the record files, if it is there.
func read(dir, name string, fn func(line []byte) error) error {
	file, err := os.Open(filepath.Join(dir, name+".ndjson"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	lines := bufio.NewScanner(file)
	lines.Buffer(make([]byte, 64<<10), maxLine)
	for n := 1; lines.Scan(); n++ {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		if err := fn(lines.Bytes()); err != nil {
			return err
		}
	}
	if errors.Is(lines.Err(), bufio.ErrTooLong) {
		return badArchive("a record in %s.ndjson is too long", name)
	}
	return lines.Err()
}

// readRecords reads a record file whole.
func readRecords[T any](dir, name string) ([]T, error) {
	var out []T
	err := read(dir, name, func(line []byte) error {
		var r T
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&r); err != nil {
			return badArchive("a record in %s.ndjson is not as expected", name)
		}
		out = append(out, r)
		return nil
	})
	return out, err
}
