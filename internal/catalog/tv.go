package catalog

// Shows, seasons and episodes (spec section 4.5). A show or a season is seen
// only while it has an episode that the viewer may see.

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// Any is the AIP-159 wildcard for a parent.
const Any = "-"

const showColumns = "s.id, s.title, s.sort_title, s.overview, s.first_air_date, s.last_air_date, s.status, s.genres, " +
	"s.networks, s.content_rating, s.tmdb_id, s.tvdb_id, s.metadata_locked, s.revision, s.create_time, s.update_time"

func scanShow(sc store.Scanner) (*fractalv1.TvShow, error) {
	var (
		t                         fractalv1.TvShow
		first, last               sql.NullString
		status                    int32
		genres, networks          string
		revision, created, update int64
	)
	err := sc.Scan(&t.Id, &t.Title, &t.SortTitle, &t.Overview, &first, &last, &status, &genres,
		&networks, &t.ContentRating, &t.TmdbId, &t.TvdbId, &t.MetadataLocked, &revision, &created, &update)
	if err != nil {
		return nil, err
	}
	if t.Genres, err = parseList(genres); err != nil {
		return nil, err
	}
	if t.Networks, err = parseList(networks); err != nil {
		return nil, err
	}
	t.FirstAirDate, t.LastAirDate, t.Status = store.Date(first), store.Date(last), fractalv1.TvShow_Status(status)
	t.CreateTime, t.UpdateTime = timestamp(created), timestamp(update)
	t.Etag = entityTag(t.Id, created, revision)
	return &t, nil
}

// visibleShows is the condition that s is a show the viewer may see.
func visibleShows(v Viewer) filter.SQL {
	return filter.And(filter.SQL{Text: `EXISTS (SELECT 1 FROM episodes e JOIN items i ON i.id = e.id
		WHERE e.tv_show_id = s.id AND i.missing_since IS NULL)`}, v.Libraries("s.library_id"))
}

// rollup counts the episodes of a show or a season.
type rollup struct {
	seasons, episodes int32
	playback          fractalv1.PlaybackRollup
}

const rollupColumns = `count(DISTINCT e.season_number), count(*),
	sum(i.playback_state = 4), sum(i.playback_state = 3), sum(i.playback_state = 1),
	sum(i.playback_state = 2), sum(i.playback_state = 5)
	FROM episodes e JOIN items i ON i.id = e.id
	WHERE i.missing_since IS NULL AND e.tv_show_id IN (SELECT value FROM json_each(?))`

func (r *rollup) dest() []any {
	p := &r.playback
	return []any{&r.seasons, &r.episodes, &p.ReadyCount, &p.PartialCount, &p.NotTranscodedCount, &p.TranscodingCount, &p.StaleCount}
}

// fillShows adds the counts, and the credits of the full view.
func fillShows(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, shows []*fractalv1.TvShow) error {
	if len(shows) == 0 {
		return nil
	}
	ids := make([]string, len(shows))
	for i, t := range shows {
		ids[i] = t.Id
	}
	type counted struct {
		id string
		rollup
	}
	counts, err := collect(ctx, q, "SELECT e.tv_show_id, "+rollupColumns+" GROUP BY e.tv_show_id", []any{jsonList(ids)},
		func(sc store.Scanner) (*counted, error) {
			c := &counted{}
			return c, sc.Scan(append([]any{&c.id}, c.dest()...)...)
		})
	if err != nil {
		return err
	}
	byID := map[string]*counted{}
	for _, c := range counts {
		c.playback.TotalCount = c.episodes
		byID[c.id] = c
	}
	var credits map[string]castAndCrew
	if full(view) {
		if credits, err = showCredits(ctx, q, ids); err != nil {
			return err
		}
	}
	sets, err := images.Load(ctx, q, ids, full(view))
	if err != nil {
		return err
	}
	for _, t := range shows {
		t.Images = sets[t.Id]
		t.PlaybackRollup = &fractalv1.PlaybackRollup{}
		if c := byID[t.Id]; c != nil {
			t.SeasonCount, t.EpisodeCount, t.PlaybackRollup = c.seasons, c.episodes, &c.playback
		}
		t.Cast, t.Crew = credits[t.Id].cast, credits[t.Id].crew
	}
	if !v.wantsState() {
		return nil
	}
	episodes, err := showProgress(ctx, q, v, ids)
	if err != nil {
		return err
	}
	states, err := watchStates(ctx, q, v, ids)
	if err != nil {
		return err
	}
	for _, t := range shows {
		t.UserState = seriesState(episodes[t.Id])
		t.UserState.Favorite = states[t.Id] != nil && states[t.Id].favorite
	}
	return nil
}

