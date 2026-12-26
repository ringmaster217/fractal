// Package webui serves the build of the web app embedded in the binary.
package webui

import (
	"bytes"
	"embed"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// dist is filled by "make build". The "all:" prefix includes the committed
// .gitkeep, so that there is something to embed without a web build.
//
//go:embed all:dist
var dist embed.FS

const indexFile = "index.html"

// hashedName matches the names Angular gives files whose name changes with
// their content, such as main-KIQ2SGRN.js.
var hashedName = regexp.MustCompile(`-[A-Z0-9]{8}\.[a-z0-9]+$`)

// Handler serves the embedded web app. Paths that are not files get index.html,
// so that the app's own routes work when opened directly.
func Handler() http.Handler {
	return newHandler(embedded())
}

// Built reports whether the binary contains a web build.
func Built() bool {
	_, err := fs.Stat(embedded(), indexFile)
	return err == nil
}

func embedded() fs.FS {
	files, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // only for an invalid path
	}
	return files
}

func newHandler(files fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}

		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if hidden(name) {
			http.NotFound(w, r)
			return
		}
		if info, err := fs.Stat(files, name); err != nil || !info.Mode().IsRegular() {
			// A missing asset must not return HTML. The app's routes contain
			// no dots.
			if path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
			name = indexFile
		}

		// Not http.FileServer, which redirects requests for index.html.
		data, err := fs.ReadFile(files, name)
		if err != nil {
			http.Error(w, `The web UI is not built into this binary. Run "make build".`, http.StatusNotFound)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if hashedName.MatchString(name) {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	})
}

// hidden reports whether any part of name starts with a dot.
func hidden(name string) bool {
	return strings.HasPrefix(name, ".") || strings.Contains(name, "/.")
}
