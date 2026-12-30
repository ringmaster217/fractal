package api

import (
	"net/http"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// pagedRequest is what every list request has.
type pagedRequest interface {
	proto.Message
	GetPageSize() int32
	GetPageToken() string
}

type listRequest interface {
	pagedRequest
	GetFilter() string
	GetOrderBy() string
}

// listQuery compiles the parameters of a list method against its schema.
func listQuery(r *http.Request, schema *filter.Schema, req listRequest) (q catalog.ListQuery, err error) {
	if q.Size, q.After, err = pageRequest(r, req.GetPageSize(), req.GetPageToken()); err != nil {
		return q, err
	}
	if q.Filter, err = schema.Filter(req.GetFilter()); err != nil {
		return q, err
	}
	if q.Order, err = schema.Order(req.GetOrderBy()); err != nil {
		return q, err
	}
	q.View = fractalv1.CatalogView_BASIC
	if v, ok := req.(interface{ GetView() fractalv1.CatalogView }); ok && v.GetView() != 0 {
		q.View = v.GetView()
	}
	return q, nil
}

// getView is the view of a get method, which is FULL unless asked otherwise.
func getView(v fractalv1.CatalogView) fractalv1.CatalogView {
	if v == fractalv1.CatalogView_CATALOG_VIEW_UNSPECIFIED {
		return fractalv1.CatalogView_FULL
	}
	return v
}

// registerCatalog registers the catalog methods #61-#66, #69-#73, #75-#77,
// #79-#83 and #86-#89.
func registerCatalog(rt *Router, opts Options) {
	registerMovies(rt, opts)
	registerShows(rt, opts)
	registerEpisodes(rt, opts)
	registerPeople(rt, opts)
}

// registerMovies registers GetMovie (#61), ListMovies (#62), BatchGetMovies
// (#63), UpdateMovie (#64), DeleteMovie (#65) and RefreshMovieMetadata (#66).
func registerMovies(rt *Router, opts Options) {
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	remove := Require(opts.Auth, fractalv1.Permission_MEDIA_DELETE)

	rt.Handle("GET", "/v1/movies/{movie}", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.GetMovieRequest) (*fractalv1.Movie, error) {
			return svc.GetMovie(r.Context(), viewer(r), r.PathValue("movie"), getView(req.View))
		})))

	rt.Handle("GET", "/v1/movies/{movie}/trickplay", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetTrickplayRequest) (*fractalv1.TrickplayInfo, error) {
			return svc.GetTrickplay(r.Context(), viewer(r), r.PathValue("movie"), true)
		})))

	rt.Handle("GET", "/v1/movies", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListMoviesRequest) (*fractalv1.ListMoviesResponse, error) {
			q, err := listQuery(r, catalog.MovieListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListMovies(r.Context(), viewer(r), q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListMoviesResponse{Movies: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("GET", "/v1/movies:batchGet", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.BatchGetMoviesRequest) (*fractalv1.BatchGetMoviesResponse, error) {
			view := req.View
			if view == fractalv1.CatalogView_CATALOG_VIEW_UNSPECIFIED {
				view = fractalv1.CatalogView_BASIC
			}
			movies, err := svc.BatchGetMovies(r.Context(), viewer(r), req.Ids, view)
			if err != nil {
				return nil, err
			}
			return &fractalv1.BatchGetMoviesResponse{Movies: movies}, nil
		})))

	rt.Handle("PATCH", "/v1/movies/{movie}", edit(Unary("movie",
		func(r *http.Request, req *fractalv1.UpdateMovieRequest) (*fractalv1.Movie, error) {
			return svc.UpdateMovie(r.Context(), viewer(r), r.PathValue("movie"), req.Movie, req.UpdateMask)
		})))

	rt.Handle("POST", "/v1/movies/{movie}:refreshMetadata", edit(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.RefreshMetadataRequest) (*fractalv1.Operation, error) {
			return svc.RefreshMovie(r.Context(), viewer(r), auth.FromContext(r.Context()).UserID, r.PathValue("movie"))
		})))

	rt.Handle("DELETE", "/v1/movies/{movie}", remove(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteMovieRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeleteMovie(r.Context(), viewer(r), r.PathValue("movie"), req.Etag)
		})))
}

