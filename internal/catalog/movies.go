package catalog

// Movies (spec section 4.4), and what the other catalog reads share with them.

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// ListQuery is what a list method was asked for, compiled against its schema.
type ListQuery struct {
	Filter filter.SQL
	Order  filter.Order
	After  filter.Cursor
	Size   int
	View   fractalv1.CatalogView
}

func full(view fractalv1.CatalogView) bool { return view == fractalv1.CatalogView_FULL }

// jsonList is the argument of "IN (SELECT value FROM json_each(?))".
func jsonList(values []string) string {
	b, err := json.Marshal(values)
	if err != nil || values == nil {
		return "[]"
	}
	return string(b)
}

func parseList(s string) ([]string, error) {
	var out []string
	err := json.Unmarshal([]byte(s), &out)
	return out, err
}

func timestamp(us int64) *timestamppb.Timestamp { return timestamppb.New(time.UnixMicro(us)) }

func entityTag(id string, created, revision int64) string {
	return codec.ETag(id, strconv.FormatInt(created, 10), strconv.FormatInt(revision, 10))
}

// listPage reads a page and how many rows there are in all, in one
// transaction, so that they agree.
func listPage[T any](ctx context.Context, q store.Querier, query store.Query, after filter.Cursor, size int,
	scan func(store.Scanner) (T, error),
) ([]T, *filter.Cursor, int, error) {
	rows, next, err := store.Page(ctx, q, query, after, size, scan)
	if err != nil {
		return nil, nil, 0, err
	}
	total, err := store.Count(ctx, q, query)
	return rows, next, total, err
}

func collect[T any](ctx context.Context, q store.Querier, query string, args []any, scan func(store.Scanner) (T, error)) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// itemColumns are those of items, for a movie or an episode.
const itemColumns = "i.library_id, i.file_path, i.file_size, i.file_mtime, i.source, i.playback_state, " +
	"i.revision, i.create_time, i.update_time"

type itemScan struct {
	libraryID, path, source   string
	size, mtime               int64
	playback                  int32
	revision, created, update int64
}

func (s *itemScan) dest() []any {
	return []any{&s.libraryID, &s.path, &s.size, &s.mtime, &s.source, &s.playback, &s.revision, &s.created, &s.update}
}

// media returns the source and playback messages of an item.
func (s *itemScan) media(view fractalv1.CatalogView) (*fractalv1.MediaSource, *fractalv1.PlaybackInfo, error) {
	source := &fractalv1.MediaSource{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(s.source), source); err != nil {
		return nil, nil, err
	}
	source.LibraryId, source.FilePath, source.SizeBytes, source.FileMtime = s.libraryID, s.path, s.size, timestamp(s.mtime)
	playback := &fractalv1.PlaybackInfo{
		State:       fractalv1.PlaybackInfo_State(s.playback),
		Duration:    source.Duration,
		HasChapters: len(source.Chapters) > 0,
	}
	if !full(view) {
		source.Chapters, source.Subtitles = nil, nil
	}
	return source, playback, nil
}

func runtime(v sql.NullInt64) *durationpb.Duration { return store.Duration(v) }

const movieColumns = "m.id, m.title, m.sort_title, m.original_title, m.overview, m.tagline, m.release_date, m.runtime, " +
	"m.genres, m.studios, m.content_rating, m.tmdb_id, m.imdb_id, m.metadata_state, m.metadata_locked, " + itemColumns

const movieTables = "movies m JOIN items i ON i.id = m.id"

// movieFrom is what a ListMovies filter is applied to: the movies and what the
// viewer has watched of them.
func movieFrom(v Viewer) filter.SQL {
	return filter.SQL{Text: movieTables + " LEFT JOIN watch_states w ON w.item_id = m.id AND w.user_id = ?", Args: []any{v.UserID}}
}

func movieScanner(view fractalv1.CatalogView) func(store.Scanner) (*fractalv1.Movie, error) {
	return func(sc store.Scanner) (*fractalv1.Movie, error) {
		var (
			m               fractalv1.Movie
			released        sql.NullString
			length          sql.NullInt64
			genres, studios string
			metadata        int32
			item            itemScan
		)
		dest := append([]any{
			&m.Id, &m.Title, &m.SortTitle, &m.OriginalTitle, &m.Overview, &m.Tagline, &released, &length,
			&genres, &studios, &m.ContentRating, &m.TmdbId, &m.ImdbId, &metadata, &m.MetadataLocked,
		}, item.dest()...)
		if err := sc.Scan(dest...); err != nil {
			return nil, err
		}
		var err error
		if m.Genres, err = parseList(genres); err != nil {
			return nil, err
		}
		if m.Studios, err = parseList(studios); err != nil {
			return nil, err
		}
		if m.Source, m.Playback, err = item.media(view); err != nil {
			return nil, err
		}
		m.ReleaseDate, m.Runtime = store.Date(released), runtime(length)
		m.MetadataState = fractalv1.MetadataState(metadata)
		m.CreateTime, m.UpdateTime = timestamp(item.created), timestamp(item.update)
		m.Etag = entityTag(m.Id, item.created, item.revision)
		return &m, nil
	}
}

