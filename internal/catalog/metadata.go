package catalog

// Metadata lookup (spec section 4). New titles are PENDING until the lookup
// has seen them: MATCHED, UNMATCHED when there is no confident match or no
// provider key, or FAILED. A locked title is left alone.
//
// One worker, RunMetadata, takes the pending titles: shows, then the seasons
// of pending episodes, then movies, then the people they brought.

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog/images"
	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/operation"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	statePending   = int32(fractalv1.MetadataState_PENDING)
	stateMatched   = int32(fractalv1.MetadataState_MATCHED)
	stateUnmatched = int32(fractalv1.MetadataState_UNMATCHED)
	stateFailed    = int32(fractalv1.MetadataState_FAILED)

	maxCast = 40
	// After this many failures in a row the provider is taken to be down.
	maxFailures = 3
	// How many alternative titles' candidates are looked at.
	maxAlternatives = 3
	maxLogged       = 5
)

var crewJobs = []string{
	"Creator", "Director", "Writer", "Screenplay", "Story", "Novel", "Producer", "Executive Producer",
	"Original Music Composer", "Director of Photography", "Editor",
}

// KickMetadata has the worker look for pending titles.
func (s *Service) KickMetadata() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// SettingsChanged is for settings.Service.OnChange. A new key has the titles
// that could not be matched looked up again.
func (s *Service) SettingsChanged(c settings.Change) {
	s.wakeAutomation()
	if c.Touches("tmdb_api_key") && c.New.TmdbApiKey != "" {
		s.requeue.Store(true)
		s.KickMetadata()
	}
}

// RunMetadata looks up pending titles as they appear, until ctx ends.
func (s *Service) RunMetadata(ctx context.Context) {
	for {
		if err := s.ProcessMetadata(ctx); err != nil && ctx.Err() == nil {
			s.log.Error("looking up metadata", "error", err)
		}
		select {
		case <-s.kick:
		case <-ctx.Done():
			return
		}
	}
}

// language is the TMDB language of a library, "en-US".
func (s *Service) language(ctx context.Context, libraryID string) (lang, region string) {
	current := s.settings.Current()
	lang, region = current.GetMetadataLanguage(), current.GetMetadataRegion()
	var own string
	if err := s.db.Reader().QueryRowContext(ctx, "SELECT metadata_language FROM libraries WHERE id = ?", libraryID).Scan(&own); err == nil && own != "" {
		lang = own
	}
	if lang != "" && !strings.Contains(lang, "-") && region != "" {
		lang += "-" + region
	}
	return lang, region
}

func (s *Service) hasKey() bool { return s.settings.Current().GetTmdbApiKey() != "" }

// pending is a title waiting to be looked up.
type pending struct {
	id, libraryID string
	number        int // the season, of a season of episodes
}

func (s *Service) pendingRows(ctx context.Context, query string) ([]pending, error) {
	return collect(ctx, s.db.Reader(), query, []any{statePending}, func(sc store.Scanner) (pending, error) {
		var p pending
		return p, sc.Scan(&p.id, &p.libraryID, &p.number)
	})
}

const (
	pendingShows = `SELECT s.id, s.library_id, 0 FROM tv_shows s WHERE s.metadata_state = ? AND s.metadata_locked = 0 ORDER BY s.id`
	// One row for each season that has a pending episode.
	pendingSeasons = `SELECT DISTINCT e.tv_show_id, s.library_id, e.season_number FROM episodes e JOIN tv_shows s ON s.id = e.tv_show_id
		WHERE e.metadata_state = ? AND e.metadata_locked = 0 ORDER BY 1, 3`
	pendingMovies = `SELECT m.id, i.library_id, 0 FROM movies m JOIN items i ON i.id = m.id
		WHERE m.metadata_state = ? AND m.metadata_locked = 0 AND i.missing_since IS NULL ORDER BY m.id`
)

