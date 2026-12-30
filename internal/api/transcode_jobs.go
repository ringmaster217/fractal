package api

import (
	"database/sql"
	"net/http"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/transcode"
)

// registerTranscodeJobs registers the job and task methods (#149-#161) and
// TranscodeMovie, TranscodeMovies, TranscodeTvShow, TranscodeSeason,
// TranscodeEpisode and Transcribe (#162, #163), and also DeleteMovieRenditions
// and DeleteEpisodeRenditions (#68, #85).
func registerTranscodeJobs(rt *Router, opts Options) {
	jobs := opts.Jobs
	manage := Require(opts.Auth, fractalv1.Permission_TRANSCODE_MANAGE)
	userID := func(r *http.Request) string { return auth.FromContext(r.Context()).UserID }

	rt.Handle("POST", "/v1/transcodeJobs", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.CreateTranscodeJobRequest) (*fractalv1.TranscodeJob, error) {
			return jobs.Create(r.Context(), viewer(r), userID(r), req)
		})))

	rt.Handle("POST", "/v1/transcodeJobs:batchCreate", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.BatchCreateTranscodeJobsRequest) (*fractalv1.BatchCreateTranscodeJobsResponse, error) {
			return jobs.BatchCreate(r.Context(), viewer(r), userID(r), req)
		})))

	rt.Handle("GET", "/v1/transcodeJobs/{transcodeJob}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetTranscodeJobRequest) (*fractalv1.TranscodeJob, error) {
			return jobs.Get(r.Context(), viewer(r), r.PathValue("transcodeJob"))
		})))

	rt.Handle("GET", "/v1/transcodeJobs", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListTranscodeJobsRequest) (*fractalv1.ListTranscodeJobsResponse, error) {
			q, err := listQuery(r, transcode.JobListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := jobs.List(r.Context(), viewer(r), q.Filter, q.Order, q.After, q.Size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListTranscodeJobsResponse{TranscodeJobs: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/transcodeJobs/{transcodeJob}", manage(Unary("transcode_job",
		func(r *http.Request, req *fractalv1.UpdateTranscodeJobRequest) (*fractalv1.TranscodeJob, error) {
			return jobs.Update(r.Context(), viewer(r), r.PathValue("transcodeJob"), func(cur *fractalv1.TranscodeJob) error {
				applied, err := codec.ApplyUpdate(cur, req.TranscodeJob, req.UpdateMask)
				if err != nil {
					return err
				}
				for _, path := range applied {
					if field, _, _ := strings.Cut(path, "."); field != "priority" {
						return apierr.InvalidField("updateMask", "only priority can be changed")
					}
				}
				return nil
			})
		})))

	rt.Handle("DELETE", "/v1/transcodeJobs/{transcodeJob}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteTranscodeJobRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, jobs.Delete(r.Context(), viewer(r), r.PathValue("transcodeJob"))
		})))

	rt.Handle("POST", "/v1/transcodeJobs/{transcodeJob}:cancel", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.CancelTranscodeJobRequest) (*fractalv1.TranscodeJob, error) {
			return jobs.Cancel(r.Context(), viewer(r), r.PathValue("transcodeJob"))
		})))

	rt.Handle("POST", "/v1/transcodeJobs/{transcodeJob}:retry", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.RetryTranscodeJobRequest) (*fractalv1.TranscodeJob, error) {
			return jobs.Retry(r.Context(), viewer(r), r.PathValue("transcodeJob"))
		})))

	rt.Handle("POST", "/v1/transcodeJobs:purge", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.PurgeTranscodeJobsRequest) (*fractalv1.PurgeTranscodeJobsResponse, error) {
			cond, err := transcode.JobListSchema.Filter(req.Filter)
			if err != nil {
				return nil, err
			}
			n, err := jobs.Purge(r.Context(), viewer(r), cond, req.ValidateOnly)
			if err != nil {
				return nil, err
			}
			return &fractalv1.PurgeTranscodeJobsResponse{PurgedCount: int32(n)}, nil
		})))

	rt.Handle("GET", "/v1/transcodeJobs/{job}/tasks/{task}", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetTranscodeTaskRequest) (*fractalv1.TranscodeTask, error) {
			return jobs.GetTask(r.Context(), viewer(r), r.PathValue("job"), r.PathValue("task"))
		})))

	rt.Handle("GET", "/v1/transcodeJobs/{job}/tasks", manage(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListTranscodeTasksRequest) (*fractalv1.ListTranscodeTasksResponse, error) {
			q, err := listQuery(r, transcode.TaskListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := jobs.ListTasks(r.Context(), viewer(r), r.PathValue("job"), q.Filter, q.Order, q.After, q.Size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListTranscodeTasksResponse{Tasks: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("POST", "/v1/transcodeJobs/{job}/tasks/{task}:cancel", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.CancelTranscodeTaskRequest) (*fractalv1.TranscodeTask, error) {
			return jobs.CancelTask(r.Context(), viewer(r), r.PathValue("job"), r.PathValue("task"))
		})))

	rt.Handle("POST", "/v1/transcodeJobs/{job}/tasks/{task}:retry", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.RetryTranscodeTaskRequest) (*fractalv1.TranscodeTask, error) {
			return jobs.RetryTask(r.Context(), viewer(r), r.PathValue("job"), r.PathValue("task"))
		})))

	// One item. check holds the path to it.
	movie := func(r *http.Request, id string) func(*sql.Tx) error {
		return func(tx *sql.Tx) error {
			item, err := catalog.LoadItem(r.Context(), tx, viewer(r), id)
			if err == nil && !item.Movie {
				return apierr.NotFound("movie %q not found", id)
			}
			return err
		}
	}
	episode := func(r *http.Request) func(*sql.Tx) error {
		return func(tx *sql.Tx) error {
			return catalog.CheckEpisode(r.Context(), tx, viewer(r), r.PathValue("tvShow"), r.PathValue("season"), r.PathValue("episode"))
		}
	}
	const moviePath = "/v1/movies/{movie}"
	const episodePath = "/v1/tvShows/{tvShow}/seasons/{season}/episodes/{episode}"

	rt.Handle("POST", moviePath+":transcode", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TranscodeItemRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("movie")
			return jobs.TranscodeItem(r.Context(), viewer(r), userID(r), movie(r, req.ItemId), req)
		})))
	rt.Handle("POST", moviePath+":transcribe", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TranscribeRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("movie")
			return jobs.Transcribe(r.Context(), viewer(r), userID(r), movie(r, req.ItemId), req)
		})))
	// An episode's are under both of its paths (spec §1.3).
	for _, p := range []struct {
		path  string
		check func(*http.Request, string) func(*sql.Tx) error
	}{
		{episodePath, func(r *http.Request, _ string) func(*sql.Tx) error { return episode(r) }},
		{"/v1/episodes/{episode}", episodeCheck},
	} {
		rt.Handle("POST", p.path+":transcode", manage(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.TranscodeItemRequest) (*fractalv1.TranscodeJob, error) {
				req.ItemId = r.PathValue("episode")
				return jobs.TranscodeItem(r.Context(), viewer(r), userID(r), p.check(r, req.ItemId), req)
			})))
		rt.Handle("POST", p.path+":transcribe", manage(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.TranscribeRequest) (*fractalv1.TranscodeJob, error) {
				req.ItemId = r.PathValue("episode")
				return jobs.Transcribe(r.Context(), viewer(r), userID(r), p.check(r, req.ItemId), req)
			})))
	}

	// Many items.
	rt.Handle("POST", "/v1/movies:transcode", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TranscodeMoviesRequest) (*fractalv1.TranscodeFanOutResponse, error) {
			f := &transcode.FanOut{
				Request: req, RequestID: req.RequestId, ValidateOnly: req.ValidateOnly, SkipExisting: req.SkipExisting,
				Items: func(tx *sql.Tx) ([]string, error) { return catalog.MovieIDs(r.Context(), tx, viewer(r), req.Filter) },
			}
			f.Common.ProfileIds, f.Common.StorageLocationId, f.Common.Priority = req.ProfileIds, req.StorageLocationId, req.Priority
			f.Common.IncludeTranscription, f.Common.IncludeTrickplay = req.IncludeTranscription, req.IncludeTrickplay
			f.Common.IncludeMarkerDetection, f.Common.TranscriptionOverride = req.IncludeMarkerDetection, req.TranscriptionOverride
			return jobs.TranscodeMany(r.Context(), viewer(r), userID(r), f)
		})))
	rt.Handle("POST", "/v1/tvShows/{tvShow}:transcode", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TranscodeTvShowRequest) (*fractalv1.TranscodeFanOutResponse, error) {
			req.Id = r.PathValue("tvShow")
			f := &transcode.FanOut{
				Request: req, RequestID: req.RequestId, ValidateOnly: req.ValidateOnly, SkipExisting: req.SkipExisting,
				Items: func(tx *sql.Tx) ([]string, error) {
					return catalog.EpisodeIDs(r.Context(), tx, viewer(r), req.Id, "", req.SeasonNumbers, req.Filter)
				},
			}
			f.Common.ProfileIds, f.Common.StorageLocationId, f.Common.Priority = req.ProfileIds, req.StorageLocationId, req.Priority
			f.Common.IncludeTranscription, f.Common.IncludeTrickplay = req.IncludeTranscription, req.IncludeTrickplay
			f.Common.IncludeMarkerDetection, f.Common.TranscriptionOverride = req.IncludeMarkerDetection, req.TranscriptionOverride
			return jobs.TranscodeMany(r.Context(), viewer(r), userID(r), f)
		})))
	rt.Handle("POST", "/v1/tvShows/{tvShow}/seasons/{season}:transcode", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.TranscodeSeasonRequest) (*fractalv1.TranscodeFanOutResponse, error) {
			req.TvShowId, req.SeasonId = r.PathValue("tvShow"), r.PathValue("season")
			f := &transcode.FanOut{
				Request: req, RequestID: req.RequestId, ValidateOnly: req.ValidateOnly, SkipExisting: req.SkipExisting,
				Items: func(tx *sql.Tx) ([]string, error) {
					return catalog.EpisodeIDs(r.Context(), tx, viewer(r), req.TvShowId, req.SeasonId, nil, req.Filter)
				},
			}
			f.Common.ProfileIds, f.Common.StorageLocationId, f.Common.Priority = req.ProfileIds, req.StorageLocationId, req.Priority
			f.Common.IncludeTranscription, f.Common.IncludeTrickplay = req.IncludeTranscription, req.IncludeTrickplay
			f.Common.IncludeMarkerDetection, f.Common.TranscriptionOverride = req.IncludeMarkerDetection, req.TranscriptionOverride
			return jobs.TranscodeMany(r.Context(), viewer(r), userID(r), f)
		})))

	// Marker detection (#123, #144, #148).
	rt.Handle("POST", moviePath+":detectMarkers", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.DetectMarkersRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("movie")
			return jobs.DetectMarkers(r.Context(), viewer(r), userID(r), movie(r, req.ItemId), req)
		})))
	detect := manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.DetectMarkersRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("episode")
			return jobs.DetectMarkers(r.Context(), viewer(r), userID(r), episodeCheck(r, req.ItemId), req)
		}))
	rt.Handle("POST", "/v1/episodes/{episode}:detectMarkers", detect)
	rt.Handle("POST", "/v1/tvShows/{tvShow}/seasons/{season}:detectMarkers", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.DetectSeasonMarkersRequest) (*fractalv1.TranscodeFanOutResponse, error) {
			req.TvShowId, req.SeasonId = r.PathValue("tvShow"), r.PathValue("season")
			f := &transcode.FanOut{
				Request: req, NoProfiles: true,
				Items: func(tx *sql.Tx) ([]string, error) {
					return catalog.EpisodeIDs(r.Context(), tx, viewer(r), req.TvShowId, req.SeasonId, nil, "")
				},
			}
			yes, no := true, false
			f.Common.Priority = req.Priority
			f.Common.IncludeTranscription, f.Common.IncludeTrickplay, f.Common.IncludeMarkerDetection = &no, &no, &yes
			return jobs.TranscodeMany(r.Context(), viewer(r), userID(r), f)
		})))

	remove := Require(opts.Auth, fractalv1.Permission_MEDIA_DELETE)
	// Trickplay (#124-#126, episodes #145-#147). Reading it is in catalog.
	rt.Handle("POST", moviePath+":generateTrickplay", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.GenerateTrickplayRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("movie")
			return jobs.GenerateTrickplay(r.Context(), viewer(r), userID(r), movie(r, req.ItemId), req)
		})))
	generate := manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.GenerateTrickplayRequest) (*fractalv1.TranscodeJob, error) {
			req.ItemId = r.PathValue("episode")
			return jobs.GenerateTrickplay(r.Context(), viewer(r), userID(r), episodeCheck(r, req.ItemId), req)
		}))
	rt.Handle("POST", "/v1/episodes/{episode}:generateTrickplay", generate)
	rt.Handle("DELETE", moviePath+"/trickplay", remove(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteTrickplayRequest) (*emptypb.Empty, error) {
			id := r.PathValue("movie")
			return &emptypb.Empty{}, jobs.DeleteTrickplay(r.Context(), id, movie(r, id))
		})))
	rt.Handle("DELETE", "/v1/episodes/{episode}/trickplay", remove(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.DeleteTrickplayRequest) (*emptypb.Empty, error) {
			id := r.PathValue("episode")
			return &emptypb.Empty{}, jobs.DeleteTrickplay(r.Context(), id, episodeCheck(r, id))
		})))

	// DeleteMovieRenditions (#68) and DeleteEpisodeRenditions (#85).
	deleteRenditions := func(pattern, param string, check func(*http.Request, string) func(*sql.Tx) error) {
		rt.Handle("POST", pattern+":deleteRenditions", remove(Unary(WholeBody,
			func(r *http.Request, req *fractalv1.DeleteRenditionsRequest) (*fractalv1.DeleteRenditionsResponse, error) {
				id := r.PathValue(param)
				return jobs.DeleteRenditions(r.Context(), viewer(r), id, check(r, id), req.ProfileIds)
			})))
	}
	deleteRenditions(moviePath, "movie", movie)
	deleteRenditions(episodePath, "episode", func(r *http.Request, _ string) func(*sql.Tx) error { return episode(r) })
	deleteRenditions("/v1/episodes/{episode}", "episode", episodeCheck)
}
