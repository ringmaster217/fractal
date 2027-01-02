package worker

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // Content-MD5 is what the server checks uploads by.
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transcode"
)

const (
	// callTimeout bounds a call that carries no file and does not wait.
	callTimeout = time.Minute
	// fileAttempts is how often a transfer is tried.
	fileAttempts = 5
	taskLogName  = "task.log"
)

// HTTP is the Transport of a remote worker.
type HTTP struct {
	base    string
	client  *http.Client
	workDir string
	sources *sourceCache
	// retryPause is the first wait before a transfer is tried again.
	retryPause time.Duration

	mu           sync.Mutex
	workerID     string
	token        string
	registration string // the credential for RegisterWorker, kept out of the log
}

// NewHTTP returns a transport to the server at base. workDir holds the files of
// running tasks and the downloaded sources; what was in it before is removed.
func NewHTTP(base, token, workDir string) (*HTTP, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("server URL %q: want http://host or https://host", base)
	}
	h := &HTTP{
		base: strings.TrimRight(base, "/"), client: &http.Client{}, workDir: workDir, registration: token,
		retryPause: time.Second,
	}
	for _, dir := range []string{"sources", "outputs"} {
		if err := os.RemoveAll(filepath.Join(workDir, dir)); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Join(workDir, dir), 0o700); err != nil {
			return nil, err
		}
	}
	h.sources = &sourceCache{dir: filepath.Join(workDir, "sources"), fetch: h.download}
	return h, nil
}

func (h *HTTP) identity() (workerID, token string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.workerID, h.token
}

// request makes an authenticated request for a path of the server.
func (h *HTTP) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, h.base+path, body)
	if err != nil {
		return nil, err
	}
	if _, token := h.identity(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", "fractal-worker")
	return req, nil
}

// answerError turns an error response into an *apierr.Error.
func answerError(res *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var out fractalv1.ErrorResponse
	// Details are of types this program knows, but need not.
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(body, &out); err == nil && out.Error.GetStatus() != 0 {
		return apierr.New(out.Error.Status, "%s", out.Error.Message)
	}
	c := code.Code_UNKNOWN
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		c = code.Code_UNAUTHENTICATED
	case res.StatusCode == http.StatusNotFound:
		c = code.Code_NOT_FOUND
	case res.StatusCode >= http.StatusInternalServerError:
		c = code.Code_UNAVAILABLE
	}
	return apierr.New(c, "the server answered %s", res.Status)
}

// call sends a message and reads the answer into out, which may be nil.
func (h *HTTP) call(ctx context.Context, wait time.Duration, path string, in, out proto.Message) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout+wait)
	defer cancel()
	body, err := protojson.Marshal(in)
	if err != nil {
		return err
	}
	req, err := h.request(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return answerError(res)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil || out == nil {
		return err
	}
	return (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, out)
}

func (h *HTTP) workerPath(suffix string) string {
	id, _ := h.identity()
	return "/v1/workers/" + url.PathEscape(id) + suffix
}

func leaseSuffix(id, verb string) string { return "/leases/" + url.PathEscape(id) + ":" + verb }

// Register implements Transport.
func (h *HTTP) Register(ctx context.Context, req *fractalv1.RegisterWorkerRequest) (*fractalv1.RegisterWorkerResponse, error) {
	req = proto.CloneOf(req)
	req.Token = h.registration
	h.mu.Lock()
	h.token = "" // the credential is in the body
	h.mu.Unlock()
	out := &fractalv1.RegisterWorkerResponse{}
	if err := h.call(ctx, 0, "/v1/workers:register", req, out); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.workerID, h.token = out.Worker.GetId(), out.WorkerToken
	return out, nil
}

// Heartbeat implements Transport. It takes up a new token when given one.
func (h *HTTP) Heartbeat(ctx context.Context, req *fractalv1.HeartbeatRequest) (*fractalv1.HeartbeatResponse, error) {
	out := &fractalv1.HeartbeatResponse{}
	if err := h.call(ctx, 0, h.workerPath(":heartbeat"), req, out); err != nil {
		return nil, err
	}
	if out.WorkerToken != "" {
		h.mu.Lock()
		h.token = out.WorkerToken
		h.mu.Unlock()
	}
	return out, nil
}

// Lease implements Transport. It tells the server of the sources on disk, whose
// tasks it gives first.
func (h *HTTP) Lease(ctx context.Context, req *fractalv1.LeaseTaskRequest) (*fractalv1.LeaseTaskResponse, error) {
	req = proto.CloneOf(req)
	held := append(req.HeldSourceIds, h.sources.ids()...)
	slices.Sort(held)
	held = slices.Compact(held)
	// More would be refused, and no more tasks would come.
	req.HeldSourceIds = held[:min(len(held), transcode.MaxHeldSources)]
	out := &fractalv1.LeaseTaskResponse{}
	return out, h.call(ctx, req.Wait.AsDuration(), h.workerPath(":leaseTask"), req, out)
}

// Extend implements Transport.
func (h *HTTP) Extend(ctx context.Context, req *fractalv1.ExtendLeaseRequest) error {
	return h.call(ctx, 0, h.workerPath(leaseSuffix(req.LeaseId, "extend")), req, nil)
}

// Complete implements Transport.
func (h *HTTP) Complete(ctx context.Context, req *fractalv1.CompleteLeaseRequest) error {
	return h.call(ctx, 0, h.workerPath(leaseSuffix(req.LeaseId, "complete")), req, nil)
}

// Fail implements Transport.
func (h *HTTP) Fail(ctx context.Context, req *fractalv1.FailLeaseRequest) error {
	return h.call(ctx, 0, h.workerPath(leaseSuffix(req.LeaseId, "fail")), req, nil)
}

