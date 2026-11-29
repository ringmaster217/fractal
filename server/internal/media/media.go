// Package media serves pre-transcoded media: CMAF init and media segments
// plus their manifests. Files are served as-is from disk with range request
// support; nothing is transcoded at request time.
package media

import (
	"mime"
	"net/http"
	"os"
)

func init() {
	// Ensure correct types regardless of the host's mime database.
	_ = mime.AddExtensionType(".mpd", "application/dash+xml")
	_ = mime.AddExtensionType(".m4s", "video/iso.segment")
	_ = mime.AddExtensionType(".mp4", "video/mp4")
	_ = mime.AddExtensionType(".vtt", "text/vtt")
}

// Handler serves files from dir. Mount it with http.StripPrefix.
// Directory listings are disabled.
func Handler(dir string) http.Handler {
	files := http.FileServerFS(os.DirFS(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "" || r.URL.Path[len(r.URL.Path)-1] == '/' {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}