// ProcessMetadata looks up what is pending now.
func (s *Service) ProcessMetadata(ctx context.Context) error {
	s.metadata.Lock()
	defer s.metadata.Unlock()
	// This pass sees what was asked for until now.
	select {
	case <-s.kick:
	default:
	}
	if s.requeue.Swap(false) {
		err := s.db.Write(ctx, func(tx *sql.Tx) error {
			for _, table := range []string{"movies", "tv_shows", "episodes"} {
				if err := exec(ctx, tx, "UPDATE "+table+" SET metadata_state = ? WHERE metadata_state IN (?, ?) AND metadata_locked = 0",
					statePending, stateUnmatched, stateFailed); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if !s.hasKey() {
		return s.finishPending(ctx, stateUnmatched)
	}
	news, err := s.startLookupNews(ctx)
	if err != nil {
		return err
	}

	failures := 0
	// step records how a lookup went and says whether to carry on.
	step := func(err error, fail func() error) (bool, error) {
		switch {
		case err == nil:
			failures = 0
			return true, nil
		case ctx.Err() != nil:
			return false, ctx.Err()
		}
		s.log.Warn("a metadata lookup failed", "error", err)
		failures++
		if errors.Is(err, tmdb.ErrUnauthorized) || failures >= maxFailures {
			return false, s.finishPending(ctx, stateFailed)
		}
		return true, fail()
	}

	for _, work := range []struct {
		query  string
		lookup func(context.Context, pending) error
		fail   func(context.Context, pending) error
	}{
		{pendingShows, s.lookupShow, s.setState("tv_shows", "id = ?")},
		{pendingSeasons, s.lookupSeason, s.setState("episodes", "tv_show_id = ? AND season_number = ?")},
		{pendingMovies, s.lookupMovie, s.setState("movies", "id = ?")},
	} {
		rows, err := s.pendingRows(ctx, work.query)
		if err != nil {
			return err
		}
		for _, p := range rows {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			more, err := step(work.lookup(ctx, p), func() error { return work.fail(ctx, p) })
			if err != nil || !more {
				return err
			}
			news.lookedUp(ctx, p.libraryID)
		}
	}
	news.send(ctx) // what follows is not counted, and may take a while
	if err := s.lookupPeople(ctx); err != nil {
		return err
	}
	if s.images != nil {
		return s.images.Prefetch(ctx)
	}
	return nil
}

// setState returns how to mark pending titles of a table FAILED.
func (s *Service) setState(table, where string) func(context.Context, pending) error {
	return func(ctx context.Context, p pending) error {
		args := []any{stateFailed, p.id}
		if strings.Count(where, "?") == 2 {
			args = append(args, p.number)
		}
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			return exec(ctx, tx, "UPDATE "+table+" SET metadata_state = ? WHERE "+where+" AND metadata_state = 1", args...)
		})
	}
}

// finishPending gives every pending, unlocked title the state, and announces
// the movies and episodes.
func (s *Service) finishPending(ctx context.Context, state int32) error {
	var items []pending
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		items, err = collect(ctx, tx, `SELECT i.id, i.library_id, 0 FROM items i LEFT JOIN movies m ON m.id = i.id
			LEFT JOIN episodes e ON e.id = i.id WHERE i.missing_since IS NULL
			AND ((m.metadata_state = 1 AND m.metadata_locked = 0) OR (e.metadata_state = 1 AND e.metadata_locked = 0))`, nil,
			func(sc store.Scanner) (pending, error) {
				var p pending
				return p, sc.Scan(&p.id, &p.libraryID, &p.number)
			})
		if err != nil {
			return err
		}
		for _, table := range []string{"movies", "tv_shows", "episodes"} {
			if err := exec(ctx, tx, "UPDATE "+table+" SET metadata_state = ? WHERE metadata_state = 1 AND metadata_locked = 0", state); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	libraries := map[string]bool{}
	for _, p := range items {
		s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, p.libraryID, p.id)
		libraries[p.libraryID] = true
	}
	for id := range libraries {
		s.announceLookups(ctx, id)
	}
	return nil
}

// lookupNewsEvery is the least time between two announcements of how many
// titles are waiting.
const lookupNewsEvery = time.Second

// lookupNews tells of the libraries whose titles are being looked up, so that
// their counts are seen to fall.
type lookupNews struct {
	s     *Service
	stale map[string]bool
	sent  time.Time
}

// startLookupNews announces the libraries that have titles waiting.
func (s *Service) startLookupNews(ctx context.Context) (*lookupNews, error) {
	ids, err := collect(ctx, s.db.Reader(), "SELECT id FROM libraries", nil, func(sc store.Scanner) (string, error) {
		var id string
		return id, sc.Scan(&id)
	})
	if err != nil {
		return nil, err
	}
	n := &lookupNews{s: s, stale: map[string]bool{}}
	for _, id := range ids {
		if r, err := readLibrary(ctx, s.db.Reader(), id); err == nil && r.out.MetadataPendingCount > 0 {
			n.stale[id] = true
		}
	}
	n.send(ctx)
	return n, nil
}

func (n *lookupNews) lookedUp(ctx context.Context, libraryID string) {
	n.stale[libraryID] = true
	if time.Since(n.sent) >= lookupNewsEvery {
		n.send(ctx)
	}
}

func (n *lookupNews) send(ctx context.Context) {
	for id := range n.stale {
		n.s.announceLookups(ctx, id)
	}
	clear(n.stale)
	n.sent = time.Now()
}

// titleRow is what a lookup of a movie or show starts from.
type titleRow struct {
	title, scanTitle string
	scanYear, year   int
	tmdbID           int64
	imdbID           string
	locked           bool
	length           time.Duration // of a movie's file
}

// search returns what the provider offers for a name.
func search(title string, year int,
	find func(year int) ([]tmdb.Candidate, error), alternatives func(id int64) ([]tmdb.AlternativeTitle, error),
) ([]candidate, error) {
	results, err := find(year)
	if err == nil && len(results) == 0 && year != 0 {
		// The year may be a year out, which the provider's filter does not allow.
		results, err = find(0)
	}
	if err != nil {
		return nil, err
	}
	candidates := make([]candidate, len(results))
	for i, r := range results {
		candidates[i] = toCandidate(r)
	}
	if slices.ContainsFunc(candidates, func(c candidate) bool { return score(c, title, year) >= matchThreshold }) {
		return candidates, nil
	}
	// The name may be what a title is called elsewhere.
	for i := range candidates[:min(len(candidates), maxAlternatives)] {
		titles, err := alternatives(candidates[i].id)
		if err != nil {
			return nil, err
		}
		for _, a := range titles {
			candidates[i].titles = append(candidates[i].titles, a.Title)
		}
	}
	return candidates, nil
}

// logNoMatch says why a title stays unmatched: what the provider offered for it.
func (s *Service) logNoMatch(title string, year int, candidates []candidate) {
	offered := slices.Clone(candidates)
	slices.SortStableFunc(offered, func(a, b candidate) int {
		return cmp.Compare(score(b, title, year), score(a, title, year))
	})
	list := []string{}
	for _, c := range offered[:min(len(offered), maxLogged)] {
		list = append(list, fmt.Sprintf("%s (%d) tmdb %d, %d votes", cmp.Or(c.titles[0], c.titles[2]), c.year, c.id, c.votes))
	}
	s.log.Info("no clear metadata match", "title", title, "year", year, "results", len(candidates), "closest", strings.Join(list, "; "))
}

// findMovie returns the movie that TMDB has for a row, or nil if it has no
// clear one.
func (s *Service) findMovie(ctx context.Context, client *tmdb.Client, language string, row titleRow) (*tmdb.Movie, error) {
	fetched := map[int64]*tmdb.Movie{}
	get := func(id int64) (*tmdb.Movie, error) {
		if m, ok := fetched[id]; ok {
			return m, nil
		}
		m, err := client.Movie(ctx, language, id)
		if errors.Is(err, tmdb.ErrNotFound) {
			m, err = nil, nil
		}
		if err == nil {
			fetched[id] = m
		}
		return m, err
	}
	if row.tmdbID > 0 {
		return get(row.tmdbID)
	}
	if row.imdbID != "" {
		found, err := client.FindByIMDb(ctx, row.imdbID)
		if err != nil && !errors.Is(err, tmdb.ErrNotFound) {
			return nil, err
		}
		if len(found) == 1 {
			return get(found[0].ID)
		}
	}
	candidates, err := search(row.title, row.year,
		func(year int) ([]tmdb.Candidate, error) { return client.SearchMovies(ctx, language, row.title, year) },
		func(id int64) ([]tmdb.AlternativeTitle, error) {
			m, err := get(id)
			if err != nil || m == nil {
				return nil, err
			}
			return m.AlternativeTitles.Titles, nil
		})
	if err != nil {
		return nil, err
	}
	id, err := chooseMovie(candidates, row.title, row.year, row.length, func(id int64) (time.Duration, error) {
		m, err := get(id)
		if err != nil || m == nil {
			return 0, err
		}
		return time.Duration(m.Runtime) * time.Minute, nil
	})
	if err != nil {
		return nil, err
	}
	if id == 0 {
		s.logNoMatch(row.title, row.year, candidates)
		return nil, nil
	}
	return get(id)
}

func readMovieRow(ctx context.Context, q store.Querier, id string) (titleRow, error) {
	var r titleRow
	var released sql.NullString
	var micros int64
	err := q.QueryRowContext(ctx, `SELECT m.title, m.scan_title, m.scan_year, m.release_date, m.tmdb_id, m.imdb_id, m.metadata_locked,
		i.duration FROM movies m JOIN items i ON i.id = m.id WHERE m.id = ?`, id).
		Scan(&r.title, &r.scanTitle, &r.scanYear, &released, &r.tmdbID, &r.imdbID, &r.locked, &micros)
	r.length = time.Duration(micros) * time.Microsecond
	if errors.Is(err, sql.ErrNoRows) {
		return r, errMovieNotFound(id)
	}
	r.year = r.scanYear
	if d := store.Date(released); d != nil {
		r.year = int(d.Year)
	}
	return r, err
}

func (s *Service) lookupMovie(ctx context.Context, p pending) error {
	row, err := readMovieRow(ctx, s.db.Reader(), p.id)
	if err != nil {
		return ignoreGone(err)
	}
	language, region := s.language(ctx, p.libraryID)
	found, err := s.findMovie(ctx, s.tmdb, language, row)
	if err != nil {
		return err
	}
	return s.applyMovie(ctx, p.id, p.libraryID, region, found)
}

// ignoreGone drops the error of a title deleted while it was looked up.
func ignoreGone(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) && e.HTTPStatus() == 404 {
		return nil
	}
	return err
}

func dateText(s string) sql.NullString {
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func names(list []tmdb.Named) (string, error) {
	var out []string
	for _, n := range list {
		if n.Name != "" && !slices.Contains(out, n.Name) {
			out = append(out, n.Name)
		}
	}
	return jsonStrings(out)
}

// maxAlternates is how many pictures of a type are offered besides the first.
const maxAlternates = 10

// pictures lists the sources of one type: the provider's chosen one first.
func (s *Service) pictures(typ fractalv1.Image_Type, primary string, others []tmdb.Picture) []images.Source {
	var out []images.Source
	if primary != "" {
		main := images.Source{Type: typ, URI: s.tmdb.Image(primary)}
		for _, p := range others {
			if p.Path == primary {
				main.Width, main.Height, main.Language = p.Width, p.Height, p.Language
			}
		}
		out = append(out, main)
	}
	for _, p := range others {
		if p.Path != primary && len(out) <= maxAlternates {
			out = append(out, images.Source{Type: typ, URI: s.tmdb.Image(p.Path), Width: p.Width, Height: p.Height, Language: p.Language})
		}
	}
	return out
}

// titlePictures are the pictures of a movie or show.
func (s *Service) titlePictures(poster, backdrop string, all tmdb.Pictures) []images.Source {
	logo := ""
	if len(all.Logos) > 0 {
		logo = all.Logos[0].Path
	}
	return slices.Concat(
		s.pictures(fractalv1.Image_POSTER, poster, all.Posters),
		s.pictures(fractalv1.Image_BACKDROP, backdrop, all.Backdrops),
		s.pictures(fractalv1.Image_LOGO, logo, all.Logos),
	)
}

func (s *Service) setPictures(ctx context.Context, tx *sql.Tx, owner string, sources []images.Source) error {
	if s.images == nil {
		return nil
	}
	return s.images.SetSources(ctx, tx, owner, sources)
}

// credit is a part or job to be recorded.
type credit struct {
	person     int64
	name       string
	profile    string // the path of their picture
	knownFor   string
	kind       int
	character  string
	job        string
	department string
	order      int
}

func castCredits(cast []tmdb.CastCredit) []credit {
	sorted := slices.Clone(cast)
	slices.SortStableFunc(sorted, func(a, b tmdb.CastCredit) int { return a.Order - b.Order })
	var out []credit
	for i, c := range sorted[:min(len(sorted), maxCast)] {
		character := c.Character
		var roles []string
		for _, r := range c.Roles {
			if r.Character != "" {
				roles = append(roles, r.Character)
			}
		}
		if len(roles) > 0 {
			character = strings.Join(roles, " / ")
		}
		out = append(out, credit{
			person: c.ID, name: c.Name, profile: c.ProfilePath, knownFor: c.Department, kind: creditCast, character: character, order: i,
		})
	}
	return out
}

func crewCredits(crew []tmdb.CrewCredit) []credit {
	var out []credit
	for _, c := range crew {
		jobs := []string{c.Job}
		for _, j := range c.Jobs {
			jobs = append(jobs, j.Job)
		}
		for _, job := range jobs {
			if i := slices.Index(crewJobs, job); i >= 0 {
				out = append(out, credit{
					person: c.ID, name: c.Name, profile: c.ProfilePath, knownFor: c.KnownFor, kind: creditCrew, job: job,
					department: c.Department, order: i,
				})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b credit) int { return a.order - b.order })
	return out
}

// creditOwner says what credits are on.
type creditOwner struct {
	item, show any
	season     any
}

func (o creditOwner) where() (string, []any) {
	switch {
	case o.item != nil:
		return "item_id = ?", []any{o.item}
	case o.season != nil:
		return "tv_show_id = ? AND season_number = ?", []any{o.show, o.season}
	}
	return "tv_show_id = ? AND season_number IS NULL", []any{o.show}
}

// replaceCredits records the credits of a title, making the people it does not
// know yet.
func (s *Service) replaceCredits(ctx context.Context, tx *sql.Tx, owner creditOwner, credits []credit) error {
	where, args := owner.where()
	if err := exec(ctx, tx, "DELETE FROM credits WHERE "+where, args...); err != nil {
		return err
	}
	now := s.now().UnixMicro()
	for _, c := range credits {
		if c.person <= 0 || strings.TrimSpace(c.name) == "" {
			continue
		}
		var personID string
		err := tx.QueryRowContext(ctx, "SELECT id FROM people WHERE tmdb_id = ? ORDER BY id LIMIT 1", c.person).Scan(&personID)
		if errors.Is(err, sql.ErrNoRows) {
			personID = store.NewID(store.PrefixPerson)
			err = exec(ctx, tx, `INSERT INTO people (id, name, sort_name, known_for_department, tmdb_id, create_time, update_time)
				VALUES (?, ?, ?, ?, ?, ?, ?)`, personID, c.name, c.name, c.knownFor, c.person, now, now)
		}
		if err != nil {
			return err
		}
		if c.profile != "" {
			if err := s.setPictures(ctx, tx, personID, s.pictures(fractalv1.Image_PROFILE, c.profile, nil)); err != nil {
				return err
			}
		}
		if err := exec(ctx, tx, `INSERT INTO credits (credit_id, person_id, item_id, tv_show_id, season_number, credit_type,
			character, job, department, credit_order) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			store.NewID("cr_"), personID, owner.item, owner.show, owner.season, c.kind, c.character, c.job, c.department, c.order); err != nil {
			return err
		}
	}
	return nil
}

// prunePeople removes the people that no title credits any more.
func prunePeople(ctx context.Context, tx *sql.Tx) error {
	return exec(ctx, tx, "DELETE FROM people WHERE NOT EXISTS (SELECT 1 FROM credits c WHERE c.person_id = people.id)")
}

// applyMovie records what a lookup found; nil found nothing.
func (s *Service) applyMovie(ctx context.Context, id, libraryID, region string, found *tmdb.Movie) error {
	applied := false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		row, err := readMovieRow(ctx, tx, id)
		if err != nil {
			return ignoreGone(err)
		}
		if row.locked {
			return nil
		}
		applied = true
		if found == nil {
			return exec(ctx, tx, "UPDATE movies SET metadata_state = ? WHERE id = ?", stateUnmatched, id)
		}
		genres, err := names(found.Genres)
		if err != nil {
			return err
		}
		studios, err := names(found.Companies)
		if err != nil {
			return err
		}
		var length any
		if found.Runtime > 0 {
			length = (time.Duration(found.Runtime) * time.Minute).Microseconds()
		}
		title := found.Title
		if title == "" {
			title = row.title
		}
		imdb := found.External.IMDbID
		if imdb == "" {
			imdb = row.imdbID
		}
		if err := exec(ctx, tx, "UPDATE movies SET alternate_titles = ? WHERE id = ?",
			alternates(found.AlternativeTitles.Titles), id); err != nil {
			return err
		}
		if err := exec(ctx, tx, `UPDATE movies SET title = ?, sort_title = ?, original_title = ?, overview = ?, tagline = ?,
			release_date = ?, runtime = ?, genres = ?, studios = ?, content_rating = ?, tmdb_id = ?, imdb_id = ?,
			metadata_state = ? WHERE id = ?`,
			title, SortTitle(title), found.OriginalTitle, found.Overview, found.Tagline, dateText(found.ReleaseDate), length,
			genres, studios, found.ContentRating(region), found.ID, imdb, stateMatched, id); err != nil {
			return err
		}
		if err := s.setPictures(ctx, tx, id, s.titlePictures(found.PosterPath, found.BackdropPath, found.Images)); err != nil {
			return err
		}
		owner := creditOwner{item: id}
		if err := s.replaceCredits(ctx, tx, owner, append(castCredits(found.Credits.Cast), crewCredits(found.Credits.Crew)...)); err != nil {
			return err
		}
		if err := prunePeople(ctx, tx); err != nil {
			return err
		}
		return s.touchItem(ctx, tx, id)
	})
	if err == nil && applied {
		s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, libraryID, id)
	}
	return err
}

// findShow returns the show that TMDB has for a row, or nil if it has no clear
// one.
func (s *Service) findShowDetails(ctx context.Context, client *tmdb.Client, language string, row titleRow) (*tmdb.Show, error) {
	get := func(id int64) (*tmdb.Show, error) {
		t, err := client.Show(ctx, language, id)
		if errors.Is(err, tmdb.ErrNotFound) {
			return nil, nil
		}
		return t, err
	}
	if row.tmdbID > 0 {
		return get(row.tmdbID)
	}
	var fetched *tmdb.Show
	candidates, err := search(row.title, row.year,
		func(year int) ([]tmdb.Candidate, error) { return client.SearchShows(ctx, language, row.title, year) },
		func(id int64) ([]tmdb.AlternativeTitle, error) {
			t, err := get(id)
			if err != nil || t == nil {
				return nil, err
			}
			fetched = t
			return t.AlternativeTitles.Results, nil
		})
	if err != nil {
		return nil, err
	}
	id := pick(candidates, row.title, row.year)
	if id == 0 {
		s.logNoMatch(row.title, row.year, candidates)
		return nil, nil
	}
	if fetched != nil && fetched.ID == id {
		return fetched, nil
	}
	return get(id)
}

func readShowRow(ctx context.Context, q store.Querier, id string) (titleRow, error) {
	var r titleRow
	var first sql.NullString
	err := q.QueryRowContext(ctx, `SELECT title, scan_title, scan_year, first_air_date, tmdb_id, metadata_locked
		FROM tv_shows WHERE id = ?`, id).Scan(&r.title, &r.scanTitle, &r.scanYear, &first, &r.tmdbID, &r.locked)
	if errors.Is(err, sql.ErrNoRows) {
		return r, errShowNotFound(id)
	}
	r.year = r.scanYear
	if d := store.Date(first); d != nil {
		r.year = int(d.Year)
	}
	return r, err
}

var showStatus = map[string]fractalv1.TvShow_Status{
	"Returning Series": fractalv1.TvShow_RETURNING,
	"Planned":          fractalv1.TvShow_PLANNED,
	"In Production":    fractalv1.TvShow_IN_PRODUCTION,
	"Ended":            fractalv1.TvShow_ENDED,
	"Canceled":         fractalv1.TvShow_CANCELLED,
	"Pilot":            fractalv1.TvShow_PILOT,
}

func (s *Service) lookupShow(ctx context.Context, p pending) error {
	row, err := readShowRow(ctx, s.db.Reader(), p.id)
	if err != nil {
		return ignoreGone(err)
	}
	language, region := s.language(ctx, p.libraryID)
	found, err := s.findShowDetails(ctx, s.tmdb, language, row)
	if err != nil {
		return err
	}
	return s.applyShow(ctx, p.id, p.libraryID, region, found)
}

// applyShow records what a lookup found; nil found nothing, and then the
// episodes cannot be looked up either.
func (s *Service) applyShow(ctx context.Context, id, libraryID, region string, found *tmdb.Show) error {
	applied := false
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		row, err := readShowRow(ctx, tx, id)
		if err != nil {
			return ignoreGone(err)
		}
		if row.locked {
			return nil
		}
		if found == nil {
			if err := exec(ctx, tx, "UPDATE tv_shows SET metadata_state = ? WHERE id = ?", stateUnmatched, id); err != nil {
				return err
			}
			return exec(ctx, tx, "UPDATE episodes SET metadata_state = ? WHERE tv_show_id = ? AND metadata_locked = 0 AND metadata_state = ?",
				stateUnmatched, id, statePending)
		}
		applied = true
		genres, err := names(found.Genres)
		if err != nil {
			return err
		}
		networks, err := names(found.Networks)
		if err != nil {
			return err
		}
		title := found.Name
		if title == "" {
			title = row.title
		}
		tvdb := ""
		if found.External.TVDbID > 0 {
			tvdb = strconv.FormatInt(found.External.TVDbID, 10)
		}
		if err := exec(ctx, tx, "UPDATE tv_shows SET alternate_titles = ? WHERE id = ?",
			alternates(found.AlternativeTitles.Results, found.OriginalName), id); err != nil {
			return err
		}
		if err := exec(ctx, tx, `UPDATE tv_shows SET title = ?, sort_title = ?, overview = ?, first_air_date = ?, last_air_date = ?,
			status = ?, genres = ?, networks = ?, content_rating = ?, tmdb_id = ?, tvdb_id = ?, metadata_state = ?,
			revision = revision + 1, update_time = ? WHERE id = ?`,
			title, SortTitle(title), found.Overview, dateText(found.FirstAirDate), dateText(found.LastAirDate),
			int32(showStatus[found.Status]), genres, networks, found.ContentRating(region), found.ID, tvdb, stateMatched,
			s.now().UnixMicro(), id); err != nil {
			return err
		}
		if err := s.setPictures(ctx, tx, id, s.titlePictures(found.PosterPath, found.BackdropPath, found.Images)); err != nil {
			return err
		}
		credits := castCredits(found.Credits.Cast)
		for _, c := range found.CreatedBy {
			credits = append(credits, credit{person: c.ID, name: c.Name, kind: creditCrew, job: "Creator", department: "Writing"})
		}
		credits = append(credits, crewCredits(found.Credits.Crew)...)
		if err := s.replaceCredits(ctx, tx, creditOwner{show: id}, credits); err != nil {
			return err
		}
		return prunePeople(ctx, tx)
	})
	if err == nil && applied {
		s.publishShow(ctx, libraryID, id)
	}
	return err
}

func (s *Service) publishShow(ctx context.Context, libraryID, id string) {
	t, err := read(context.WithoutCancel(ctx), s, func(tx *sql.Tx) (*fractalv1.TvShow, error) {
		return show(ctx, tx, Everything, fractalv1.CatalogView_BASIC, id)
	})
	if err == nil {
		s.publish(showTopics, fractalv1.Event_RESOURCE_UPDATED, "TvShow", id, libraryID, t)
	}
}

// episodeRow is an episode to be looked up in its season.
type episodeRow struct {
	id                      string
	number, end             int
	locked, pendingMetadata bool
}

// lookupSeason looks up the pending episodes of a season.
func (s *Service) lookupSeason(ctx context.Context, p pending) error {
	var showTmdbID int64
	var showState int32
	err := s.db.Reader().QueryRowContext(ctx, "SELECT tmdb_id, metadata_state FROM tv_shows WHERE id = ?", p.id).Scan(&showTmdbID, &showState)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if showTmdbID == 0 {
		state := stateUnmatched
		if showState == statePending || showState == stateFailed {
			state = stateFailed // the show is still to be found
		}
		return s.db.Write(ctx, func(tx *sql.Tx) error {
			return exec(ctx, tx, `UPDATE episodes SET metadata_state = ? WHERE tv_show_id = ? AND season_number = ?
				AND metadata_state = ? AND metadata_locked = 0`, state, p.id, p.number, statePending)
		})
	}
	language, _ := s.language(ctx, p.libraryID)
	found, err := s.tmdb.Season(ctx, language, showTmdbID, p.number)
	if errors.Is(err, tmdb.ErrNotFound) {
		found, err = nil, nil
	}
	if err != nil {
		return err
	}
	return s.applySeason(ctx, p.id, p.libraryID, p.number, found, false)
}

// applySeason records a season and its episodes: the pending ones, or all of
// them when everything is refreshed.
func (s *Service) applySeason(ctx context.Context, showID, libraryID string, number int, found *tmdb.Season, all bool) error {
	var changed []string
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		if found != nil {
			var locked bool
			err := tx.QueryRowContext(ctx, "SELECT metadata_locked FROM seasons WHERE tv_show_id = ? AND season_number = ?",
				showID, number).Scan(&locked)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if !locked {
				title := found.Name
				if title == "" {
					title = "Season " + strconv.Itoa(number)
				}
				if err := exec(ctx, tx, `UPDATE seasons SET title = ?, overview = ?, air_date = ?, tmdb_id = ?,
					revision = revision + 1, update_time = ? WHERE tv_show_id = ? AND season_number = ?`,
					title, found.Overview, dateText(found.AirDate), found.ID, s.now().UnixMicro(), showID, number); err != nil {
					return err
				}
				if err := s.setPictures(ctx, tx, showID+"/"+strconv.Itoa(number),
					s.pictures(fractalv1.Image_POSTER, found.PosterPath, nil)); err != nil {
					return err
				}
				if err := s.replaceCredits(ctx, tx, creditOwner{show: showID, season: number}, castCredits(found.Credits.Cast)); err != nil {
					return err
				}
			}
		}
		episodes, err := collect(ctx, tx, `SELECT id, episode_number, end_episode_number, metadata_locked, metadata_state = 1
			FROM episodes WHERE tv_show_id = ? AND season_number = ?`, []any{showID, number},
			func(sc store.Scanner) (episodeRow, error) {
				var r episodeRow
				return r, sc.Scan(&r.id, &r.number, &r.end, &r.locked, &r.pendingMetadata)
			})
		if err != nil {
			return err
		}
		for _, e := range episodes {
			if e.locked || (!all && !e.pendingMetadata) {
				continue
			}
			if err := s.applyEpisode(ctx, tx, e, found); err != nil {
				return err
			}
			changed = append(changed, e.id)
		}
		return prunePeople(ctx, tx)
	})
	if err != nil {
		return err
	}
	for _, id := range changed {
		s.publishItem(ctx, fractalv1.Event_RESOURCE_UPDATED, libraryID, id)
	}
	return nil
}

func (s *Service) applyEpisode(ctx context.Context, tx *sql.Tx, row episodeRow, season *tmdb.Season) error {
	// A file may hold several episodes, whose details are joined.
	var parts []tmdb.Episode
	if season != nil {
		for _, e := range season.Episodes {
			if e.Number == row.number || (e.Number > row.number && e.Number <= row.end) {
				parts = append(parts, e)
			}
		}
		slices.SortFunc(parts, func(a, b tmdb.Episode) int { return a.Number - b.Number })
	}
	if len(parts) == 0 || parts[0].Number != row.number {
		return exec(ctx, tx, "UPDATE episodes SET metadata_state = ? WHERE id = ?", stateUnmatched, row.id)
	}
	var titles, overviews []string
	var minutes int
	var guests []tmdb.CastCredit
	var crew []tmdb.CrewCredit
	for _, e := range parts {
		if e.Name != "" {
			titles = append(titles, e.Name)
		}
		if e.Overview != "" {
			overviews = append(overviews, e.Overview)
		}
		minutes += e.Runtime
		guests = append(guests, e.GuestStars...)
		crew = append(crew, e.Crew...)
	}
	title := strings.Join(titles, " / ")
	if title == "" {
		title = "Episode " + strconv.Itoa(row.number)
	}
	var length any
	if minutes > 0 {
		length = (time.Duration(minutes) * time.Minute).Microseconds()
	}
	if err := exec(ctx, tx, `UPDATE episodes SET title = ?, overview = ?, air_date = ?, runtime = ?, tmdb_id = ?, metadata_state = ?
		WHERE id = ?`, title, strings.Join(overviews, "\n\n"), dateText(parts[0].AirDate), length, parts[0].ID, stateMatched, row.id); err != nil {
		return err
	}
	if err := s.setPictures(ctx, tx, row.id, s.pictures(fractalv1.Image_STILL, parts[0].StillPath, nil)); err != nil {
		return err
	}
	if err := s.replaceCredits(ctx, tx, creditOwner{item: row.id}, append(castCredits(guests), crewCredits(crew)...)); err != nil {
		return err
	}
	return s.touchItem(ctx, tx, row.id)
}

// lookupPeople fills in the biography and dates of people not looked up yet,
// without writing over what is there.
func (s *Service) lookupPeople(ctx context.Context) error {
	type person struct {
		id     string
		tmdbID int64
	}
	people, err := collect(ctx, s.db.Reader(), "SELECT id, tmdb_id FROM people WHERE details_time IS NULL AND tmdb_id > 0 ORDER BY id", nil,
		func(sc store.Scanner) (person, error) {
			var p person
			return p, sc.Scan(&p.id, &p.tmdbID)
		})
	if err != nil {
		return err
	}
	language, _ := s.language(ctx, "")
	failures := 0
loop:
	for _, p := range people {
		// Titles added meanwhile come before biographies.
		if len(s.kick) > 0 {
			return nil
		}
		found, err := s.tmdb.Person(ctx, language, p.tmdbID)
		switch {
		case errors.Is(err, tmdb.ErrNotFound):
			found = &tmdb.Person{}
		case err != nil:
			if failures++; ctx.Err() != nil || errors.Is(err, tmdb.ErrUnauthorized) || failures >= maxFailures {
				s.log.Warn("looking up people stopped", "error", err)
				break loop
			}
			continue
		}
		failures = 0
		err = s.db.Write(ctx, func(tx *sql.Tx) error {
			if found.Profile != "" {
				if err := s.setPictures(ctx, tx, p.id, s.pictures(fractalv1.Image_PROFILE, found.Profile, nil)); err != nil {
					return err
				}
			}
			return exec(ctx, tx, `UPDATE people SET
				biography = iif(biography = '', ?, biography), birth_date = coalesce(birth_date, ?),
				death_date = coalesce(death_date, ?), birth_place = iif(birth_place = '', ?, birth_place),
				known_for_department = iif(known_for_department = '', ?, known_for_department),
				imdb_id = iif(imdb_id = '', ?, imdb_id), details_time = ? WHERE id = ?`,
				found.Biography, dateText(found.Birthday), dateText(found.Deathday), found.BirthPlace, found.Department, found.IMDbID,
				s.now().UnixMicro(), p.id)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// canRefresh says why a title cannot be refreshed, if it cannot.
func (s *Service) canRefresh(locked bool) error {
	switch {
	case !s.hasKey():
		return apierr.FailedPrecondition("no TMDB API key is set")
	case locked:
		return apierr.FailedPrecondition("the metadata is locked")
	}
	return nil
}

// providerError explains a failed lookup to the caller of a refresh.
func providerError(err error) error {
	var e *apierr.Error
	if err == nil || errors.As(err, &e) || errors.Is(err, context.Canceled) {
		return err
	}
	out := apierr.New(code.Code_UNAVAILABLE, "the lookup at TMDB failed")
	if errors.Is(err, tmdb.ErrUnauthorized) {
		out = apierr.FailedPrecondition("TMDB refused the API key")
	}
	out.Cause = err
	return out
}

type refreshOp = operation.Op[*fractalv1.RefreshMetadataMetadata]

// RefreshMovie looks a movie up again, in an operation that returns it.
func (s *Service) RefreshMovie(ctx context.Context, v Viewer, owner, id string) (*fractalv1.Operation, error) {
	cur, err := s.GetMovie(ctx, v, id, fractalv1.CatalogView_BASIC)
	if err != nil {
		return nil, err
	}
	if err := s.canRefresh(cur.MetadataLocked); err != nil {
		return nil, err
	}
	libraryID := cur.Source.LibraryId
	return operation.Start(ctx, s.ops, owner, &fractalv1.RefreshMetadataMetadata{ItemId: id},
		func(ctx context.Context, _ *refreshOp) (*fractalv1.Movie, error) {
			row, err := readMovieRow(ctx, s.db.Reader(), id)
			if err != nil {
				return nil, internal(err)
			}
			language, region := s.language(ctx, libraryID)
			found, err := s.findMovie(ctx, s.tmdb, language, row)
			if err != nil {
				return nil, providerError(err)
			}
			if err := s.applyMovie(ctx, id, libraryID, region, found); err != nil {
				return nil, internal(err)
			}
			s.KickMetadata() // for the biographies of anyone new
			return s.GetMovie(ctx, v, id, fractalv1.CatalogView_FULL)
		})
}

// RefreshTvShow looks a show and all its episodes up again, in an operation
// that returns the show. Locked seasons and episodes are left alone.
func (s *Service) RefreshTvShow(ctx context.Context, v Viewer, owner, id string) (*fractalv1.Operation, error) {
	cur, err := s.GetTvShow(ctx, v, id, fractalv1.CatalogView_BASIC)
	if err != nil {
		return nil, err
	}
	if err := s.canRefresh(cur.MetadataLocked); err != nil {
		return nil, err
	}
	return operation.Start(ctx, s.ops, owner, &fractalv1.RefreshMetadataMetadata{ItemId: id},
		func(ctx context.Context, _ *refreshOp) (*fractalv1.TvShow, error) {
			if err := s.refreshShow(ctx, id); err != nil {
				return nil, providerError(err)
			}
			s.KickMetadata()
			return s.GetTvShow(ctx, v, id, fractalv1.CatalogView_FULL)
		})
}

func (s *Service) refreshShow(ctx context.Context, id string) error {
	var libraryID string
	if err := s.db.Reader().QueryRowContext(ctx, "SELECT library_id FROM tv_shows WHERE id = ?", id).Scan(&libraryID); err != nil {
		return internal(err)
	}
	row, err := readShowRow(ctx, s.db.Reader(), id)
	if err != nil {
		return internal(err)
	}
	language, region := s.language(ctx, libraryID)
	found, err := s.findShowDetails(ctx, s.tmdb, language, row)
	if err != nil {
		return err
	}
	if err := s.applyShow(ctx, id, libraryID, region, found); err != nil || found == nil {
		return err
	}
	numbers, err := collect(ctx, s.db.Reader(), "SELECT season_number FROM seasons WHERE tv_show_id = ? ORDER BY 1", []any{id},
		func(sc store.Scanner) (int, error) {
			var n int
			return n, sc.Scan(&n)
		})
	if err != nil {
		return internal(err)
	}
	for _, number := range numbers {
		season, err := s.tmdb.Season(ctx, language, found.ID, number)
		if errors.Is(err, tmdb.ErrNotFound) {
			season, err = nil, nil
		}
		if err != nil {
			return err
		}
		if err := s.applySeason(ctx, id, libraryID, number, season, true); err != nil {
			return internal(err)
		}
	}
	return nil
}

// alternates is the list of other titles that search finds a title by.
func alternates(titles []tmdb.AlternativeTitle, more ...string) string {
	out := more
	for _, t := range titles {
		out = append(out, t.Title)
	}
	out = slices.DeleteFunc(out, func(t string) bool { return t == "" })
	slices.Sort(out)
	return jsonList(slices.Compact(out))
}