func loadShows(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, ids []string) (map[string]*fractalv1.TvShow, error) {
	where := filter.And(filter.SQL{Text: "s.id IN (SELECT value FROM json_each(?))", Args: []any{jsonList(ids)}}, visibleShows(v))
	rows, err := collect(ctx, q, "SELECT "+showColumns+" FROM tv_shows s WHERE "+where.Text, where.Args, scanShow)
	if err != nil {
		return nil, err
	}
	if err := fillShows(ctx, q, v, view, rows); err != nil {
		return nil, err
	}
	out := make(map[string]*fractalv1.TvShow, len(rows))
	for _, t := range rows {
		out[t.Id] = t
	}
	return out, nil
}

func errShowNotFound(id string) error { return apierr.NotFound("TV show %q not found", id) }

func show(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, id string) (*fractalv1.TvShow, error) {
	found, err := loadShows(ctx, q, v, view, []string{id})
	if err != nil {
		return nil, err
	}
	if t := found[id]; t != nil {
		return t, nil
	}
	return nil, errShowNotFound(id)
}

// GetTvShow returns a show that the viewer may see, or NOT_FOUND.
func (s *Service) GetTvShow(ctx context.Context, v Viewer, id string, view fractalv1.CatalogView) (*fractalv1.TvShow, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.TvShow, error) { return show(ctx, tx, v, view, id) })
}

// showFrom is what ListTvShows reads. The viewer's unwatched episodes are
// counted only for a filter that asks about them.
func showFrom(v Viewer, cond filter.SQL) filter.SQL {
	from := filter.SQL{Text: "tv_shows s"}
	if !strings.Contains(cond.Text, "u.unwatched") {
		return from
	}
	visible := visibleItems(v)
	from.Text += ` LEFT JOIN (SELECT e.tv_show_id, count(*) AS unwatched FROM episodes e JOIN items i ON i.id = e.id
		LEFT JOIN watch_states w ON w.item_id = e.id AND w.user_id = ?
		WHERE coalesce(w.played, 0) = 0 AND ` + visible.Text + ` GROUP BY e.tv_show_id) u ON u.tv_show_id = s.id`
	from.Args = append([]any{v.UserID}, visible.Args...)
	return from
}

// ListTvShows returns a page of the shows that the viewer may see.
func (s *Service) ListTvShows(ctx context.Context, v Viewer, in ListQuery) (
	rows []*fractalv1.TvShow, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, next, total, err = listPage(ctx, tx, store.Query{
			Select: filter.SQL{Text: showColumns},
			From:   showFrom(v, in.Filter),
			Where:  []filter.SQL{visibleShows(v), in.Filter},
			Order:  in.Order,
		}, in.After, in.Size, scanShow)
		if err != nil {
			return err
		}
		return fillShows(ctx, tx, v, in.View, rows)
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}

const seasonColumns = "sn.tv_show_id, sn.season_number, sn.title, sn.overview, sn.air_date, sn.tmdb_id, " +
	"sn.metadata_locked, sn.revision, sn.create_time, sn.update_time"

const seasonTables = "seasons sn JOIN tv_shows s ON s.id = sn.tv_show_id"

func scanSeason(sc store.Scanner) (*fractalv1.Season, error) {
	var (
		sn                        fractalv1.Season
		aired                     sql.NullString
		revision, created, update int64
	)
	err := sc.Scan(&sn.TvShowId, &sn.SeasonNumber, &sn.Title, &sn.Overview, &aired, &sn.TmdbId,
		&sn.MetadataLocked, &revision, &created, &update)
	if err != nil {
		return nil, err
	}
	sn.Id = strconv.Itoa(int(sn.SeasonNumber))
	sn.AirDate = store.Date(aired)
	sn.CreateTime, sn.UpdateTime = timestamp(created), timestamp(update)
	sn.Etag = entityTag(sn.TvShowId+"/"+sn.Id, created, revision)
	return &sn, nil
}

