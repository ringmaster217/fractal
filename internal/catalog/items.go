package catalog

// What the rest of the server asks about items: movies and episodes as the
// thing that is transcoded and played.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Item is a movie or an episode as far as its file goes.
type Item struct {
	ID        string
	Movie     bool // otherwise an episode
	LibraryID string
	Source    *fractalv1.MediaSource
}

// LoadItem returns an item that the viewer may see, or NOT_FOUND. One whose
// file is missing is not seen.
func LoadItem(ctx context.Context, q store.Querier, v Viewer, id string) (*Item, error) {
	where := filter.And(filter.SQL{Text: "i.id = ?", Args: []any{id}}, visibleItems(v))
	var (
		kind        int
		item        itemScan
		libraryID   string
		path        string
		source      string
		size, mtime int64
	)
	err := q.QueryRowContext(ctx, "SELECT i.kind, i.library_id, i.file_path, i.file_size, i.file_mtime, i.source FROM items i WHERE "+
		where.Text, where.Args...).Scan(&kind, &libraryID, &path, &size, &mtime, &source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, apierr.NotFound("item %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	item.libraryID, item.path, item.size, item.mtime, item.source = libraryID, path, size, mtime, source
	media, _, err := item.media(fractalv1.CatalogView_FULL)
	if err != nil {
		return nil, err
	}
	return &Item{ID: id, Movie: kind == 1, LibraryID: libraryID, Source: media}, nil
}

// Summaries describes items and shows, by ID, whether or not their files are
// there.
func Summaries(ctx context.Context, q store.Querier, ids []string) (map[string]*fractalv1.ItemSummary, error) {
	type row struct {
		id, source, showID string
		out                *fractalv1.ItemSummary
	}
	rows, err := collect(ctx, q, `SELECT i.id, i.kind, i.source, i.file_size, coalesce(m.title, s.title, ''), coalesce(e.title, ''),
		coalesce(e.tv_show_id, ''), coalesce(e.season_number, 0), coalesce(e.episode_number, 0), coalesce(e.end_episode_number, 0)
		FROM items i LEFT JOIN movies m ON m.id = i.id LEFT JOIN episodes e ON e.id = i.id LEFT JOIN tv_shows s ON s.id = e.tv_show_id
		WHERE i.id IN (SELECT value FROM json_each(?))`, []any{jsonList(ids)},
		func(sc store.Scanner) (row, error) {
			r := row{out: &fractalv1.ItemSummary{}}
			var (
				kind, end int32
				episode   string
			)
			if err := sc.Scan(&r.id, &kind, &r.source, &r.out.SourceSizeBytes, &r.out.Title, &episode,
				&r.showID, &r.out.SeasonNumber, &r.out.EpisodeNumber, &end); err != nil {
				return r, err
			}
			r.out.ItemType = fractalv1.ItemSummary_MOVIE
			if kind == 2 {
				r.out.ItemType, r.out.TvShowId = fractalv1.ItemSummary_EPISODE, r.showID
				r.out.Subtitle = fmt.Sprintf("S%02dE%02d", r.out.SeasonNumber, r.out.EpisodeNumber)
				if end > r.out.EpisodeNumber {
					r.out.Subtitle += fmt.Sprintf("-E%02d", end)
				}
				if episode != "" {
					r.out.Subtitle += " · " + episode
				}
			}
			return r, nil
		})
	if err != nil {
		return nil, err
	}
	owners := make([]string, 0, len(rows))
	for _, r := range rows {
		owners = append(owners, r.id)
		if r.showID != "" {
			owners = append(owners, r.showID)
		}
	}
	sets, err := images.Load(ctx, q, owners, false)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*fractalv1.ItemSummary, len(rows))
	for _, r := range rows {
		var source fractalv1.MediaSource
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(r.source), &source); err != nil {
			return nil, err
		}
		r.out.Duration = source.Duration
		if r.showID != "" {
			r.out.Poster = sets[r.showID].GetPoster()
		} else {
			r.out.Poster = sets[r.id].GetPoster()
		}
		out[r.id] = r.out
	}
	// The IDs that are of shows.
	shows, err := collect(ctx, q, "SELECT id, title FROM tv_shows WHERE id IN (SELECT value FROM json_each(?))",
		[]any{jsonList(ids)}, func(sc store.Scanner) (*fractalv1.ItemSummary, error) {
			t := &fractalv1.ItemSummary{ItemType: fractalv1.ItemSummary_TV_SHOW}
			return t, sc.Scan(&t.TvShowId, &t.Title)
		})
	if err != nil || len(shows) == 0 {
		return out, err
	}
	of := make([]string, len(shows))
	for i, t := range shows {
		of[i] = t.TvShowId
	}
	if sets, err = images.Load(ctx, q, of, false); err != nil {
		return nil, err
	}
	for _, t := range shows {
		t.Poster = sets[t.TvShowId].GetPoster()
		out[t.TvShowId] = t
	}
	return out, nil
}