// visibleItems is the condition that i is an item the viewer may see.
func visibleItems(v Viewer) filter.SQL {
	return filter.And(filter.SQL{Text: "i.missing_since IS NULL"}, v.Libraries("i.library_id"))
}

// fillMovies adds what a row does not hold: the images, and in the full view
// the credits.
func fillMovies(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, movies []*fractalv1.Movie) error {
	if len(movies) == 0 {
		return nil
	}
	ids := make([]string, len(movies))
	for i, m := range movies {
		ids[i] = m.Id
	}
	sets, err := images.Load(ctx, q, ids, full(view))
	if err != nil {
		return err
	}
	playback := make(map[string]*fractalv1.PlaybackInfo, len(movies))
	for _, m := range movies {
		m.Images = sets[m.Id]
		playback[m.Id] = m.Playback
	}
	streams, err := fillPlayback(ctx, q, "/v1/movies/", playback)
	if err != nil {
		return err
	}
	if v.wantsState() {
		states, err := watchStates(ctx, q, v, ids)
		if err != nil {
			return err
		}
		for _, m := range movies {
			m.UserState = itemState(v, states, m.Id, kindMovie, m.Source.GetDuration())
		}
	}
	if !full(view) {
		return nil
	}
	for _, m := range movies {
		streams.markExtracted(m.Id, m.Source)
	}
	credits, err := itemCredits(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, m := range movies {
		m.Cast, m.Crew = credits[m.Id].cast, credits[m.Id].crew
	}
	return nil
}

// loadMovies returns those of the movies that the viewer may see, by ID.
func loadMovies(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, ids []string) (map[string]*fractalv1.Movie, error) {
	where := filter.And(filter.SQL{Text: "m.id IN (SELECT value FROM json_each(?))", Args: []any{jsonList(ids)}}, visibleItems(v))
	rows, err := collect(ctx, q, "SELECT "+movieColumns+" FROM "+movieTables+" WHERE "+where.Text, where.Args, movieScanner(view))
	if err != nil {
		return nil, err
	}
	if err := fillMovies(ctx, q, v, view, rows); err != nil {
		return nil, err
	}
	out := make(map[string]*fractalv1.Movie, len(rows))
	for _, m := range rows {
		out[m.Id] = m
	}
	return out, nil
}

func errMovieNotFound(id string) error { return apierr.NotFound("movie %q not found", id) }

func movie(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, id string) (*fractalv1.Movie, error) {
	found, err := loadMovies(ctx, q, v, view, []string{id})
	if err != nil {
		return nil, err
	}
	if m := found[id]; m != nil {
		return m, nil
	}
	return nil, errMovieNotFound(id)
}

// read runs fn in one read transaction.
func read[T any](ctx context.Context, s *Service, fn func(*sql.Tx) (T, error)) (T, error) {
	var out T
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	if err != nil {
		var zero T
		return zero, internal(err)
	}
	return out, nil
}

// GetMovie returns a movie that the viewer may see, or NOT_FOUND.
func (s *Service) GetMovie(ctx context.Context, v Viewer, id string, view fractalv1.CatalogView) (*fractalv1.Movie, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.Movie, error) { return movie(ctx, tx, v, view, id) })
}

// maxBatch is the most IDs a batch method takes.
const maxBatch = 1000

// BatchGetMovies returns the movies in the order asked for, or NOT_FOUND if
// the viewer may not see one of them.
func (s *Service) BatchGetMovies(ctx context.Context, v Viewer, ids []string, view fractalv1.CatalogView) ([]*fractalv1.Movie, error) {
	if len(ids) == 0 || len(ids) > maxBatch {
		return nil, apierr.InvalidField("ids", "must hold 1 to %d IDs", maxBatch)
	}
	return read(ctx, s, func(tx *sql.Tx) ([]*fractalv1.Movie, error) {
		found, err := loadMovies(ctx, tx, v, view, ids)
		if err != nil {
			return nil, err
		}
		out := make([]*fractalv1.Movie, len(ids))
		for i, id := range ids {
			if out[i] = found[id]; out[i] == nil {
				return nil, errMovieNotFound(id)
			}
		}
		return out, nil
	})
}

// listMovies is ListMovies on q. The number of queries does not depend on the
// number of movies.
func listMovies(ctx context.Context, q store.Querier, v Viewer, in ListQuery) ([]*fractalv1.Movie, *filter.Cursor, int, error) {
	rows, next, total, err := listPage(ctx, q, store.Query{
		Select: filter.SQL{Text: movieColumns},
		From:   movieFrom(v),
		Where:  []filter.SQL{visibleItems(v), in.Filter},
		Order:  in.Order,
	}, in.After, in.Size, movieScanner(in.View))
	if err != nil {
		return nil, nil, 0, err
	}
	return rows, next, total, fillMovies(ctx, q, v, in.View, rows)
}

// ListMovies returns a page of the movies that the viewer may see.
func (s *Service) ListMovies(ctx context.Context, v Viewer, in ListQuery) (
	rows []*fractalv1.Movie, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, next, total, err = listMovies(ctx, tx, v, in)
		return err
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}