// registerShows registers GetTvShow (#69), ListTvShows (#70), UpdateTvShow
// (#71), DeleteTvShow (#72), RefreshTvShowMetadata (#73), GetSeason (#75),
// ListSeasons (#76) and UpdateSeason (#77).
func registerShows(rt *Router, opts Options) {
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	remove := Require(opts.Auth, fractalv1.Permission_MEDIA_DELETE)

	rt.Handle("GET", "/v1/tvShows/{tvShow}", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.GetTvShowRequest) (*fractalv1.TvShow, error) {
			return svc.GetTvShow(r.Context(), viewer(r), r.PathValue("tvShow"), getView(req.View))
		})))

	rt.Handle("GET", "/v1/tvShows", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListTvShowsRequest) (*fractalv1.ListTvShowsResponse, error) {
			q, err := listQuery(r, catalog.TvShowListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListTvShows(r.Context(), viewer(r), q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListTvShowsResponse{TvShows: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/tvShows/{tvShow}", edit(Unary("tv_show",
		func(r *http.Request, req *fractalv1.UpdateTvShowRequest) (*fractalv1.TvShow, error) {
			return svc.UpdateTvShow(r.Context(), viewer(r), r.PathValue("tvShow"), req.TvShow, req.UpdateMask)
		})))

	rt.Handle("POST", "/v1/tvShows/{tvShow}:refreshMetadata", edit(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.RefreshMetadataRequest) (*fractalv1.Operation, error) {
			return svc.RefreshTvShow(r.Context(), viewer(r), auth.FromContext(r.Context()).UserID, r.PathValue("tvShow"))
		})))

	rt.Handle("DELETE", "/v1/tvShows/{tvShow}", remove(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteTvShowRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeleteTvShow(r.Context(), viewer(r), r.PathValue("tvShow"), req.Etag)
		})))

	rt.Handle("GET", "/v1/tvShows/{tvShow}/seasons/{season}", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.GetSeasonRequest) (*fractalv1.Season, error) {
			return svc.GetSeason(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"), getView(req.View))
		})))

	rt.Handle("GET", "/v1/tvShows/{tvShow}/seasons", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListSeasonsRequest) (*fractalv1.ListSeasonsResponse, error) {
			q, err := listQuery(r, catalog.SeasonListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListSeasons(r.Context(), viewer(r), r.PathValue("tvShow"), q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListSeasonsResponse{Seasons: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/tvShows/{tvShow}/seasons/{season}", edit(Unary("season",
		func(r *http.Request, req *fractalv1.UpdateSeasonRequest) (*fractalv1.Season, error) {
			return svc.UpdateSeason(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"), req.Season, req.UpdateMask)
		})))
}

// registerEpisodes registers GetEpisode (#79) and its alias (#80),
// ListEpisodes (#81), UpdateEpisode (#82) and DeleteEpisode (#83).
func registerEpisodes(rt *Router, opts Options) {
	const collection = "/v1/tvShows/{tvShow}/seasons/{season}/episodes"
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	remove := Require(opts.Auth, fractalv1.Permission_MEDIA_DELETE)

	get := read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.GetEpisodeRequest) (*fractalv1.Episode, error) {
			// Both parents are absent on the alias.
			return svc.GetEpisode(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"),
				r.PathValue("episode"), getView(req.View))
		}))
	rt.Handle("GET", collection+"/{episode}", get)
	rt.Handle("GET", "/v1/episodes/{episode}", get)

	rt.Handle("GET", "/v1/episodes/{episode}/trickplay", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetTrickplayRequest) (*fractalv1.TrickplayInfo, error) {
			return svc.GetTrickplay(r.Context(), viewer(r), r.PathValue("episode"), false)
		})))

	rt.Handle("GET", collection, read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListEpisodesRequest) (*fractalv1.ListEpisodesResponse, error) {
			q, err := listQuery(r, catalog.EpisodeListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListEpisodes(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"), q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListEpisodesResponse{Episodes: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", collection+"/{episode}", edit(Unary("episode",
		func(r *http.Request, req *fractalv1.UpdateEpisodeRequest) (*fractalv1.Episode, error) {
			return svc.UpdateEpisode(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"),
				r.PathValue("episode"), req.Episode, req.UpdateMask)
		})))

	rt.Handle("DELETE", collection+"/{episode}", remove(Unary(NoBody,
		func(r *http.Request, req *fractalv1.DeleteEpisodeRequest) (*emptypb.Empty, error) {
			return &emptypb.Empty{}, svc.DeleteEpisode(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"),
				r.PathValue("episode"), req.Etag)
		})))
}

// registerPeople registers GetPerson (#86), ListPeople (#87), UpdatePerson
// (#88) and ListPersonCredits (#89).
func registerPeople(rt *Router, opts Options) {
	svc := opts.Catalog
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)

	rt.Handle("GET", "/v1/people/{person}", read(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.GetPersonRequest) (*fractalv1.Person, error) {
			return svc.GetPerson(r.Context(), viewer(r), r.PathValue("person"))
		})))

	rt.Handle("GET", "/v1/people", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListPeopleRequest) (*fractalv1.ListPeopleResponse, error) {
			q, err := listQuery(r, catalog.PersonListSchema, req)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListPeople(r.Context(), viewer(r), q)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListPeopleResponse{People: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))

	rt.Handle("PATCH", "/v1/people/{person}", edit(Unary("person",
		func(r *http.Request, req *fractalv1.UpdatePersonRequest) (*fractalv1.Person, error) {
			return svc.UpdatePerson(r.Context(), viewer(r), r.PathValue("person"), req.Person, req.UpdateMask)
		})))

	rt.Handle("GET", "/v1/people/{person}/credits", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.ListPersonCreditsRequest) (*fractalv1.ListPersonCreditsResponse, error) {
			size, after, err := pageRequest(r, req.PageSize, req.PageToken)
			if err != nil {
				return nil, err
			}
			rows, next, total, err := svc.ListPersonCredits(r.Context(), viewer(r), r.PathValue("person"), after, size)
			if err != nil {
				return nil, err
			}
			resp := &fractalv1.ListPersonCreditsResponse{Credits: rows, TotalSize: proto.Int32(int32(total))}
			resp.NextPageToken, err = nextPageToken(r, next)
			return resp, err
		})))
}
