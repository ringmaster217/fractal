package api

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// watchOf is whose watch state a request is about, which SERVER_MANAGE is
// needed for unless it is the caller's own.
func watchOf(r *http.Request) (p *auth.Principal, userID string, err error) {
	p, userID = targetUser(r)
	return p, userID, selfOrManage(p, userID)
}

// registerWatchStates registers the watch state methods (#90-#99).
func registerWatchStates(rt *Router, opts Options) {
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	const collection = "/v1/users/{user}/watchStates"

	rt.Handle("GET", collection+"/{item}", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetWatchStateRequest) (*fractalv1.WatchState, error) {
			_, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			return svc.GetWatchState(r.Context(), viewer(r), userID, r.PathValue("item"))
		})))

	rt.Handle("GET", collection, read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListWatchStatesRequest) (*fractalv1.ListWatchStatesResponse, error) {
			_, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			q, err := listQuery(r, catalog.WatchStateListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListWatchStates(r.Context(), viewer(r), userID, q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListWatchStatesResponse{WatchStates: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", collection+"/{item}", read(Unary("watch_state",
		func(r *http.Request, req *fractalv1.UpdateWatchStateRequest) (*fractalv1.WatchState, error) {
			p, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			req.UserId = userID
			out, err := updateWatchStates(r, opts, p, userID, []string{r.PathValue("item")},
				[]*fractalv1.UpdateWatchStateRequest{req}, "")
			if err != nil {
				return nil, err
			}
			return out[0], nil
		})))

	rt.Handle("POST", collection+":batchUpdate", read(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.BatchUpdateWatchStatesRequest) (*fractalv1.BatchUpdateWatchStatesResponse, error) {
			p, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			ids := make([]string, len(req.Requests))
			for i, one := range req.Requests {
				if other := one.UserId; other != "" && other != userID && (other != "me" || userID != p.UserID) {
					return nil, apierr.InvalidField("requests.userId", "must be that of the path")
				}
				state := one.WatchState
				for _, id := range []string{state.GetId(), state.GetMovieId(), state.GetEpisodeId(), state.GetTvShowId()} {
					switch {
					case id == "":
					case ids[i] == "":
						ids[i] = id
					case ids[i] != id:
						return nil, apierr.InvalidField("requests.watchState", "names two items")
					}
				}
				if ids[i] == "" {
					return nil, apierr.InvalidField("requests.watchState.id", "is required")
				}
			}
			out, err := updateWatchStates(r, opts, p, userID, ids, req.Requests, "requests.")
			if err != nil {
				return nil, err
			}
			return &fractalv1.BatchUpdateWatchStatesResponse{WatchStates: out}, nil
		})))

	rt.Handle("DELETE", collection+"/{item}", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteWatchStateRequest) (*emptypb.Empty, error) {
			_, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			return &emptypb.Empty{}, svc.DeleteWatchState(r.Context(), viewer(r), userID, r.PathValue("item"))
		})))

	for verb, played := range map[string]bool{":markPlayed": true, ":markUnplayed": false} {
		rt.Handle("POST", collection+"/{item}"+verb, read(Unary(WholeBody,
			func(r *http.Request, _ *fractalv1.MarkPlayedRequest) (*fractalv1.WatchState, error) {
				_, userID, err := watchOf(r)
				if err != nil {
					return nil, err
				}
				return svc.MarkWatchState(r.Context(), viewer(r), userID, r.PathValue("item"), played)
			})))

		// The response is one of two messages, so Unary does not fit.
		rt.Handle("POST", collection+verb, read(func(w http.ResponseWriter, r *http.Request) error {
			p, userID, err := watchOf(r)
			if err != nil {
				return err
			}
			req := &fractalv1.BatchMarkPlayedRequest{}
			if err := decodeBody(r, req, false); err != nil {
				return err
			}
			if err := BindQuery(r, req); err != nil {
				return err
			}
			resp, err := svc.BulkMarkWatchStates(r.Context(), viewer(r), p.UserID, userID, req, played)
			if err != nil {
				return err
			}
			return WriteJSON(w, http.StatusOK, resp)
		}))
	}

	rt.Handle("GET", "/v1/users/{user}/continueWatching", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListContinueWatchingRequest) (*fractalv1.ListContinueWatchingResponse, error) {
			_, userID, err := watchOf(r)
			if err != nil {
				return nil, err
			}
			size, err := PageSize(req.PageSize)
			if err != nil {
				return nil, err
			}
			offset := 0
			if err := DecodePageToken(r, req.PageToken, &offset); err != nil {
				return nil, err
			}
			rows, total, err := svc.ContinueWatching(r.Context(), viewer(r), userID, offset, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListContinueWatchingResponse{Items: rows, TotalSize: proto.Int32(int32(total))}
			if offset+len(rows) < total {
				resp.NextPageToken, err = EncodePageToken(r, offset+len(rows))
			}
			return resp, err
		})))
}

// updateWatchStates applies updates of the items named. A progress report that
// names a playback session is recorded on it too, and takes its device from it.
// field is what goes before the name of a field in an error.
func updateWatchStates(r *http.Request, opts Options, p *auth.Principal, userID string, ids []string,
	requests []*fractalv1.UpdateWatchStateRequest, field string,
) ([]*fractalv1.WatchState, error) {
	signedIn := catalog.Device{}
	if userID == p.UserID && p.SessionID != "" {
		err := opts.DB.Reader().QueryRowContext(r.Context(), "SELECT device_id, device_name FROM sessions WHERE id = ?", p.SessionID).
			Scan(&signedIn.ID, &signedIn.Name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, apierr.Internal(err)
		}
	}
	updates := make([]catalog.WatchUpdate, len(requests))
	// The sessions that are to hear of it once the states are written.
	sessions := map[int]string{}
	for i, req := range requests {
		updates[i] = catalog.WatchUpdate{
			ID: ids[i], State: req.WatchState, Mask: req.UpdateMask, AllowMissing: req.AllowMissing, From: signedIn,
		}
		session := req.WatchState.GetPlaybackSessionId()
		if session == "" {
			continue
		}
		name := field + "watchState.playbackSessionId"
		if opts.Playback == nil || userID != p.UserID {
			return nil, apierr.InvalidField(name, "is not a session of yours")
		}
		watched, err := opts.Playback.Watching(r.Context(), userID, session, ids[i])
		if err != nil {
			return nil, err
		}
		if watched == nil {
			return nil, apierr.InvalidField(name, "is not a session of yours for this item")
		}
		updates[i].From = catalog.Device{ID: watched.DeviceID, Name: watched.DeviceName, ProfileID: watched.ProfileID}
		if !watched.Over {
			sessions[i] = session
		}
	}
	out, err := opts.Catalog.UpdateWatchStates(r.Context(), viewer(r), userID, updates)
	if err != nil {
		return nil, err
	}
	for i, session := range sessions {
		req := requests[i]
		// What of the report a session holds too.
		var paths []string
		for _, path := range req.UpdateMask.GetPaths() {
			name := strings.ToLower(strings.ReplaceAll(path, "_", ""))
			if slices.Contains([]string{"position", "audiolanguagecode", "subtitletrackid", "subtitlesenabled"}, name) {
				paths = append(paths, path)
			}
		}
		if len(paths) == 0 {
			continue
		}
		if err := opts.Playback.Report(r.Context(), session, req.WatchState, paths); err != nil && opts.Log != nil {
			// The state is saved; the session is only a live view of it.
			opts.Log.Warn("recording progress on a playback session", "session", session, "error", err)
		}
	}
	return out, nil
}
