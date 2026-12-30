package catalog

// Reading titles of several kinds at once, for search results.

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Refs names titles, seasons and people.
type Refs struct {
	Movies, Shows, Episodes, People []string
	Seasons                         []SeasonRef
}

// SeasonRef names a season.
type SeasonRef struct{ Show, Season string }

// Found is those of the Refs that the viewer may see.
type Found struct {
	Movies   map[string]*fractalv1.Movie
	Shows    map[string]*fractalv1.TvShow
	Episodes map[string]*fractalv1.Episode
	People   map[string]*fractalv1.Person
	Seasons  map[SeasonRef]*fractalv1.Season
}

// Lookup reads in one transaction what of refs the viewer may see.
func (s *Service) Lookup(ctx context.Context, v Viewer, view fractalv1.CatalogView, refs Refs) (*Found, error) {
	return read(ctx, s, func(tx *sql.Tx) (*Found, error) {
		out := &Found{People: map[string]*fractalv1.Person{}, Seasons: map[SeasonRef]*fractalv1.Season{}}
		var err error
		if out.Movies, err = loadMovies(ctx, tx, v, view, refs.Movies); err != nil {
			return nil, err
		}
		if out.Shows, err = loadShows(ctx, tx, v, view, refs.Shows); err != nil {
			return nil, err
		}
		if out.Episodes, err = loadEpisodes(ctx, tx, v, view, refs.Episodes); err != nil {
			return nil, err
		}
		gone := func(err error) bool {
			var e *apierr.Error
			return errors.As(err, &e) && e.HTTPStatus() == 404
		}
		for _, ref := range refs.Seasons {
			found, err := season(ctx, tx, v, view, ref.Show, ref.Season)
			switch {
			case err == nil:
				out.Seasons[ref] = found
			case !gone(err):
				return nil, err
			}
		}
		for _, id := range refs.People {
			found, err := person(ctx, tx, v, id)
			switch {
			case err == nil:
				out.People[id] = found
			case !gone(err):
				return nil, err
			}
		}
		return out, nil
	})
}
