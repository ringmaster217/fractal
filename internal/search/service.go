// Package search is the search over the catalog (spec section 4.6): an index of
// titles and names held in memory, kept current from the search_changes table,
// which triggers fill.
package search

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	"github.com/ringmaster217/fractal/internal/filter"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

const (
	// MaxQuery is how long a query may be, in characters.
	MaxQuery = 500
	// MaxSuggestions is the most that SearchSuggest returns.
	MaxSuggestions = 50

	perType = 5 // results of a type when several are asked for

	refreshEvery    = time.Second
	popularityEvery = 5 * time.Minute
	// How long, and how many, rankings are kept for their later pages.
	RankingLife = 15 * time.Minute
	maxRankings = 200
)

// Options configures a Service.
type Options struct {
	DB       *store.DB
	Catalog  *catalog.Service
	Settings *settings.Service // nil: the defaults
	Log      *slog.Logger      // nil discards
	Now      func() time.Time  // nil: time.Now
}

// Service answers searches. Until the index has been built (Refresh, which Run
// calls), it answers from the database by substrings.
type Service struct {
	o Options

	refreshing sync.Mutex // held while the index is brought up to date
	seq        int64      // of the changes the index has, under refreshing
	counted    time.Time  // when popularity was counted, under refreshing

	mu         sync.RWMutex
	ix         *index // nil until built
	built      contents
	popularity map[string]int

	rankings sync.Mutex
	kept     map[string]*ranking
}

// New returns a Service whose index is not yet built.
func New(o Options) *Service {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Service{o: o, kept: map[string]*ranking{}}
}

func (s *Service) settings() *fractalv1.SearchSettings {
	if s.o.Settings == nil {
		return &fractalv1.SearchSettings{FuzzyEnabled: true, MaxEditDistance: 2, IndexFilePaths: true, IndexOverviews: true, SuggestLimit: 10}
	}
	return s.o.Settings.Current().GetSearch()
}

// Run builds the index and keeps it current until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	ticker := time.NewTicker(refreshEvery)
	defer ticker.Stop()
	for {
		if err := s.Refresh(ctx); err != nil && ctx.Err() == nil {
			s.o.Log.Warn("indexing for search", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Refresh builds the index, or applies to it what has changed since.
func (s *Service) Refresh(ctx context.Context) error {
	s.refreshing.Lock()
	defer s.refreshing.Unlock()
	cfg := s.settings()
	want := contents{paths: cfg.GetIndexFilePaths(), overviews: cfg.GetIndexOverviews()}
	s.mu.RLock()
	rebuild := s.ix == nil || s.built != want
	s.mu.RUnlock()

	var (
		changed keys
		docs    []*document
		seq     = s.seq
		counts  map[string]int
	)
	if !rebuild {
		// Most often there is nothing to do, and no transaction is needed.
		var latest int64
		if err := s.o.DB.Reader().QueryRowContext(ctx, "SELECT coalesce(max(seq), 0) FROM search_changes").Scan(&latest); err != nil {
			return err
		}
		if latest == s.seq && s.o.Now().Sub(s.counted) < popularityEvery {
			return nil
		}
	}
	err := s.o.DB.Read(ctx, func(tx *sql.Tx) error {
		if rebuild {
			if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq), 0) FROM search_changes").Scan(&seq); err != nil {
				return err
			}
		} else {
			changed = keys{}
			err := rows(ctx, tx, "SELECT seq, key FROM search_changes WHERE seq > ? ORDER BY seq", []any{s.seq},
				func(scan func(...any) error) error {
					var key string
					err := scan(&seq, &key)
					changed = append(changed, key)
					return err
				})
			if err != nil {
				return err
			}
		}
		var err error
		if rebuild || len(changed) > 0 {
			if docs, err = load(ctx, tx, changed, want); err != nil {
				return err
			}
		}
		if rebuild || s.o.Now().Sub(s.counted) >= popularityEvery {
			counts, err = popularity(ctx, tx)
		}
		return err
	})
	if err != nil {
		return err
	}

	if rebuild {
		ix := newIndex()
		for _, d := range docs {
			ix.put(d)
		}
		ix.settle()
		s.mu.Lock()
		s.ix, s.built = ix, want
		s.mu.Unlock()
	} else if len(changed) > 0 {
		s.mu.Lock()
		// What is not there to read is gone.
		for _, key := range changed {
			s.ix.remove(key)
		}
		for _, d := range docs {
			s.ix.put(d)
		}
		s.ix.settle()
		s.mu.Unlock()
	}
	s.seq = seq
	if counts != nil {
		s.mu.Lock()
		s.popularity = counts
		s.mu.Unlock()
		s.counted = s.o.Now()
	}
	return nil
}

