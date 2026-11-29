// Package webui embeds the compiled Angular frontend (built from web/ into
// dist/web/browser by `make web`) and serves it as a single-page app.
package webui

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// The "all:" prefix includes dist/.gitkeep, so this compiles even when the
// frontend has not been built.
//
//go:embed all:dist
var dist embed.FS

const buildDir = "dist/web/browser"

// Handler serves the embedded frontend. Paths that do not match a file fall
// back to index.html so client-side routes work on reload. If the frontend
// was not built, it serves a short placeholder page instead.
func Handler() http.Handler {
	root, err := fs.Sub(dist, buildDir)
	if err != nil {
		return placeholder()
	}
	if _, err := fs.Stat(root, "index.html"); err != nil {
		return placeholder()
	}
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if _, err := fs.Stat(root, name); err != nil {
			http.ServeFileFS(w, r, root, "index.html")
			return
		}
		files.ServeHTTP(w, r)
	})
}

func placeholder() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><title>Fractal</title>` +
			`<p>The web UI was not built into this binary. Run <code>make build</code>.</p>`))
	})
}
