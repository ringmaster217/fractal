package api

import (
	"io"
	"net/http"
)

// healthz is GetLiveness (spec section 7.11). It says only that the process is
// alive, and must not touch the database, disk or anything else.
func healthz(w http.ResponseWriter, r *http.Request) {
	if !probeMethod(w, r) {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, "ok")
}

// probeMethod refuses methods other than GET and HEAD on a probe, and reports
// whether the request may go on.
func probeMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
	return false
}