// Release implements Transport.
func (h *HTTP) Release(ctx context.Context, leaseID string) error {
	return h.call(ctx, 0, h.workerPath(leaseSuffix(leaseID, "release")), &fractalv1.ReleaseLeaseRequest{}, nil)
}

// Drain implements Transport.
func (h *HTTP) Drain(ctx context.Context) error {
	return h.call(ctx, 0, h.workerPath(":drain"), &fractalv1.DrainWorkerRequest{}, nil)
}

// Deregister implements Transport.
func (h *HTTP) Deregister(ctx context.Context) error {
	return h.call(ctx, 0, h.workerPath(":deregister"), &fractalv1.DeregisterRequest{}, nil)
}

// retry tries a transfer again while it fails in a way that may pass.
func (h *HTTP) retry(ctx context.Context, fn func() error) error {
	wait := h.retryPause
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil || attempt >= fileAttempts || !transient(err) || ctx.Err() != nil {
			return err
		}
		if !pause(ctx, wait) {
			return ctx.Err()
		}
		wait *= 2
	}
}

// download fetches a source into file, carrying on from what is there when an
// attempt is cut off, whether one of this call or of an earlier one that left
// etag.
func (h *HTTP) download(ctx context.Context, path, file string, etag *string) error {
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // A file of the cache.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	// Without an ETag nothing says what the bytes are of.
	var have int64
	if *etag != "" {
		have = info.Size()
	}
	err = h.retry(ctx, func() error {
		req, err := h.request(ctx, http.MethodGet, path, nil)
		if err != nil {
			return err
		}
		if have > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
			req.Header.Set("If-Range", *etag)
		}
		res, err := h.client.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = res.Body.Close() }()
		switch res.StatusCode {
		case http.StatusPartialContent:
		case http.StatusOK: // from the start, the first time or if the file changed
			have = 0
			if err := f.Truncate(0); err != nil {
				return err
			}
		case http.StatusRequestedRangeNotSatisfiable: // more here than there is
			have = 0
			return apierr.New(code.Code_UNAVAILABLE, "the server has less than was downloaded")
		default:
			return answerError(res)
		}
		*etag = res.Header.Get("ETag")
		if _, err := f.Seek(have, io.SeekStart); err != nil {
			return err
		}
		n, err := io.Copy(f, res.Body)
		have += n
		return err
	})
	return errors.Join(err, f.Close())
}

// Source implements Transport: the file is kept for the other tasks that read
// it.
func (h *HTTP) Source(ctx context.Context, lease *fractalv1.TaskLease) (string, func(), error) {
	ext := strings.ToLower(filepath.Ext(lease.Input.GetSourcePath()))
	return h.sources.get(ctx, lease.Input.GetSourceId(), ext, lease.Input.GetUrl())
}

type httpOutput struct {
	h     *HTTP
	lease *fractalv1.TaskLease
	dir   string
}

// Output implements Transport.
func (h *HTTP) Output(_ context.Context, lease *fractalv1.TaskLease) (Output, error) {
	dir := filepath.Join(h.workDir, "outputs", lease.Id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &httpOutput{h: h, lease: lease, dir: dir}, nil
}

func (o *httpOutput) Dir() string { return o.dir }
func (o *httpOutput) Close()      { _ = os.RemoveAll(o.dir) }

func (o *httpOutput) taskPath(suffix string) string {
	return "/v1/transcodeJobs/" + url.PathEscape(o.lease.JobId) + "/tasks/" + url.PathEscape(o.lease.TaskId) + suffix
}

// Commit uploads every file and has the server put them in place.
func (o *httpOutput) Commit(ctx context.Context) error {
	final := &fractalv1.FinalizeTaskOutputRequest{}
	err := filepath.WalkDir(o.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(o.dir, p)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		size, err := o.h.uploadFile(ctx, o.taskPath("/output/"+name), p)
		if err != nil {
			return fmt.Errorf("uploading %s: %w", name, err)
		}
		final.Files = append(final.Files, &fractalv1.FinalizeTaskOutputRequest_File{Path: name, SizeBytes: size})
		return nil
	})
	if err != nil {
		return err
	}
	return o.h.retry(ctx, func() error { return o.h.call(ctx, 0, o.taskPath("/output:finalize"), final, nil) })
}

func (h *HTTP) uploadFile(ctx context.Context, path, file string) (size int64, err error) {
	f, err := os.Open(file) //nolint:gosec // A file the task made.
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	hash := md5.New() //nolint:gosec // As above.
	if size, err = io.Copy(hash, f); err != nil {
		return 0, err
	}
	sum := base64.StdEncoding.EncodeToString(hash.Sum(nil))
	return size, h.retry(ctx, func() error {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		// Not f itself, which the client would close.
		return h.upload(ctx, path, io.LimitReader(f, size), size, sum)
	})
}

func (h *HTTP) upload(ctx context.Context, path string, body io.Reader, size int64, md5sum string) error {
	req, err := h.request(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	req.ContentLength = size
	if size == 0 {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if md5sum != "" {
		req.Header.Set("Content-MD5", md5sum)
	}
	res, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return answerError(res)
	}
	_, err = io.Copy(io.Discard, res.Body)
	return err
}

// PutLog implements Transport.
func (h *HTTP) PutLog(ctx context.Context, lease *fractalv1.TaskLease, log []byte) error {
	o := &httpOutput{h: h, lease: lease}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return h.upload(ctx, o.taskPath("/output/"+taskLogName), bytes.NewReader(log), int64(len(log)), "")
}
