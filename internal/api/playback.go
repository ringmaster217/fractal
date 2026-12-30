package api

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/delivery"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func playbackClient(r *http.Request) delivery.Client {
	out := delivery.Client{UserAgent: r.UserAgent()}
	if ip := ClientIP(r); ip.IsValid() {
		out.IPAddress = ip.String()
	}
	return out
}

// episodeCheck is NOT_FOUND unless id is an episode the caller sees.
func episodeCheck(r *http.Request, id string) func(*sql.Tx) error {
	return func(tx *sql.Tx) error {
		item, err := catalog.LoadItem(r.Context(), tx, viewer(r), id)
		if err == nil && item.Movie {
			return apierr.NotFound("episode %q not found", id)
		}
		return err
	}
}

// registerPlayback registers the PlaybackSession methods (#100-#105).
func registerPlayback(rt *Router, opts Options) {
	svc := opts.Playback
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	signedIn := Authenticated(opts.Auth)

	create := func(pattern string, item func(*http.Request) (id, base string, check func(*sql.Tx) error)) {
		rt.Handle("POST", pattern+":createPlaybackSession", read(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.CreatePlaybackSessionRequest) (*fractalv1.CreatePlaybackSessionResponse, error) {
				id, base, check := item(r)
				req.ItemId = id
				return svc.Create(r.Context(), auth.FromContext(r.Context()), playbackClient(r), base, check, req)
			})))
	}
	create("/v1/movies/{movie}", func(r *http.Request) (string, string, func(*sql.Tx) error) {
		id := r.PathValue("movie")
		return id, "/v1/movies/" + id, func(tx *sql.Tx) error {
			item, err := catalog.LoadItem(r.Context(), tx, viewer(r), id)
			if err == nil && !item.Movie {
				return apierr.NotFound("movie %q not found", id)
			}
			return err
		}
	})
	create("/v1/episodes/{episode}", func(r *http.Request) (string, string, func(*sql.Tx) error) {
		id := r.PathValue("episode")
		return id, "/v1/episodes/" + id, episodeCheck(r, id)
	})
	create("/v1/tvShows/{tvShow}/seasons/{season}/episodes/{episode}", func(r *http.Request) (string, string, func(*sql.Tx) error) {
		id := r.PathValue("episode")
		return id, "/v1/episodes/" + id, func(tx *sql.Tx) error {
			return catalog.CheckEpisode(r.Context(), tx, viewer(r), r.PathValue("tvShow"), r.PathValue("season"), id)
		}
	})

	rt.Handle("GET", "/v1/playbackSessions/{playbackSession}", signedIn(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetPlaybackSessionRequest) (*fractalv1.PlaybackSession, error) {
			return svc.Get(r.Context(), auth.FromContext(r.Context()), r.PathValue("playbackSession"))
		})))

	rt.Handle("GET", "/v1/playbackSessions", signedIn(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListPlaybackSessionsRequest) (*fractalv1.ListPlaybackSessionsResponse, error) {
			if req.Filter == "" {
				cond, err := delivery.ListSchema.Filter(delivery.DefaultFilter)
				if err != nil {
					return nil, apierr.Internal(err)
				}
				return listPlayback(r, svc, req, cond)
			}
			cond, err := delivery.ListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			return listPlayback(r, svc, req, cond)
		})))

	rt.Handle("PATCH", "/v1/playbackSessions/{playbackSession}", signedIn(Unary("playback_session",
		func(r *http.Request, req *fractalv1.UpdatePlaybackSessionRequest) (*fractalv1.PlaybackSession, error) {
			return svc.Update(r.Context(), auth.FromContext(r.Context()), r.PathValue("playbackSession"),
				req.PlaybackSession, req.UpdateMask)
		})))

	rt.Handle("POST", "/v1/playbackSessions/{playbackSession}:terminate", signedIn(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TerminatePlaybackSessionRequest) (*fractalv1.PlaybackSession, error) {
			return svc.Terminate(r.Context(), auth.FromContext(r.Context()), r.PathValue("playbackSession"), req)
		})))
}

func listPlayback(r *http.Request, svc *delivery.Service, req *fractalv1.ListPlaybackSessionsRequest, cond filter.SQL,
) (*fractalv1.ListPlaybackSessionsResponse, error) {
	size, after, err := pageRequest(r, req.PageSize, req.PageToken)
	if err != nil {
		return nil, err
	}
	order, err := delivery.ListSchema.Order(req.OrderBy)
	if err != nil {
		return nil, err
	}
	rows, next, total, err := svc.List(r.Context(), auth.FromContext(r.Context()), cond, order, after, size)
	if err != nil {
		return nil, err
	}
	resp := &fractalv1.ListPlaybackSessionsResponse{PlaybackSessions: rows, TotalSize: proto.Int32(int32(total))}
	resp.NextPageToken, err = nextPageToken(r, next)
	return resp, err
}

// counter counts what is written through it.
type counter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (c *counter) WriteHeader(status int) {
	c.status = status
	c.ResponseWriter.WriteHeader(status)
}

func (c *counter) Write(b []byte) (int, error) {
	n, err := c.ResponseWriter.Write(b)
	c.bytes += int64(n)
	return n, err
}

