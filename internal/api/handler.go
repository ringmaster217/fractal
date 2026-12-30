package api

import (
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/delivery"
	"github.com/ringmaster217/fractal/internal/events"
	"github.com/ringmaster217/fractal/internal/fsaccess"
	"github.com/ringmaster217/fractal/internal/markers"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/search"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/storage"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/subtitles"
	"github.com/ringmaster217/fractal/internal/transcode"
	"github.com/ringmaster217/fractal/internal/transfer"
	"github.com/ringmaster217/fractal/internal/update"
)

// Options configures the server's root handler.
type Options struct {
	Log            *slog.Logger   // nil discards
	CORSOrigins    []string       // origins allowed to call /v1 from a browser, or "*"
	TrustedProxies []netip.Prefix // peers whose X-Forwarded-For is believed
	UI             http.Handler   // serves every other path; nil answers 404
	// Readiness serves /readyz, and until the database is migrated and its
	// start-up steps are done every /v1 method answers 503. Nil answers 404 at /readyz and holds nothing back.
	Readiness *Readiness
	// DB, Auth and Version serve the server's own routes. With a nil Auth there
	// are no auth, user or serverInfo routes.
	DB      *store.DB
	Auth    *auth.Service
	Version string // ServerInfo.version
	// Operations serves /v1/operations. Nil: no operation routes.
	Operations *operation.Runner
	// Settings serves /v1/settings and Profiles /v1/transcodeProfiles. Nil: no
	// such routes.
	Settings *settings.Service
	Profiles *transcode.Profiles
	// Jobs serves transcoding jobs. It needs Catalog. Nil: no such routes.
	Jobs *transcode.Jobs
	// Workers serves workers, pools and the worker plane. Nil: no such routes.
	Workers  *transcode.Workers
	Playback *delivery.Service
	// Transfer serves /v1/exports and /v1/imports. Nil: no such routes.
	Transfer *transfer.Service
	// Storage serves /v1/storageLocations and Filesystem /v1/filesystem:*. Nil:
	// no such routes.
	Storage    *storage.Service
	Filesystem *fsaccess.FS
	// FilesystemLimiter limits the filesystem methods per user. Nil: NewHandler
	// makes one allowing bursts of 60 and 10 a second.
	FilesystemLimiter *RateLimiter
	// Replay remembers results by requestId. Nil: NewHandler makes one that keeps
	// 10,000 results for 12 hours.
	Replay *ReplayCache
	// Events serves /v1/events:*. Nil: no such routes.
	Events *events.Hub
	// Catalog serves the libraries and what is in them. Nil: no such routes.
	Catalog *catalog.Service
	// Images serves pictures and avatars. Nil: no such routes.
	Images *images.Store
	// Subtitles serves subtitle tracks. It needs Catalog; their content also
	// needs Playback. Nil: no such routes.
	Subtitles *subtitles.Service
	// Markers serves markers. It needs Catalog. Nil: no such routes.
	Markers *markers.Service
	// Search serves /v1:search and /v1:searchSuggest. Nil: no such routes.
	Search *search.Service
	// Updates serves /v1/softwareUpdate. Nil: no such routes.
	Updates *update.Updater
}

// NewHandler returns the server's root handler.
func NewHandler(opts Options) http.Handler {
	return Root(opts, routes(&opts))
}

// routes registers the endpoints that opts has the services for, filling in
// what opts leaves to it.
func routes(opts *Options) *Router {
	rt := NewRouter()
	if opts.Replay == nil {
		opts.Replay = NewReplayCache(12*time.Hour, 10000)
	}
	// Endpoints are registered here.
	if opts.Auth != nil {
		registerServerInfo(rt, *opts)
		registerAuth(rt, *opts)
		registerUsers(rt, *opts)
		registerSessions(rt, *opts)
		registerAPIKeys(rt, *opts)
		if opts.Operations != nil {
			registerOperations(rt, *opts)
		}
		if opts.Settings != nil {
			registerSettings(rt, *opts)
		}
		if opts.Updates != nil {
			registerSoftwareUpdate(rt, *opts)
		}
		if opts.Profiles != nil {
			registerTranscodeProfiles(rt, *opts)
		}
		if opts.Storage != nil {
			registerStorageLocations(rt, *opts)
		}
		if opts.Filesystem != nil {
			registerFilesystem(rt, *opts)
		}
		if opts.Readiness != nil {
			registerHealth(rt, *opts)
		}
		if opts.Transfer != nil {
			registerTransfer(rt, *opts)
		}
		if opts.Catalog != nil {
			registerLibraries(rt, *opts)
			registerCatalog(rt, *opts)
			registerWatchStates(rt, *opts)
			if opts.Search != nil {
				registerSearch(rt, *opts)
			}
			if opts.Images != nil {
				registerImages(rt, *opts)
			}
			if opts.Jobs != nil {
				registerTranscodeJobs(rt, *opts)
				registerTranscripts(rt, *opts)
			}
			if opts.Workers != nil {
				registerWorkers(rt, *opts)
			}
			if opts.Subtitles != nil {
				registerSubtitles(rt, *opts)
			}
			if opts.Markers != nil {
				registerMarkers(rt, *opts)
			}
		}
		if opts.Playback != nil {
			registerPlayback(rt, *opts)
			registerDelivery(rt, *opts)
		}
		if opts.Events != nil {
			registerEvents(rt, *opts)
		}
	}
	return rt
}

// Root serves rt under /v1, the probes, and the web app everywhere else, with
// request logging, panic recovery and CORS. NewHandler is Root with the
// server's own routes.
func Root(opts Options, rt *Router) http.Handler {
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ui := opts.UI
	if ui == nil {
		ui = http.NotFoundHandler()
	}

	// ServeMux redirects "..", and "//" to a cleaned path, so /v1 does not go
	// through it: delivery has to see such paths and refuse them.
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", healthz)
	// These must not fall back to the web app: a probe has to see that there is
	// nothing there, not a 200.
	for _, pattern := range []string{"/healthz/", "/readyz/"} {
		mux.Handle(pattern, http.NotFoundHandler())
	}
	if rd := opts.Readiness; rd != nil {
		mux.Handle("/readyz", rd)
		rt.gate = func() error {
			if !rd.db.Migration().Done || !rd.started() {
				return apierr.New(code.Code_UNAVAILABLE, "the server is starting")
			}
			return nil
		}
	} else {
		mux.Handle("/readyz", http.NotFoundHandler())
	}
	mux.Handle("/", ui)

	v1 := cors(opts.CORSOrigins, rt)
	dispatch := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPI(r.URL.EscapedPath()) {
			v1.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
	return logRequests(log, opts.TrustedProxies, recoverPanics(log, dispatch))
}

// isAPI reports whether an escaped path belongs to the API.
func isAPI(path string) bool {
	return path == "/v1" || strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1:")
}
