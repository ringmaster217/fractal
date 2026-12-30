package api

// Search (spec section 4.6).

import (
	"net/http"
	"slices"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/search"
)

// registerSearch registers Search (#59) and SearchSuggest (#60).
func registerSearch(rt *Router, opts Options) {
	svc := opts.Search
	read := Require(opts.Auth, fractalv1.Permission_LIBRARY_READ)

	rt.Handle("GET", "/v1:search", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.SearchRequest) (*fractalv1.SearchResponse, error) {
			q := search.Query{Text: req.Query, Types: req.Types, MaxPerType: int(req.MaxPerType), View: fractalv1.CatalogView_BASIC}
			if slices.Contains(q.Types, fractalv1.SearchResult_RESULT_TYPE_UNSPECIFIED) {
				return nil, apierr.InvalidField("types", "names no type of result")
			}
			if q.MaxPerType < 0 {
				return nil, apierr.InvalidField("maxPerType", "must not be negative")
			}
			if req.View != 0 {
				q.View = req.View
			}
			var page search.Page
			var err error
			if q.Size, err = PageSize(req.PageSize); err != nil {
				return nil, err
			}
			if err := DecodePageToken(r, req.PageToken, &page); err != nil {
				return nil, err
			}
			if q.Filter, err = search.Filters(req.Filter); err != nil {
				return nil, err
			}
			res, next, err := svc.Search(r.Context(), viewer(r), q, page)
			if err != nil || next == nil {
				return res, err
			}
			res.NextPageToken, err = EncodePageToken(r, next)
			return res, err
		})))

	rt.Handle("GET", "/v1:searchSuggest", read(Unary(NoBody,
		func(r *http.Request, req *fractalv1.SearchSuggestRequest) (*fractalv1.SearchSuggestResponse, error) {
			return svc.Suggest(r.Context(), viewer(r), req.Query, int(req.Limit))
		})))
}