func visibleSeasons(v Viewer) filter.SQL {
	return filter.And(filter.SQL{Text: `EXISTS (SELECT 1 FROM episodes e JOIN items i ON i.id = e.id
		WHERE e.tv_show_id = sn.tv_show_id AND e.season_number = sn.season_number AND i.missing_since IS NULL)`},
		v.Libraries("s.library_id"))
}

type seasonKey struct {
	show   string
	number int32
}

func fillSeasons(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, seasons []*fractalv1.Season) error {
	if len(seasons) == 0 {
		return nil
	}
	ids := make([]string, len(seasons))
	for i, sn := range seasons {
		ids[i] = sn.TvShowId
	}
	type counted struct {
		key seasonKey
		rollup
	}
	counts, err := collect(ctx, q, "SELECT e.tv_show_id, e.season_number, "+rollupColumns+" GROUP BY e.tv_show_id, e.season_number",
		[]any{jsonList(ids)}, func(sc store.Scanner) (*counted, error) {
			c := &counted{}
			return c, sc.Scan(append([]any{&c.key.show, &c.key.number}, c.dest()...)...)
		})
	if err != nil {
		return err
	}
	byKey := map[seasonKey]*counted{}
	for _, c := range counts {
		c.playback.TotalCount = c.episodes
		byKey[c.key] = c
	}
	var credits map[seasonKey]castAndCrew
	if full(view) {
		if credits, err = seasonCredits(ctx, q, ids); err != nil {
			return err
		}
	}
	owners := make([]string, len(seasons))
	for i, sn := range seasons {
		owners[i] = sn.TvShowId + "/" + sn.Id
	}
	sets, err := images.Load(ctx, q, owners, full(view))
	if err != nil {
		return err
	}
	for i, sn := range seasons {
		sn.Images = sets[owners[i]]
		key := seasonKey{sn.TvShowId, sn.SeasonNumber}
		sn.PlaybackRollup = &fractalv1.PlaybackRollup{}
		if c := byKey[key]; c != nil {
			sn.EpisodeCount, sn.PlaybackRollup = c.episodes, &c.playback
		}
		sn.Cast, sn.Crew = credits[key].cast, credits[key].crew
	}
	if !v.wantsState() {
		return nil
	}
	episodes, err := showProgress(ctx, q, v, ids)
	if err != nil {
		return err
	}
	for _, sn := range seasons {
		var its []progress
		for _, e := range episodes[sn.TvShowId] {
			if e.season == sn.SeasonNumber {
				its = append(its, e)
			}
		}
		sn.UserState = seriesState(its)
	}
	return nil
}

// seasonNumber reads the {season} of a path, a season number.
func seasonNumber(id string) (int, bool) {
	n, err := strconv.Atoi(id)
	return n, err == nil && n >= 0 && strconv.Itoa(n) == id
}

// parents returns the conditions that limit a listing to a show and a season,
// either of which may be Any or, for no condition, "". It is NOT_FOUND if the
// viewer may not see the parent that is named.
func parents(ctx context.Context, q store.Querier, v Viewer, showID, season, showColumn, seasonColumn string) (filter.SQL, error) {
	var conditions []filter.SQL
	number := -1
	if season != "" && season != Any {
		var ok bool
		if number, ok = seasonNumber(season); !ok {
			return filter.SQL{}, apierr.NotFound("season %q not found", season)
		}
		conditions = append(conditions, filter.SQL{Text: seasonColumn + " = ?", Args: []any{number}})
	}
	if showID == "" || showID == Any {
		return filter.And(conditions...), nil
	}
	conditions = append(conditions, filter.SQL{Text: showColumn + " = ?", Args: []any{showID}})
	where := filter.And(filter.SQL{Text: "s.id = ?", Args: []any{showID}}, visibleShows(v))
	if number >= 0 {
		where = filter.And(filter.SQL{Text: "sn.tv_show_id = ? AND sn.season_number = ?", Args: []any{showID, number}}, visibleSeasons(v))
	}
	from := "tv_shows s"
	if number >= 0 {
		from = seasonTables
	}
	var n int
	if err := q.QueryRowContext(ctx, "SELECT count(*) FROM "+from+" WHERE "+where.Text, where.Args...).Scan(&n); err != nil {
		return filter.SQL{}, err
	}
	switch {
	case n > 0:
		return filter.And(conditions...), nil
	case number >= 0:
		return filter.SQL{}, errSeasonNotFound(season)
	}
	return filter.SQL{}, errShowNotFound(showID)
}