// popularity counts who has watched each title, which breaks ties.
func popularity(ctx context.Context, tx *sql.Tx) (map[string]int, error) {
	out := map[string]int{}
	err := rows(ctx, tx, `SELECT item_id, count(*) FROM watch_states
			WHERE item_id IS NOT NULL AND (played = 1 OR play_count > 0 OR position > 0) GROUP BY item_id
		UNION ALL SELECT e.tv_show_id, count(DISTINCT w.user_id) FROM watch_states w JOIN episodes e ON e.id = w.item_id
			WHERE w.played = 1 OR w.play_count > 0 OR w.position > 0 GROUP BY e.tv_show_id`, nil,
		func(scan func(...any) error) error {
			var key string
			var n int
			err := scan(&key, &n)
			out[key] = n
			return err
		})
	return out, err
}

// Forget drops the index, as at start-up: until the next Refresh, searches go
// to the database.
func (s *Service) Forget() {
	s.refreshing.Lock()
	defer s.refreshing.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ix = nil
}

// Query is a search (#59).
type Query struct {
	Text       string
	Types      []resultType // empty: all
	MaxPerType int          // 0: the default
	Filter     map[resultType]filter.SQL
	View       fractalv1.CatalogView
	Size       int
}

// Page says where a later page of a search starts. The zero value is the first.
type Page struct {
	Ranking string `json:"r,omitempty"`
	Offset  int    `json:"o,omitempty"`
}

// ranking is what a search found, kept so that its pages agree.
type ranking struct {
	viewer  string
	hits    []ranked
	matched map[string]bool
	counts  map[string]int32
	interp  *fractalv1.QueryInterpretation
	expires time.Time
}

func viewerKey(v catalog.Viewer) string { return v.UserID + "\x00" + strings.Join(v.LibraryIDs, ",") }

// terms is the words of a query.
func terms(text string) ([]string, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return nil, apierr.InvalidField("query", "is required")
	case utf8.RuneCountInString(text) > MaxQuery:
		return nil, apierr.InvalidField("query", "is longer than %d characters", MaxQuery)
	}
	var out []string
	for _, t := range tokenize(text) {
		if !slices.Contains(out, t.word) && len(out) < MaxTerms {
			out = append(out, t.word)
		}
	}
	return out, nil
}

func (s *Service) options(v catalog.Viewer, words []string) options {
	cfg := s.settings()
	o := options{terms: words, visible: v.Sees}
	if cfg.GetFuzzyEnabled() {
		o.fuzzy = int(cfg.GetMaxEditDistance())
	}
	return o
}

// run matches against the index, or, while there is none, against what of the
// database holds the words as written.
func (s *Service) run(ctx context.Context, o options, limit int) (hits []ranked, matched map[string]bool, degraded bool, err error) {
	s.mu.RLock()
	built := s.ix != nil
	s.mu.RUnlock()
	if built {
		s.mu.RLock()
		defer s.mu.RUnlock()
		hits, matched = s.ix.match(o, s.popularity, limit)
		return hits, matched, false, nil
	}
	ix, err := s.substrings(ctx, o.terms)
	if err != nil {
		return nil, nil, true, err
	}
	o.fuzzy, o.substring = 0, true
	hits, matched = ix.match(o, nil, limit)
	return hits, matched, true, nil
}

// substringLimit is the most titles of a kind that a search without an index
// considers.
const substringLimit = "500"

// substrings indexes the titles and names that hold every word, and the titles
// of the people among them.
func (s *Service) substrings(ctx context.Context, words []string) (*index, error) {
	ix := newIndex()
	err := s.o.DB.Read(ctx, func(tx *sql.Tx) error {
		found := keys{}
		for _, q := range []struct{ key, from, column string }{
			{"id", "movies", "title"},
			{"id", "tv_shows", "title"},
			{"id", "episodes", "title"},
			{"tv_show_id || '/' || season_number", "seasons", "title"},
			{"id", "people", "name"},
		} {
			var conds []string
			var args []any
			for _, w := range words {
				conds = append(conds, "instr("+filter.FoldFunc+"("+q.column+"), ?) > 0")
				args = append(args, filter.Fold(w))
			}
			if len(conds) == 0 {
				continue
			}
			err := rows(ctx, tx, "SELECT "+q.key+" FROM "+q.from+" WHERE "+strings.Join(conds, " AND ")+" LIMIT "+substringLimit, args,
				func(scan func(...any) error) error {
					var key string
					err := scan(&key)
					found = append(found, key)
					return err
				})
			if err != nil {
				return err
			}
		}
		// The titles of the people found, so that it shows who may be seen.
		err := rows(ctx, tx, `SELECT DISTINCT coalesce(item_id, tv_show_id || coalesce('/' || season_number, ''))
			FROM credits WHERE person_id IN (SELECT value FROM json_each(?))`, []any{list(found)},
			func(scan func(...any) error) error {
				var key string
				err := scan(&key)
				found = append(found, key)
				return err
			})
		if err != nil {
			return err
		}
		docs, err := load(ctx, tx, found, contents{})
		for _, d := range docs {
			ix.put(d)
		}
		return err
	})
	ix.settle()
	return ix, err
}