func scanID(sc store.Scanner) (string, error) {
	var v string
	return v, sc.Scan(&v)
}

// MovieIDs returns the movies the viewer may see that match a ListMovies
// filter, in title order.
func MovieIDs(ctx context.Context, q store.Querier, v Viewer, expr string) ([]string, error) {
	cond, err := MovieListSchema.Filter(expr)
	if err != nil {
		return nil, err
	}
	from, where := movieFrom(v), filter.And(visibleItems(v), cond)
	return collect(ctx, q, "SELECT m.id FROM "+from.Text+" WHERE "+where.Text+
		" ORDER BY coalesce(nullif(m.sort_title, ''), m.title) COLLATE NOCASE, m.id", slices.Concat(from.Args, where.Args), scanID)
}

// EpisodeIDs returns the episodes of a show that the viewer may see, in order.
// seasonID, if set, names one season; seasons, if any, the season numbers; expr
// is a ListEpisodes filter.
func EpisodeIDs(ctx context.Context, q store.Querier, v Viewer, showID, seasonID string, seasons []int32, expr string,
) ([]string, error) {
	cond, err := EpisodeListSchema.Filter(expr)
	if err != nil {
		return nil, err
	}
	if _, err := show(ctx, q, v, fractalv1.CatalogView_BASIC, showID); err != nil {
		return nil, err
	}
	if seasonID != "" {
		sn, err := season(ctx, q, v, fractalv1.CatalogView_BASIC, showID, seasonID)
		if err != nil {
			return nil, err
		}
		seasons = []int32{sn.SeasonNumber}
	}
	parts := []filter.SQL{visibleItems(v), {Text: "e.tv_show_id = ?", Args: []any{showID}}, cond}
	if len(seasons) > 0 {
		args := make([]any, len(seasons))
		marks := ""
		for i, n := range seasons {
			args[i] = n
			if i > 0 {
				marks += ", "
			}
			marks += "?"
		}
		parts = append(parts, filter.SQL{Text: "e.season_number IN (" + marks + ")", Args: args})
	}
	from, where := episodeFrom(v), filter.And(parts...)
	return collect(ctx, q, "SELECT e.id FROM "+from.Text+" WHERE "+where.Text+
		" ORDER BY e.season_number, e.episode_number, e.id", slices.Concat(from.Args, where.Args), scanID)
}

// CheckEpisode is NOT_FOUND unless the viewer sees the episode at this path.
func CheckEpisode(ctx context.Context, q store.Querier, v Viewer, showID, seasonID, id string) error {
	_, err := episode(ctx, q, v, fractalv1.CatalogView_BASIC, showID, seasonID, id)
	return err
}

// ItemsFunc is told, in the transaction that does it, what happens to items.
// What it returns, if not nil, runs after the commit.
type ItemsFunc func(ctx context.Context, tx *sql.Tx, itemIDs []string) (after func(context.Context), err error)

// OnDeleting registers fn for items being deleted. Call it, OnMissing and
// OnFileChanged before the service is used.
func (s *Service) OnDeleting(fn ItemsFunc) { s.deleting = append(s.deleting, fn) }

// OnMissing registers fn for items whose files have gone.
func (s *Service) OnMissing(fn ItemsFunc) { s.missing = append(s.missing, fn) }

// OnFileChanged registers fn for items whose files were probed again or came
// back.
func (s *Service) OnFileChanged(fn ItemsFunc) { s.changed = append(s.changed, fn) }

// tell runs hooks, and returns what is to run after the commit.
func tell(ctx context.Context, tx *sql.Tx, hooks []ItemsFunc, ids []string) (func(context.Context), error) {
	var afters []func(context.Context)
	for _, fn := range hooks {
		after, err := fn(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		if after != nil {
			afters = append(afters, after)
		}
	}
	return func(ctx context.Context) {
		for _, after := range afters {
			after(ctx)
		}
	}, nil
}

// deleteItems removes the items that a query selects, telling the hooks. Run
// what it returns after the commit.
func (s *Service) deleteItems(ctx context.Context, tx *sql.Tx, query string, args ...any) (func(context.Context), error) {
	ids, err := collect(ctx, tx, query, args, scanID)
	if err != nil {
		return nil, err
	}
	after, err := tell(ctx, tx, s.deleting, ids)
	if err != nil {
		return nil, err
	}
	if err := exec(ctx, tx, "DELETE FROM items WHERE id IN (SELECT value FROM json_each(?))", jsonList(ids)); err != nil {
		return nil, err
	}
	return after, nil
}

// ItemsChanged announces items whose playback information changed.
func (s *Service) ItemsChanged(ctx context.Context, ids []string) {
	if s.events == nil {
		return
	}
	for _, id := range ids {
		var libraryID string
		err := s.db.Reader().QueryRowContext(context.WithoutCancel(ctx),
			"SELECT library_id FROM items WHERE id = ? AND missing_since IS NULL", id).Scan(&libraryID)
		if err == nil {
			s.itemUpdated(ctx, libraryID, id)
		}
	}
}
