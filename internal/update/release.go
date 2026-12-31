package update

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"strings"
)

// DefaultURL is where Fractal's releases are.
const DefaultURL = "https://github.com/ringmaster217/fractal/releases"

// The files of a release besides its archives.
const (
	SumsFile      = "SHA256SUMS"
	SignatureFile = "SHA256SUMS.sig"
)

// The largest files that are read: far more than a release needs, and small
// enough that a wrong address cannot fill a disk.
const (
	maxSums    = 64 << 10
	maxArchive = 512 << 20
	maxBinary  = 1 << 30
)

// Releases reads the releases published at a URL laid out as GitHub's:
// {URL}/latest redirects to {URL}/tag/{tag}, and the files of a release are at
// {URL}/download/{tag}/{file}.
type Releases struct {
	URL       string       // "" = DefaultURL
	Client    *http.Client // nil = http.DefaultClient
	UserAgent string
}

func (r *Releases) base() string {
	if r.URL == "" {
		return DefaultURL
	}
	return strings.TrimRight(r.URL, "/")
}

// PageURL is the page that describes the release tag.
func (r *Releases) PageURL(tag string) string { return r.base() + "/tag/" + url.PathEscape(tag) }

func (r *Releases) client() *http.Client {
	if r.Client == nil {
		return http.DefaultClient
	}
	return r.Client
}

func (r *Releases) get(ctx context.Context, client *http.Client, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	if r.UserAgent != "" {
		req.Header.Set("User-Agent", r.UserAgent)
	}
	return client.Do(req)
}

// Latest is the tag of the newest release that is not a prerelease. It follows
// the redirect of {URL}/latest rather than asking GitHub's API, which limits how
// often it may be asked.
func (r *Releases) Latest(ctx context.Context) (string, error) {
	client := *r.client()
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if strings.Contains(req.URL.Path, "/tag/") {
			return http.ErrUseLastResponse
		}
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return nil
	}
	res, err := r.get(ctx, &client, r.base()+"/latest")
	if err != nil {
		return "", fmt.Errorf("asking for the latest release: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	location, err := res.Location()
	if err != nil || !strings.Contains(location.Path, "/tag/") {
		return "", fmt.Errorf("asking for the latest release: the server answered %s and named none", res.Status)
	}
	tag := path.Base(location.Path)
	if !IsRelease(tag) {
		return "", fmt.Errorf("the latest release is tagged %q, which is not a version", tag)
	}
	return tag, nil
}

// asset is the name of the archive of a release for a platform.
func asset(tag, goos, goarch string) string {
	name := "fractal-" + tag + "-" + goos + "-" + goarch
	if goos == "windows" {
		return name + ".zip"
	}
	return name + ".tar.gz"
}

// Fetch downloads the release tag for this platform, verifies it against key
// and writes its program to dst.
func (r *Releases) Fetch(ctx context.Context, tag string, key ed25519.PublicKey, dst *os.File) error {
	if !IsRelease(tag) {
		return fmt.Errorf("%q is not a release", tag)
	}
	if len(key) != ed25519.PublicKeySize {
		return errors.New("there is no key to verify the release with")
	}
	files := r.base() + "/download/" + tag + "/"
	sums, err := r.read(ctx, files+SumsFile)
	if err != nil {
		return err
	}
	signature, err := r.read(ctx, files+SignatureFile)
	if err != nil {
		return err
	}
	if err := verify(key, sums, signature); err != nil {
		return err
	}
	name := asset(tag, runtime.GOOS, runtime.GOARCH)
	// The name carries the version, so checksums signed for another release do
	// not vouch for this one.
	want, err := checksum(sums, name)
	if err != nil {
		return err
	}

	archive, err := os.CreateTemp("", "fractal-release-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = archive.Close()
		_ = os.Remove(archive.Name())
	}()
	got, err := r.download(ctx, files+name, archive)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%s does not have the checksum the release gives for it", name)
	}
	program := "fractal"
	if runtime.GOOS == "windows" {
		program = "fractal.exe"
	}
	// As the Makefile's release target lays an archive out.
	entry := strings.TrimSuffix(strings.TrimSuffix(name, ".zip"), ".tar.gz") + "/" + program
	if strings.HasSuffix(name, ".zip") {
		return unzip(archive, entry, dst)
	}
	return untar(archive, entry, dst)
}

// read reads a small file of a release.
func (r *Releases) read(ctx context.Context, address string) ([]byte, error) {
	res, err := r.get(ctx, r.client(), address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("downloading %s: the server answered %s", path.Base(address), res.Status)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxSums+1))
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", path.Base(address), err)
	}
	if len(data) > maxSums {
		return nil, fmt.Errorf("%s is too large", path.Base(address))
	}
	return data, nil
}

// download writes the file at address to dst and returns its SHA-256.
func (r *Releases) download(ctx context.Context, address string, dst io.Writer) (string, error) {
	res, err := r.get(ctx, r.client(), address)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: the server answered %s", path.Base(address), res.Status)
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(dst, sum), io.LimitReader(res.Body, maxArchive+1))
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", path.Base(address), err)
	}
	if n > maxArchive {
		return "", fmt.Errorf("%s is too large", path.Base(address))
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Sign is the content of a SignatureFile for the content of a SumsFile.
func Sign(key ed25519.PrivateKey, sums []byte) []byte {
	return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, sums)) + "\n")
}

func verify(key ed25519.PublicKey, sums, signature []byte) error {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(signature)))
	if err != nil || !ed25519.Verify(key, sums, decoded) {
		return errors.New("the signature of the release's checksums is not valid")
	}
	return nil
}

// checksum finds name in the output of sha256sum.
func checksum(sums []byte, name string) (string, error) {
	for line := range strings.Lines(string(sums)) {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == name {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("the release has no %s", name)
}

func untar(archive *os.File, entry string, dst io.Writer) error {
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zr, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("reading the archive: %w", err)
	}
	tr := tar.NewReader(zr)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("the archive has no %s", entry)
		}
		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}
		if header.Name == entry && header.Typeflag == tar.TypeReg {
			return extract(dst, tr)
		}
	}
}

func unzip(archive *os.File, entry string, dst io.Writer) error {
	info, err := archive.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return fmt.Errorf("reading the archive: %w", err)
	}
	for _, file := range zr.File {
		if file.Name != entry {
			continue
		}
		src, err := file.Open()
		if err != nil {
			return fmt.Errorf("reading the archive: %w", err)
		}
		defer func() { _ = src.Close() }()
		return extract(dst, src)
	}
	return fmt.Errorf("the archive has no %s", entry)
}

func extract(dst io.Writer, src io.Reader) error {
	n, err := io.Copy(dst, io.LimitReader(src, maxBinary+1))
	if err != nil {
		return fmt.Errorf("unpacking the program: %w", err)
	}
	if n > maxBinary {
		return errors.New("the program in the archive is too large")
	}
	return nil
}
