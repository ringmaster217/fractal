package api

import (
	"bytes"
	"database/sql"
	"net/http"
	"strings"

	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/delivery"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/subtitles"
)

// registerTranscripts registers GetTranscript (#116), DeleteTranscript (#117),
// GetTranscriptContent (#189) and their episode forms (#137, #138, #196).
func registerTranscripts(rt *Router, opts Options) {
	jobs := opts.Jobs
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	remove := Require(opts.Auth, fractalv1.Permission_MEDIA_DELETE)
	for _, kind := range []struct {
		prefix, item string
		movie        bool
	}{{"/v1/movies/{movie}", "movie", true}, {"/v1/episodes/{episode}", "episode", false}} {
		// check is NOT_FOUND unless the item is one the caller may see, and of
		// this kind.
		check := func(r *http.Request) func(*sql.Tx) error {
			return func(tx *sql.Tx) error {
				id := r.PathValue(kind.item)
				item, err := catalog.LoadItem(r.Context(), tx, viewer(r), id)
				if err == nil && item.Movie != kind.movie {
					return apierr.NotFound("%s %q not found", kind.item, id)
				}
				return err
			}
		}
		rt.Handle("GET", kind.prefix+"/transcript", read(Unary(NoBody,
			func(r *http.Request, _ *fractalv1.GetTranscriptRequest) (*fractalv1.Transcript, error) {
				return jobs.GetTranscript(r.Context(), r.PathValue(kind.item), kind.movie, check(r))
			})))
		rt.Handle("DELETE", kind.prefix+"/transcript", remove(Unary(NoBody,
			func(r *http.Request, _ *fractalv1.DeleteTranscriptRequest) (*emptypb.Empty, error) {
				return &emptypb.Empty{}, jobs.DeleteTranscript(r.Context(), r.PathValue(kind.item), check(r))
			})))

		if opts.Playback == nil {
			continue
		}
		rt.Handle("GET", kind.prefix+"/transcript/content", deliver(opts.Playback, mediaRequest{item: kind.item},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				return served{}, transcriptContent(w, r, opts.Playback, r.PathValue(kind.item), kind.movie)
			}), Bare())
	}
}

func transcriptContent(w http.ResponseWriter, r *http.Request, svc *delivery.Service, itemID string, movie bool) error {
	format := r.URL.Query().Get("format")
	switch format {
	case "":
		format = "JSON"
	case "JSON", "VTT", "SRT", "TEXT":
	default:
		return apierr.InvalidField("format", "must be JSON, VTT, SRT or TEXT")
	}
	content, made, err := svc.Transcript(r.Context(), itemID, movie)
	if err != nil {
		return err
	}
	var (
		body []byte
		typ  string
	)
	// Cue text is markup, which the words of a transcript are not.
	plain := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	cues := func() []subtitles.Cue {
		out := make([]subtitles.Cue, len(content.Segments))
		for i, s := range content.Segments {
			out[i] = subtitles.Cue{Start: s.StartTime.AsDuration(), End: s.EndTime.AsDuration(), Text: plain.Replace(s.Text)}
		}
		return out
	}
	switch format {
	case "JSON":
		typ = "application/json"
		if body, err = codec.Marshal(content, nil); err != nil {
			return apierr.Internal(err)
		}
	case "VTT":
		body, typ = subtitles.WebVTT(cues(), subtitles.Timing{}), "text/vtt; charset=utf-8"
	case "SRT":
		body, typ = subtitles.SRT(cues(), subtitles.Timing{}), "application/x-subrip; charset=utf-8"
	case "TEXT":
		var b strings.Builder
		for _, s := range content.Segments {
			b.WriteString(s.Text + "\n")
		}
		body, typ = []byte(b.String()), "text/plain; charset=utf-8"
	}
	h := w.Header()
	h.Set("Content-Type", typ)
	h.Set("Cache-Control", "private, max-age=60")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("ETag", contentTag(body))
	http.ServeContent(w, r, "", made, bytes.NewReader(body))
	return nil
}
