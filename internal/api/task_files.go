package api

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// serveFile sends a file with range support.
func serveFile(w http.ResponseWriter, r *http.Request, disk *fsaccess.FS, path, contentType string) error {
	// Never shared with another request: the caller closes it.
	f, err := fsaccess.Request(r.Context(), disk, "serveFile\x00"+path+"\x00"+store.NewID(store.PrefixOperation),
		func(context.Context) (*os.File, error) { return os.Open(path) }) //nolint:gosec // The server's own record of the path.
	if errors.Is(err, fs.ErrNotExist) {
		return apierr.NotFound("the file is gone")
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return apierr.NotFound("the file is gone")
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	// So that a download resumed with If-Range starts over if the file changed.
	h.Set("ETag", `"`+strconv.FormatInt(info.Size(), 36)+"-"+strconv.FormatInt(info.ModTime().UnixNano(), 36)+`"`)
	http.ServeContent(w, r, "", info.ModTime(), f)
	return nil
}

// registerTaskFiles registers GetTaskLog (#201), GetTaskInput (#202),
// UploadTaskOutput (#203) and FinalizeTaskOutput (#204).
func registerTaskFiles(rt *Router, opts Options) {
	svc, jobs := opts.Workers, opts.Jobs
	worker := RequirePlane(opts.Auth, auth.PlaneWorker)
	const task = "/v1/transcodeJobs/{job}/tasks/{task}"
	ids := func(r *http.Request) (workerID, jobID, taskID string) {
		return auth.FromContext(r.Context()).WorkerID, r.PathValue("job"), r.PathValue("task")
	}

	rt.Handle("GET", task+"/log", Require(opts.Auth, fractalv1.Permission_TRANSCODE_MANAGE)(
		func(w http.ResponseWriter, r *http.Request) error {
			path, err := jobs.LogPath(r.Context(), viewer(r), r.PathValue("job"), r.PathValue("task"))
			if err != nil {
				return err
			}
			return serveFile(w, r, opts.Filesystem, path, "text/plain; charset=utf-8")
		}))

	rt.Handle("GET", task+"/input", worker(func(w http.ResponseWriter, r *http.Request) error {
		workerID, jobID, taskID := ids(r)
		path, err := svc.InputPath(r.Context(), workerID, jobID, taskID)
		if err != nil {
			return err
		}
		// The file may have become a link since it was scanned.
		if path, err = opts.Filesystem.Canonical(r.Context(), "path", path); err != nil {
			return err
		}
		contentType := mime.TypeByExtension(filepath.Ext(path))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		return serveFile(w, r, opts.Filesystem, path, contentType)
	}))

	// Output files may be of any size.
	rt.Handle("POST", task+"/output/{path=**}", worker(func(w http.ResponseWriter, r *http.Request) error {
		workerID, jobID, taskID := ids(r)
		var sum []byte
		if header := r.Header.Get("Content-MD5"); header != "" {
			var err error
			if sum, err = base64.StdEncoding.DecodeString(header); err != nil || len(sum) != 16 {
				return apierr.InvalidField("Content-MD5", "must be the base64 of an MD5 sum")
			}
		}
		out, err := svc.Upload(r.Context(), workerID, jobID, taskID, r.PathValue("path"), r.Body, sum)
		if err != nil {
			return err
		}
		return WriteJSON(w, http.StatusOK, out)
	}), MaxBody(-1))

	rt.Handle("POST", task+"/output:finalize", worker(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.FinalizeTaskOutputRequest) (*fractalv1.FinalizeTaskOutputResponse, error) {
			workerID, jobID, taskID := ids(r)
			return svc.Finalize(r.Context(), workerID, jobID, taskID, req.Files)
		})))
}
