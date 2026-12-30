package catalog

import (
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The fields the list methods filter and sort by. Sort titles are compared
// without regard to case. userState is the viewer's: its queries join
// watch_states, as movieFrom and episodeFrom do.

func text(column string) filter.Field { return filter.Field{Column: column, Type: filter.String} }

func sorted(column, sortColumn string, typ filter.Type, notNull bool) filter.Field {
	return filter.Field{Column: column, Type: typ, Sortable: true, SortColumn: sortColumn, NotNull: notNull}
}

func title(column string) filter.Field {
	return sorted(column, column+" COLLATE NOCASE", filter.String, true)
}

func list(column string) filter.Field {
	return filter.Field{Column: "j.value", Type: filter.String, List: &filter.List{From: "json_each(" + column + ") AS j"}}
}

func credited(where string) filter.Field {
	return filter.Field{Column: "c.person_id", Type: filter.String, List: &filter.List{From: "credits AS c", Where: where, Member: true}}
}

// The source's video codec, and the dynamic ranges an item's renditions keep.
var (
	sourceCodec = filter.Field{Column: "coalesce(json_extract(i.source, '$.video.codec'), '')", Type: filter.String}
	ranges      = filter.Field{Column: "json_extract(r.info, '$.dynamicRange')", Type: filter.String,
		List: &filter.List{From: "renditions AS r", Where: "r.item_id = i.id AND r.kind = 1"}}
)

var metadataState = filter.Field{Type: filter.Enum, Enum: fractalv1.MetadataState(0).Descriptor()}

func state(column string) filter.Field {
	f := metadataState
	f.Column = column
	return f
}

// MovieListSchema is what ListMovies filters and sorts by.
var MovieListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"title":                  title("m.title"),
		"sortTitle":              title("m.sort_title"),
		"originalTitle":          text("m.original_title"),
		"releaseDate":            sorted("m.release_date", "", filter.Date, false),
		"runtime":                sorted("m.runtime", "", filter.Duration, false),
		"genres":                 list("m.genres"),
		"studios":                list("m.studios"),
		"contentRating":          sorted("m.content_rating", "", filter.String, true),
		"tmdbId":                 {Column: "m.tmdb_id", Type: filter.Int},
		"imdbId":                 text("m.imdb_id"),
		"metadataState":          state("m.metadata_state"),
		"source.libraryId":       text("i.library_id"),
		"playback.state":         {Column: "i.playback_state", Type: filter.Enum, Enum: fractalv1.PlaybackInfo_State(0).Descriptor()},
		"playback.dynamicRanges": ranges,
		"source.video.codec":     sourceCodec,
		"cast.personId":          credited("c.item_id = m.id AND c.credit_type = 1"),
		"crew.personId":          credited("c.item_id = m.id AND c.credit_type = 2"),
		"userState.played":       {Column: "coalesce(w.played, 0)", Type: filter.Bool, NotNull: true},
		"createTime":             sorted("i.create_time", "", filter.Timestamp, true),
		"updateTime":             sorted("i.update_time", "", filter.Timestamp, true),
	},
	Key:          []string{"m.id"},
	DefaultOrder: "sortTitle",
}

// TvShowListSchema is what ListTvShows filters and sorts by.
var TvShowListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"title":                           title("s.title"),
		"sortTitle":                       title("s.sort_title"),
		"firstAirDate":                    sorted("s.first_air_date", "", filter.Date, false),
		"lastAirDate":                     sorted("s.last_air_date", "", filter.Date, false),
		"status":                          {Column: "s.status", Type: filter.Enum, Enum: fractalv1.TvShow_Status(0).Descriptor()},
		"genres":                          list("s.genres"),
		"networks":                        list("s.networks"),
		"contentRating":                   sorted("s.content_rating", "", filter.String, true),
		"tmdbId":                          {Column: "s.tmdb_id", Type: filter.Int},
		"userState.unwatchedEpisodeCount": {Column: "coalesce(u.unwatched, 0)", Type: filter.Int, NotNull: true},
		"tvdbId":                          text("s.tvdb_id"),
		"cast.personId":                   credited("c.tv_show_id = s.id AND c.season_number IS NULL AND c.credit_type = 1"),
		"crew.personId":                   credited("c.tv_show_id = s.id AND c.season_number IS NULL AND c.credit_type = 2"),
		"createTime":                      sorted("s.create_time", "", filter.Timestamp, true),
		"updateTime":                      sorted("s.update_time", "", filter.Timestamp, true),
	},
	Key:          []string{"s.id"},
	DefaultOrder: "sortTitle",
}

// SeasonListSchema is what ListSeasons filters and sorts by. The key orders a
// listing of several shows by show.
var SeasonListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"seasonNumber": sorted("sn.season_number", "", filter.Int, true),
		"title":        title("sn.title"),
		"airDate":      sorted("sn.air_date", "", filter.Date, false),
	},
	Key: []string{"s.sort_title COLLATE NOCASE", "sn.tv_show_id", "sn.season_number"},
}

// EpisodeListSchema is what ListEpisodes filters and sorts by.
var EpisodeListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"seasonNumber":           sorted("e.season_number", "", filter.Int, true),
		"episodeNumber":          sorted("e.episode_number", "", filter.Int, true),
		"title":                  title("e.title"),
		"airDate":                sorted("e.air_date", "", filter.Date, false),
		"runtime":                sorted("e.runtime", "", filter.Duration, false),
		"metadataState":          state("e.metadata_state"),
		"source.libraryId":       text("i.library_id"),
		"playback.state":         {Column: "i.playback_state", Type: filter.Enum, Enum: fractalv1.PlaybackInfo_State(0).Descriptor()},
		"playback.dynamicRanges": ranges,
		"source.video.codec":     sourceCodec,
		"userState.played":       {Column: "coalesce(w.played, 0)", Type: filter.Bool, NotNull: true},
		"createTime":             sorted("i.create_time", "", filter.Timestamp, true),
		"updateTime":             sorted("i.update_time", "", filter.Timestamp, true),
	},
	Key: []string{"s.sort_title COLLATE NOCASE", "e.tv_show_id", "e.season_number", "e.episode_number", "e.id"},
}

// PersonListSchema is what ListPeople filters and sorts by.
var PersonListSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"name":               title("p.name"),
		"sortName":           title("p.sort_name"),
		"knownForDepartment": sorted("p.known_for_department", "", filter.String, true),
		"birthDate":          sorted("p.birth_date", "", filter.Date, false),
		"tmdbId":             {Column: "p.tmdb_id", Type: filter.Int},
		"imdbId":             text("p.imdb_id"),
	},
	Key:          []string{"p.id"},
	DefaultOrder: "sortName",
}

// personCreditSchema orders a person's credits, newest first.
var personCreditSchema = &filter.Schema{
	Fields: map[string]filter.Field{
		"date": sorted("coalesce(m.release_date, e.air_date, s.first_air_date, '')", "", filter.Date, true),
	},
	Key:          []string{"c.credit_id"},
	DefaultOrder: "date desc",
}