func errSeasonNotFound(id string) error { return apierr.NotFound("season %q not found", id) }

func season(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, showID, id string) (*fractalv1.Season, error) {
	number, ok := seasonNumber(id)
	if !ok {
		return nil, errSeasonNotFound(id)
	}
	where := filter.And(filter.SQL{Text: "sn.tv_show_id = ? AND sn.season_number = ?", Args: []any{showID, number}}, visibleSeasons(v))
	rows, err := collect(ctx, q, "SELECT "+seasonColumns+" FROM "+seasonTables+" WHERE "+where.Text, where.Args, scanSeason)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errSeasonNotFound(id)
	}
	return rows[0], fillSeasons(ctx, q, v, view, rows)
}

// GetSeason returns a season that the viewer may see, or NOT_FOUND.
func (s *Service) GetSeason(ctx context.Context, v Viewer, showID, id string, view fractalv1.CatalogView) (*fractalv1.Season, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.Season, error) { return season(ctx, tx, v, view, showID, id) })
}

// ListSeasons returns a page of the seasons of a show, or of Any.
func (s *Service) ListSeasons(ctx context.Context, v Viewer, showID string, in ListQuery) (
	rows []*fractalv1.Season, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		parent, err := parents(ctx, tx, v, showID, "", "sn.tv_show_id", "")
		if err != nil {
			return err
		}
		rows, next, total, err = listPage(ctx, tx, store.Query{
			Select: filter.SQL{Text: seasonColumns},
			From:   filter.SQL{Text: seasonTables},
			Where:  []filter.SQL{visibleSeasons(v), parent, in.Filter},
			Order:  in.Order,
		}, in.After, in.Size, scanSeason)
		if err != nil {
			return err
		}
		return fillSeasons(ctx, tx, v, in.View, rows)
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}

const episodeColumns = "e.id, e.tv_show_id, e.season_number, e.episode_number, e.end_episode_number, e.title, e.overview, " +
	"e.air_date, e.runtime, e.tmdb_id, e.metadata_locked, " + itemColumns

const episodeTables = "episodes e JOIN items i ON i.id = e.id JOIN tv_shows s ON s.id = e.tv_show_id"

// episodeFrom is what a ListEpisodes filter is applied to, as movieFrom.
func episodeFrom(v Viewer) filter.SQL {
	return filter.SQL{Text: episodeTables + " LEFT JOIN watch_states w ON w.item_id = e.id AND w.user_id = ?", Args: []any{v.UserID}}
}

func episodeScanner(view fractalv1.CatalogView) func(store.Scanner) (*fractalv1.Episode, error) {
	return func(sc store.Scanner) (*fractalv1.Episode, error) {
		var (
			e      fractalv1.Episode
			aired  sql.NullString
			length sql.NullInt64
			item   itemScan
		)
		dest := append([]any{
			&e.Id, &e.TvShowId, &e.SeasonNumber, &e.EpisodeNumber, &e.EndEpisodeNumber, &e.Title, &e.Overview,
			&aired, &length, &e.TmdbId, &e.MetadataLocked,
		}, item.dest()...)
		if err := sc.Scan(dest...); err != nil {
			return nil, err
		}
		var err error
		if e.Source, e.Playback, err = item.media(view); err != nil {
			return nil, err
		}
		e.AirDate, e.Runtime = store.Date(aired), runtime(length)
		e.CreateTime, e.UpdateTime = timestamp(item.created), timestamp(item.update)
		e.Etag = entityTag(e.Id, item.created, item.revision)
		return &e, nil
	}
}

