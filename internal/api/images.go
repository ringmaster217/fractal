package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/delivery"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
)

// uploadBody is the most a request carrying an image in base64 may be.
const uploadBody = images.MaxUpload*4/3 + 1<<16

// registerImages registers SetMovieImage (#67), SetTvShowImage (#74),
// SetSeasonImage (#78), SetEpisodeImage (#84), GetImage (#199), and
// GetImageCacheStats (#48), WarmImageCache (#49) and PurgeImageCache (#50).
func registerImages(rt *Router, opts Options) {
	svc, store := opts.Catalog, opts.Images
	edit := Require(opts.Auth, fractalv1.Permission_METADATA_EDIT)
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)
	upload := MaxBody(uploadBody)

	rt.Handle("POST", "/v1/movies/{movie}:setImage", edit(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetImageRequest) (*fractalv1.Movie, error) {
			return svc.SetMovieImage(r.Context(), viewer(r), r.PathValue("movie"), req)
		})), upload)
	rt.Handle("POST", "/v1/tvShows/{tvShow}:setImage", edit(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetImageRequest) (*fractalv1.TvShow, error) {
			return svc.SetTvShowImage(r.Context(), viewer(r), r.PathValue("tvShow"), req)
		})), upload)
	rt.Handle("POST", "/v1/tvShows/{tvShow}/seasons/{season}:setImage", edit(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetImageRequest) (*fractalv1.Season, error) {
			return svc.SetSeasonImage(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"), req)
		})), upload)
	rt.Handle("POST", "/v1/tvShows/{tvShow}/seasons/{season}/episodes/{episode}:setImage", edit(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.SetImageRequest) (*fractalv1.Episode, error) {
			return svc.SetEpisodeImage(r.Context(), viewer(r), r.PathValue("tvShow"), r.PathValue("season"), r.PathValue("episode"), req)
		})), upload)

	rt.Handle("GET", "/v1/images/{image}", getImage(opts), Bare())

	rt.Handle("GET", "/v1/imageCache", manage(Unary(NoBody,
		func(r *http.Request, _ *fractalv1.ImageCacheStats) (*fractalv1.ImageCacheStats, error) {
			return store.Stats(r.Context())
		})))

	rt.Handle("POST", "/v1/imageCache:warm", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.WarmImageCacheRequest) (*fractalv1.Operation, error) {
			if err := checkImageTypes(req.Types); err != nil {
				return nil, err
			}
			for _, id := range req.LibraryIds {
				if _, err := svc.GetLibrary(r.Context(), viewer(r), id); err != nil {
					return nil, apierr.InvalidField("libraryIds", "%q is not a library", id)
				}
			}
			return warmImageCache(r.Context(), opts, auth.FromContext(r.Context()).UserID, req)
		})))

	rt.Handle("POST", "/v1/imageCache:purge", manage(Unary(WholeBody,
		func(r *http.Request, req *fractalv1.PurgeImageCacheRequest) (*fractalv1.PurgeImageCacheResponse, error) {
			if err := checkImageTypes(req.Types); err != nil {
				return nil, err
			}
			count, freed, err := store.Purge(r.Context(), req.Types, req.FailedOnly)
			if err != nil {
				return nil, err
			}
			return &fractalv1.PurgeImageCacheResponse{PurgedCount: int32(count), FreedBytes: freed}, nil
		})))
}

func checkImageTypes(types []fractalv1.Image_Type) error {
	for _, t := range types {
		if _, ok := fractalv1.Image_Type_name[int32(t)]; !ok || t == fractalv1.Image_TYPE_UNSPECIFIED {
			return apierr.InvalidField("types", "%d is not an image type", t)
		}
	}
	return nil
}

type warmOp = operation.Op[*fractalv1.WarmImageCacheMetadata]

func warmImageCache(ctx context.Context, opts Options, owner string, req *fractalv1.WarmImageCacheRequest) (*fractalv1.Operation, error) {
	libraries, types := slices.Clone(req.LibraryIds), slices.Clone(req.Types)
	return operation.Start(ctx, opts.Operations, owner, &fractalv1.WarmImageCacheMetadata{},
		func(ctx context.Context, op *warmOp) (*fractalv1.WarmImageCacheResponse, error) {
			var out fractalv1.WarmImageCacheResponse
			err := opts.Images.Warm(ctx, libraries, types, func(total, cached, failed int) {
				out.CachedCount, out.FailedCount = int32(cached), int32(failed)
				op.Update(func(m *fractalv1.WarmImageCacheMetadata) {
					m.TotalCount, m.CachedCount, m.FailedCount = int32(total), int32(cached), int32(failed)
				})
			})
			if err != nil {
				return nil, err
			}
			return proto.CloneOf(&out), nil
		})
}

// imageSize is the width that "size" asks for; 0 is the original.
func imageSize(s string) (int, bool) {
	if s == "" || s == "original" {
		return 0, true
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "w"))
	return n, err == nil && strings.HasPrefix(s, "w") && slices.Contains(images.Sizes, n)
}

// getImage serves an image's bytes (spec section 10.4). Its errors are a bare
// status.
func getImage(opts Options) HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		anonymous := opts.Settings.Current().GetImageCache().GetAllowAnonymousImages()
		if !anonymous {
			header := r.Header.Get("Authorization")
			// A delivery token may also come with the URL, as for media.
			if token := r.URL.Query().Get("token"); header == "" && strings.HasPrefix(token, delivery.TokenPrefix) {
				header = "Bearer " + token
			}
			p, err := opts.Auth.Authenticate(r.Context(), header)
			if err != nil {
				return err
			}
			if p.Plane != auth.PlaneUser && p.Plane != auth.PlaneDelivery {
				return apierr.PermissionDenied("this credential cannot be used here")
			}
		}
		width, ok := imageSize(r.URL.Query().Get("size"))
		if !ok {
			return apierr.InvalidField("size", "is not one of the sizes")
		}
		content, err := opts.Images.Open(r.Context(), r.PathValue("image"), width)
		switch {
		case errors.Is(err, images.ErrNotFound):
			return apierr.NotFound("no such image")
		case errors.Is(err, images.ErrPending):
			w.Header().Set("Retry-After", "2")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusAccepted)
			return nil
		case err != nil:
			return err
		}
		defer func() { _ = content.Close() }()
		// An ID names its bytes, so they never change.
		cache := "public, max-age=31536000, immutable"
		if !anonymous {
			cache = "private, max-age=31536000, immutable"
		}
		h := w.Header()
		h.Set("Cache-Control", cache)
		h.Set("Content-Type", content.Type)
		h.Set("ETag", content.ETag)
		h.Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "", content.ModTime, content)
		return nil
	}
}
