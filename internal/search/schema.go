package search

// The filter of a search, applied to what matched (spec section 4.6).

import "github.com/ringmaster217/fractal/internal/filter"

// filterSource is how one type of result is filtered: what to select its keys
// from, and where the fields are.
type filterSource struct {
	key, from string
	schema    *filter.Schema
}

func source(key, from, title, released, genres, rating string) filterSource {
	list := filter.Field{Column: "g.value", Type: filter.String, List: &filter.List{From: "json_each(" + genres + ") AS g"}}
	return filterSource{key: key, from: from, schema: &filter.Schema{
		Fields: map[string]filter.Field{
			"title":         {Column: title, Type: filter.String},
			"releaseDate":   {Column: released, Type: filter.Date},
			"genres":        list,
			"contentRating": {Column: rating, Type: filter.String},
		},
		Key: []string{key},
	}}
}

var filterSources = map[resultType]filterSource{
	typeMovie: source("m.id", "movies m", "m.title", "m.release_date", "m.genres", "m.content_rating"),
	typeShow:  source("s.id", "tv_shows s", "s.title", "s.first_air_date", "s.genres", "s.content_rating"),
	typeSeason: source("sn.tv_show_id || '/' || sn.season_number", "seasons sn JOIN tv_shows s ON s.id = sn.tv_show_id",
		"sn.title", "sn.air_date", "s.genres", "s.content_rating"),
	typeEpisode: source("e.id", "episodes e JOIN tv_shows s ON s.id = e.tv_show_id",
		"e.title", "e.air_date", "s.genres", "s.content_rating"),
	typePerson: source("p.id", "people p", "p.name", "NULL", "'[]'", "''"),
}

// Filters compiles a search's filter for each type of result.
func Filters(expr string) (map[resultType]filter.SQL, error) {
	out := map[resultType]filter.SQL{}
	if expr == "" {
		return out, nil
	}
	for kind, s := range filterSources {
		compiled, err := s.schema.Filter(expr)
		if err != nil {
			return nil, err
		}
		out[kind] = compiled
	}
	return out, nil
}