// Unwrap lets http.ResponseController reach the connection.
func (c *counter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// mediaRequest is one kind of delivery request (spec section 10).
type mediaRequest struct {
	// item is the path value that names the item.
	item string
	// segment says that media is asked for, not a list of it: with a bearer
	// token it makes a session.
	segment bool
}

// served is what a delivery handler sent.
type served struct {
	// segment counts as one media segment.
	segment bool
	// profile is the video rung it came from, "" if it is none.
	profile string
}

// deliver lets a delivery request in through its playback session and counts
// what is sent. Register what it returns as a Bare route: these answer with a
// status and no envelope.
func deliver(svc *delivery.Service, m mediaRequest,
	serve func(http.ResponseWriter, *http.Request, *delivery.Grant) (served, error),
) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		// Asking about a file is not fetching it.
		head := r.Method == http.MethodHead
		grant, err := svc.Authorize(r.Context(), r, playbackClient(r), r.PathValue(m.item), m.segment && !head)
		if err != nil {
			return err
		}
		c := &counter{ResponseWriter: w, status: http.StatusOK}
		sent, err := serve(c, r, grant)
		if err == nil && c.status < 300 && !head {
			grant.Delivered(c.bytes, sent.segment, sent.profile)
		}
		return err
	}
}

// registerDelivery registers the manifest and segment methods (#185, #186,
// #192, #193) and those of trickplay (#190, #191, #197, #198).
func registerDelivery(rt *Router, opts Options) {
	svc := opts.Playback
	for _, kind := range []struct {
		prefix, item string
		movie        bool
	}{{"/v1/movies/{movie}", "movie", true}, {"/v1/episodes/{episode}", "episode", false}} {
		rt.Handle("GET", kind.prefix+"/dash/manifest.mpd", deliver(svc, mediaRequest{item: kind.item},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				// A token in the URL is passed on to everything the manifest
				// names.
				query := url.Values{}
				if token := r.URL.Query().Get("token"); token != "" {
					query.Set("token", token)
				}
				body, modified, err := svc.Manifest(r.Context(), r.PathValue(kind.item), kind.movie, query)
				if err != nil {
					return served{}, err
				}
				h := w.Header()
				h.Set("Content-Type", "application/dash+xml")
				h.Set("Cache-Control", "private, max-age=60, must-revalidate")
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("ETag", contentTag(body))
				http.ServeContent(w, r, "", modified, bytes.NewReader(body))
				return served{}, nil
			}), Bare())

		rt.Handle("GET", kind.prefix+"/dash/{path=**}", deliver(svc, mediaRequest{item: kind.item, segment: true},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				f, err := svc.Open(r.Context(), r.PathValue(kind.item), kind.movie, r.PathValue("path"))
				if err != nil {
					return served{}, err
				}
				defer func() { _ = f.Close() }()
				h := w.Header()
				h.Set("Content-Type", f.ContentType)
				h.Set("Cache-Control", "private, max-age=31536000, immutable")
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("ETag", `"`+strconv.FormatInt(f.Revision, 36)+"-"+strconv.FormatInt(f.Info.Size(), 36)+`"`)
				http.ServeContent(w, r, "", f.Info.ModTime(), f.File)
				// A part of a single file that is not its start is a segment.
				sent := served{profile: f.VideoProfileID, segment: strings.HasSuffix(f.Info.Name(), ".m4s")}
				if part := r.Header.Get("Range"); f.Info.Name() == "media.mp4" && part != "" && !strings.HasPrefix(part, "bytes=0-") {
					sent.segment = true
				}
				return sent, nil
			}), Bare())

		rt.Handle("GET", kind.prefix+"/trickplay/{width}/index.json", deliver(svc, mediaRequest{item: kind.item},
			func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
				query := url.Values{}
				if token := r.URL.Query().Get("token"); token != "" {
					query.Set("token", token)
				}
				body, modified, err := svc.TrickplayIndex(r.Context(), r.PathValue(kind.item), kind.movie, r.PathValue("width"), query)
				if err != nil {
					return served{}, err
				}
				h := w.Header()
				h.Set("Content-Type", "application/json")
				h.Set("Cache-Control", "private, max-age=60, must-revalidate")
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("ETag", contentTag(body))
				http.ServeContent(w, r, "", modified, bytes.NewReader(body))
				return served{}, nil
			}), Bare())

		for _, extension := range []string{".jpg", ".webp"} {
			rt.Handle("GET", kind.prefix+"/trickplay/{width}/sheet-{index}"+extension, deliver(svc, mediaRequest{item: kind.item},
				func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
					f, err := svc.OpenSheet(r.Context(), r.PathValue(kind.item), kind.movie, r.PathValue("width"), r.PathValue("index"),
						extension)
					if err != nil {
						return served{}, err
					}
					defer func() { _ = f.Close() }()
					h := w.Header()
					h.Set("Content-Type", f.ContentType)
					h.Set("Cache-Control", "private, max-age=31536000, immutable")
					h.Set("X-Content-Type-Options", "nosniff")
					h.Set("ETag", `"`+strconv.FormatInt(f.Revision, 36)+"-"+strconv.FormatInt(f.Info.Size(), 36)+`"`)
					http.ServeContent(w, r, "", f.Info.ModTime(), f.File)
					return served{}, nil
				}), Bare())
		}
	}
}

// contentTag is the ETag of a generated body.
func contentTag(body []byte) string {
	sum := sha256.Sum256(body)
	return `"` + base64.RawURLEncoding.EncodeToString(sum[:18]) + `"`
}