// filtered is those of hits that pass the filter.
func (s *Service) filtered(ctx context.Context, hits []ranked, conds map[resultType]filter.SQL) ([]ranked, error) {
	if len(conds) == 0 {
		return hits, nil
	}
	of := map[resultType][]string{}
	for _, h := range hits {
		of[h.doc.kind] = append(of[h.doc.kind], h.doc.key)
	}
	pass := map[string]bool{}
	err := s.o.DB.Read(ctx, func(tx *sql.Tx) error {
		for kind, found := range of {
			src, cond := filterSources[kind], conds[kind]
			err := rows(ctx, tx, "SELECT "+src.key+" FROM "+src.from+
				" WHERE "+src.key+" IN (SELECT value FROM json_each(?)) AND "+cond.Text,
				append([]any{list(found)}, cond.Args...), func(scan func(...any) error) error {
					var key string
					err := scan(&key)
					pass[key] = true
					return err
				})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return slices.DeleteFunc(hits, func(h ranked) bool { return !pass[h.doc.key] }), err
}

var allTypes = []resultType{typeMovie, typeShow, typeSeason, typeEpisode, typePerson}

func (s *Service) rank(ctx context.Context, v catalog.Viewer, q Query) (*ranking, error) {
	words, err := terms(q.Text)
	if err != nil {
		return nil, err
	}
	// What was just changed is found.
	s.mu.RLock()
	built := s.ix != nil
	s.mu.RUnlock()
	if built {
		if err := s.Refresh(ctx); err != nil {
			return nil, err
		}
	}
	o := s.options(v, words)
	wanted := allTypes
	if len(q.Types) > 0 {
		wanted = q.Types
	}
	o.types = map[resultType]bool{}
	for _, t := range wanted {
		o.types[t] = true
	}
	hits, matched, degraded, err := s.run(ctx, o, 0)
	if err != nil {
		return nil, err
	}
	if hits, err = s.filtered(ctx, hits, q.Filter); err != nil {
		return nil, err
	}

	out := &ranking{
		viewer: viewerKey(v), matched: matched, counts: map[string]int32{},
		interp: &fractalv1.QueryInterpretation{NormalizedQuery: strings.Join(words, " "), Degraded: degraded},
	}
	for t := range o.types {
		out.counts[t.String()] = 0
	}
	// The best result is misspelt only if nothing matched as written.
	if len(hits) > 0 && hits[0].tier == classFuzzy {
		out.interp.Corrected, out.interp.FuzzyTermCount = true, int32(hits[0].fuzzy)
	}
	limit := q.MaxPerType
	if limit == 0 && (len(q.Types) == 0 || len(o.types) > 1) {
		limit = perType
	}
	taken := map[resultType]int{}
	for _, h := range hits {
		out.counts[h.doc.kind.String()]++
		if limit == 0 || taken[h.doc.kind] < limit {
			taken[h.doc.kind]++
			out.hits = append(out.hits, h)
		}
	}
	return out, nil
}

// keep holds a ranking for its later pages and returns its name.
func (s *Service) keep(r *ranking) string {
	s.rankings.Lock()
	defer s.rankings.Unlock()
	now := s.o.Now()
	oldest, at := "", now.Add(2*RankingLife)
	for id, k := range s.kept {
		switch {
		case now.After(k.expires):
			delete(s.kept, id)
		case k.expires.Before(at):
			oldest, at = id, k.expires
		}
	}
	if len(s.kept) >= maxRankings {
		delete(s.kept, oldest)
	}
	r.expires = now.Add(RankingLife)
	id := rand.Text()
	s.kept[id] = r
	return id
}

func (s *Service) recall(v catalog.Viewer, id string) (*ranking, error) {
	s.rankings.Lock()
	defer s.rankings.Unlock()
	r := s.kept[id]
	if r == nil || r.viewer != viewerKey(v) || s.o.Now().After(r.expires) {
		return nil, apierr.InvalidField("pageToken", "has expired; search again")
	}
	return r, nil
}

// Search ranks what matches and returns a page of it (#59). The second result
// is where the next page starts, or nil.
func (s *Service) Search(ctx context.Context, v catalog.Viewer, q Query, page Page) (*fractalv1.SearchResponse, *Page, error) {
	var (
		r   *ranking
		err error
	)
	if page.Ranking == "" {
		r, err = s.rank(ctx, v, q)
	} else {
		r, err = s.recall(v, page.Ranking)
	}
	if err != nil {
		return nil, nil, internal(err)
	}
	from := min(max(page.Offset, 0), len(r.hits))
	to := min(from+q.Size, len(r.hits))
	var next *Page
	if to < len(r.hits) {
		if page.Ranking == "" {
			page.Ranking = s.keep(r)
		}
		next = &Page{Ranking: page.Ranking, Offset: to}
	}
	results, err := s.results(ctx, v, q.View, r, r.hits[from:to])
	if err != nil {
		return nil, nil, internal(err)
	}
	total := int32(0)
	for _, n := range r.counts {
		total += n
	}
	return &fractalv1.SearchResponse{
		Results: results, GroupCounts: r.counts, QueryInterpretation: r.interp, TotalSize: &total,
	}, next, nil
}

// results reads what the hits name, as the viewer sees it now.
func (s *Service) results(ctx context.Context, v catalog.Viewer, view fractalv1.CatalogView, r *ranking, hits []ranked,
) ([]*fractalv1.SearchResult, error) {
	var refs catalog.Refs
	season := func(d *document) catalog.SeasonRef {
		return catalog.SeasonRef{Show: d.show, Season: strings.TrimPrefix(d.key, d.show+"/")}
	}
	for _, h := range hits {
		switch d := h.doc; d.kind {
		case typeMovie:
			refs.Movies = append(refs.Movies, d.key)
		case typeShow:
			refs.Shows = append(refs.Shows, d.key)
		case typeSeason:
			refs.Seasons = append(refs.Seasons, season(d))
		case typeEpisode:
			refs.Episodes = append(refs.Episodes, d.key)
		case typePerson:
			refs.People = append(refs.People, d.key)
		}
	}
	found, err := s.o.Catalog.Lookup(ctx, v, view, refs)
	if err != nil {
		return nil, err
	}
	out := []*fractalv1.SearchResult{}
	for _, h := range hits {
		d := h.doc
		result := &fractalv1.SearchResult{Type: d.kind, Score: float64(int(h.score*1000+0.5)) / 1000, MatchReasons: h.matchReasons()}
		switch d.kind {
		case typeMovie:
			if m := found.Movies[d.key]; m != nil {
				result.Resource = &fractalv1.SearchResult_Movie{Movie: m}
			}
		case typeShow:
			if t := found.Shows[d.key]; t != nil {
				result.Resource = &fractalv1.SearchResult_TvShow{TvShow: t}
			}
		case typeSeason:
			if sn := found.Seasons[season(d)]; sn != nil {
				result.Resource = &fractalv1.SearchResult_Season{Season: sn}
			}
		case typeEpisode:
			if e := found.Episodes[d.key]; e != nil {
				result.Resource = &fractalv1.SearchResult_Episode{Episode: e}
			}
		case typePerson:
			if p := found.People[d.key]; p != nil {
				result.Resource = &fractalv1.SearchResult_Person{Person: p}
			}
		}
		if result.Resource == nil { // gone since it was ranked
			continue
		}
		for _, f := range d.fields {
			info := fieldInfo[f.kind]
			if h.kinds&(1<<f.kind) == 0 || info.highlight == "" || result.Highlights[info.highlight] != "" {
				continue
			}
			if marked := highlight(f.text, r.matched, info.long); marked != "" {
				if result.Highlights == nil {
					result.Highlights = map[string]string{}
				}
				result.Highlights[info.highlight] = marked
			}
		}
		out = append(out, result)
	}
	return out, nil
}

// Suggest names what a query being typed may mean (#60). It reads the index
// alone.
func (s *Service) Suggest(ctx context.Context, v catalog.Viewer, text string, limit int) (*fractalv1.SearchSuggestResponse, error) {
	words, err := terms(text)
	if err != nil {
		return nil, err
	}
	switch {
	case limit < 0:
		return nil, apierr.InvalidField("limit", "must not be negative")
	case limit == 0:
		limit = int(s.settings().GetSuggestLimit())
	}
	limit = min(limit, MaxSuggestions)
	o := s.options(v, words)
	o.fuzzy, o.own = 0, true
	hits, _, _, err := s.run(ctx, o, limit)
	if err != nil {
		return nil, internal(err)
	}
	out := &fractalv1.SearchSuggestResponse{Suggestions: []*fractalv1.SearchSuggestion{}}
	for _, h := range hits {
		d := h.doc
		suggestion := &fractalv1.SearchSuggestion{Type: d.kind, Id: d.key, Text: d.title, Subtitle: d.subtitle, ImagePath: d.image}
		if d.kind == typeSeason {
			suggestion.Id, suggestion.TvShowId = strings.TrimPrefix(d.key, d.show+"/"), d.show
		}
		out.Suggestions = append(out.Suggestions, suggestion)
	}
	return out, nil
}

func internal(err error) error {
	var e *apierr.Error
	if errors.As(err, &e) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return apierr.Internal(err)
}