func fillEpisodes(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, episodes []*fractalv1.Episode) error {
	if len(episodes) == 0 {
		return nil
	}
	ids := make([]string, len(episodes))
	for i, e := range episodes {
		ids[i] = e.Id
	}
	sets, err := images.Load(ctx, q, ids, full(view))
	if err != nil {
		return err
	}
	playback := make(map[string]*fractalv1.PlaybackInfo, len(episodes))
	for _, e := range episodes {
		e.Images = sets[e.Id]
		playback[e.Id] = e.Playback
	}
	streams, err := fillPlayback(ctx, q, "/v1/episodes/", playback)
	if err != nil {
		return err
	}
	if v.wantsState() {
		states, err := watchStates(ctx, q, v, ids)
		if err != nil {
			return err
		}
		for _, e := range episodes {
			e.UserState = itemState(v, states, e.Id, kindEpisode, e.Source.GetDuration())
		}
	}
	if !full(view) {
		return nil
	}
	for _, e := range episodes {
		streams.markExtracted(e.Id, e.Source)
	}
	credits, err := itemCredits(ctx, q, ids)
	if err != nil {
		return err
	}
	for _, e := range episodes {
		e.GuestStars, e.Crew = credits[e.Id].cast, credits[e.Id].crew
	}
	return nil
}

func loadEpisodes(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, ids []string) (map[string]*fractalv1.Episode, error) {
	where := filter.And(filter.SQL{Text: "e.id IN (SELECT value FROM json_each(?))", Args: []any{jsonList(ids)}}, visibleItems(v))
	rows, err := collect(ctx, q, "SELECT "+episodeColumns+" FROM "+episodeTables+" WHERE "+where.Text, where.Args, episodeScanner(view))
	if err != nil {
		return nil, err
	}
	if err := fillEpisodes(ctx, q, v, view, rows); err != nil {
		return nil, err
	}
	out := make(map[string]*fractalv1.Episode, len(rows))
	for _, e := range rows {
		out[e.Id] = e
	}
	return out, nil
}

func errEpisodeNotFound(id string) error { return apierr.NotFound("episode %q not found", id) }

// episode returns an episode, which must belong to the show and season if they
// are given.
func episode(ctx context.Context, q store.Querier, v Viewer, view fractalv1.CatalogView, showID, season, id string,
) (*fractalv1.Episode, error) {
	found, err := loadEpisodes(ctx, q, v, view, []string{id})
	if err != nil {
		return nil, err
	}
	e := found[id]
	if e == nil || (showID != "" && showID != Any && e.TvShowId != showID) ||
		(season != "" && season != Any && strconv.Itoa(int(e.SeasonNumber)) != season) {
		return nil, errEpisodeNotFound(id)
	}
	return e, nil
}

// GetEpisode returns an episode that the viewer may see, or NOT_FOUND. The show
// and season are "" on the flat alias.
func (s *Service) GetEpisode(ctx context.Context, v Viewer, showID, season, id string, view fractalv1.CatalogView,
) (*fractalv1.Episode, error) {
	return read(ctx, s, func(tx *sql.Tx) (*fractalv1.Episode, error) {
		return episode(ctx, tx, v, view, showID, season, id)
	})
}

// ListEpisodes returns a page of the episodes of a season. The show and season
// may be Any.
func (s *Service) ListEpisodes(ctx context.Context, v Viewer, showID, season string, in ListQuery) (
	rows []*fractalv1.Episode, next *filter.Cursor, total int, err error,
) {
	err = s.db.Read(ctx, func(tx *sql.Tx) error {
		parent, err := parents(ctx, tx, v, showID, season, "e.tv_show_id", "e.season_number")
		if err != nil {
			return err
		}
		rows, next, total, err = listPage(ctx, tx, store.Query{
			Select: filter.SQL{Text: episodeColumns},
			From:   episodeFrom(v),
			Where:  []filter.SQL{visibleItems(v), parent, in.Filter},
			Order:  in.Order,
		}, in.After, in.Size, episodeScanner(in.View))
		if err != nil {
			return err
		}
		return fillEpisodes(ctx, tx, v, in.View, rows)
	})
	if err != nil {
		return nil, nil, 0, internal(err)
	}
	return rows, next, total, nil
}
