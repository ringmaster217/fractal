package api

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/search"
)

type searchEnv struct {
	*catalogEnv
	films, private, shows map[string]string // item IDs by file name
	breaking, expanse     string
	member                string // a token that does not see "private"
}

// newSearchEnv has the titles of the spec's examples, with what a metadata
// lookup would have left.
func newSearchEnv(t *testing.T) *searchEnv {
	t.Helper()
	e := &searchEnv{catalogEnv: newCatalogEnv(t)}
	e.library("films", "MOVIES", "films")
	e.library("private", "MOVIES", "private")
	e.library("shows", "TV_SHOWS", "shows")
	for i, name := range []string{
		"films/Trumbo (2015).mkv", "films/Drive (2011).mkv", "films/Blade (1998).mkv", "films/Blade Runner (1982).mkv",
		"films/Spider-Man (2002).mkv", "films/Amélie (2001).mkv", "films/千と千尋の神隠し (2001).mkv",
		"private/Cranston Secrets (2020).mkv",
		"shows/Breaking Bad/Season 1/Breaking Bad S01E01.mkv", "shows/Breaking Bad/Season 1/Breaking Bad S01E02.mkv",
		"shows/The Expanse/Season 1/The Expanse S01E01.mkv",
	} {
		e.file(name, fmt.Sprint(i))
	}
	for _, id := range []string{"films", "private", "shows"} {
		e.scan(id)
	}
	e.films, e.private, e.shows = e.items("films"), e.items("private"), e.items("shows")
	for _, show := range decode(e.authEnv, e.get("/v1/tvShows", e.token), &fractalv1.ListTvShowsResponse{}).TvShows {
		if show.Title == "Breaking Bad" {
			e.breaking = show.Id
		} else {
			e.expanse = show.Id
		}
	}

	e.exec("INSERT INTO people (id, name, sort_name, create_time, update_time) VALUES ('p_bc', 'Bryan Cranston', 'Cranston, Bryan', 1, 1)")
	e.exec("INSERT INTO people (id, name, sort_name, create_time, update_time) VALUES ('p_secret', 'Secret Keeper', 'Keeper, Secret', 1, 1)")
	credit := func(id, person string, item, show any) {
		e.exec("INSERT INTO credits (credit_id, person_id, item_id, tv_show_id, credit_type) VALUES (?, ?, ?, ?, 1)", id, person, item, show)
	}
	credit("c1", "p_bc", e.films["Trumbo (2015).mkv"], nil)
	credit("c2", "p_bc", e.films["Drive (2011).mkv"], nil)
	credit("c3", "p_bc", nil, e.breaking)
	credit("c4", "p_bc", e.private["Cranston Secrets (2020).mkv"], nil)
	credit("c5", "p_secret", e.private["Cranston Secrets (2020).mkv"], nil)
	// An episode of a show the person is already credited on.
	credit("c6", "p_bc", e.shows["Breaking Bad S01E02.mkv"], nil)

	released := func(id, date, genres, overview string) {
		e.exec("UPDATE movies SET release_date = ?, genres = ?, overview = ? WHERE id = ?", date, genres, overview, id)
	}
	released(e.films["Blade (1998).mkv"], "1998-08-21", `["Action"]`, "A hunter of <vampires> & worse.")
	released(e.films["Blade Runner (1982).mkv"], "1982-06-25", `["Science Fiction"]`, "")
	released(e.films["Trumbo (2015).mkv"], "2015-11-06", `["Drama"]`, strings.Repeat("Hollywood. ", 40)+"A blacklisted screenwriter writes on.")
	released(e.films["Drive (2011).mkv"], "2011-09-16", "[]", "")
	e.exec("UPDATE tv_shows SET first_air_date = '2008-01-20' WHERE id = ?", e.breaking)
	e.exec("UPDATE episodes SET title = 'Pilot' WHERE id = ?", e.shows["Breaking Bad S01E01.mkv"])
	e.exec("UPDATE movies SET alternate_titles = ? WHERE id = ?", `["Sen to Chihiro no Kamikakushi","Spirited Away"]`,
		e.films["千と千尋の神隠し (2001).mkv"])

	member := e.createUser(e.token, "mia", "MEMBER")
	e.status(e.patch("/v1/users/"+member.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["films","shows"]}`), 200)
	e.member = e.signInAs("mia").AccessToken
	e.index()
	return e
}

func (e *searchEnv) index() {
	e.t.Helper()
	if err := e.search.Refresh(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *searchEnv) find(token, params string) *fractalv1.SearchResponse {
	e.t.Helper()
	return decode(e.authEnv, e.get("/v1:search?"+params, token), &fractalv1.SearchResponse{})
}

func (e *searchEnv) q(token, query string) *fractalv1.SearchResponse {
	e.t.Helper()
	return e.find(token, "query="+url.QueryEscape(query))
}

func resultName(r *fractalv1.SearchResult) string {
	switch {
	case r.GetMovie() != nil:
		return r.GetMovie().Title
	case r.GetTvShow() != nil:
		return r.GetTvShow().Title
	case r.GetSeason() != nil:
		return "season " + r.GetSeason().Id
	case r.GetEpisode() != nil:
		return fmt.Sprintf("episode %d %s", r.GetEpisode().EpisodeNumber, r.GetEpisode().Title)
	case r.GetPerson() != nil:
		return r.GetPerson().Name
	}
	return "?"
}

func results(res *fractalv1.SearchResponse) string {
	var out []string
	for _, r := range res.Results {
		out = append(out, resultName(r))
	}
	return strings.Join(out, ", ")
}

func TestSearch(t *testing.T) {
	e := newSearchEnv(t)

	// The first example of the spec: the person, then their titles.
	res := e.find(e.token, "query=cranston&types=MOVIE,TV_SHOW,PERSON&pageSize=20")
	// A title outweighs a name; a name outweighs a credit; newer titles first.
	if got := results(res); got != "Cranston Secrets, Bryan Cranston, Trumbo, Drive, Breaking Bad" {
		t.Errorf("cranston: %s", got)
	}
	res = e.find(e.member, "query=cranston&types=MOVIE,TV_SHOW,PERSON&pageSize=20")
	if got := results(res); got != "Bryan Cranston, Trumbo, Drive, Breaking Bad" || res.GetTotalSize() != 4 ||
		res.GroupCounts["MOVIE"] != 2 || res.GroupCounts["TV_SHOW"] != 1 || res.GroupCounts["PERSON"] != 1 || len(res.GroupCounts) != 3 {
		t.Errorf("hidden library: %s %v %d", got, res.GroupCounts, res.GetTotalSize())
	}
	person := res.Results[0]
	if person.Type != fractalv1.SearchResult_PERSON || person.Highlights["name"] != "Bryan <em>Cranston</em>" ||
		person.GetPerson().CreditCount != 4 || fmt.Sprint(person.MatchReasons) != "[PERSON_NAME]" {
		t.Errorf("person: %v", person)
	}
	if show := res.Results[3]; fmt.Sprint(show.MatchReasons) != "[CAST_CREDIT]" || show.Score >= person.Score {
		t.Errorf("credit: %v", show)
	}
	if res.QueryInterpretation.NormalizedQuery != "cranston" || res.QueryInterpretation.Corrected || res.QueryInterpretation.Degraded {
		t.Errorf("interpretation: %v", res.QueryInterpretation)
	}
	// Someone credited only on hidden titles is not there at all.
	if res := e.q(e.member, "keeper"); len(res.Results) != 0 || res.GetTotalSize() != 0 || res.GroupCounts["PERSON"] != 0 {
		t.Errorf("hidden person: %v", res)
	}
	if got := results(e.q(e.token, "keeper")); got != "Secret Keeper, Cranston Secrets" {
		t.Errorf("person: %s", got)
	}

	// The second: misspelt.
	res = e.find(e.member, "query=breking%20bad&types=TV_SHOW")
	if got := results(res); got != "Breaking Bad" || !res.QueryInterpretation.Corrected || res.QueryInterpretation.FuzzyTermCount != 1 {
		t.Errorf("breking bad: %s %v", got, res.QueryInterpretation)
	}

	for query, want := range map[string]string{
		"Braeking":                 "Breaking Bad", // a transposition is one edit
		"bad breaking":             "Breaking Bad", // words in any order
		"expanse":                  "The Expanse",
		"the expanse":              "The Expanse",
		"spiderman":                "Spider-Man",
		"spider man":               "Spider-Man",
		"amelie":                   "Amélie",
		"spirited away":            "千と千尋の神隠し",
		"chihiro kamikakushi":      "千と千尋の神隠し", // a romaji query finds a Japanese title
		"千尋":                       "千と千尋の神隠し",
		"cranston breaking":        "Breaking Bad",
		"breaking bad pilot":       "episode 1 Pilot", // the show's title helps an episode
		"blacklisted screenwriter": "Trumbo",
		"breaking bad season 1":    "season 1",
		"nothing like it":          "",
		"bla":                      "Blade, Blade Runner, Trumbo", // titles before "blacklisted" in prose
		"rain":                     "",                            // under four letters nothing is guessed; "rain" has no near word
	} {
		if got := results(e.q(e.member, query)); got != want {
			t.Errorf("%q: %q, want %q", query, got, want)
		}
	}

	// Exact, then beginnings, then misspellings.
	if got := results(e.find(e.member, "query=blade&types=MOVIE")); got != "Blade, Blade Runner" {
		t.Errorf("tiers: %s", got)
	}
	// The filter applies to what matched, and to the counts.
	res = e.find(e.member, `query=blade&filter=`+url.QueryEscape(`releaseDate >= "2010-01-01"`))
	if len(res.Results) != 0 || res.GetTotalSize() != 0 {
		t.Errorf("filtered out: %v", res)
	}
	res = e.find(e.member, `query=blade&filter=`+url.QueryEscape(`genres:"Science Fiction"`))
	if got := results(res); got != "Blade Runner" || res.GroupCounts["MOVIE"] != 1 {
		t.Errorf("genre: %s %v", got, res.GroupCounts)
	}

	// Paths count, and say so. Snippets are escaped.
	res = e.q(e.member, "mkv s01e02")
	if len(res.Results) != 0 {
		t.Errorf("extension: %s", results(res))
	}
	res = e.q(e.member, "s01e02")
	if got := results(res); got != "episode 2 Episode 2" || fmt.Sprint(res.Results[0].MatchReasons) != "[FILE_PATH]" ||
		res.Results[0].Highlights["filePath"] != "Breaking Bad <em>S01E02</em>" {
		t.Errorf("path: %v", res)
	}
	res = e.q(e.member, "vampires")
	if got := res.Results[0].Highlights["overview"]; got != "A hunter of &lt;<em>vampires</em>&gt; &amp; worse." {
		t.Errorf("escaped: %q", got)
	}
	res = e.q(e.member, "screenwriter")
	if got := res.Results[0].Highlights["overview"]; !strings.HasPrefix(got, "… ") || !strings.Contains(got, "<em>screenwriter</em>") || len(got) > 250 {
		t.Errorf("snippet: %q", got)
	}

	// The view, and leaving out what was watched.
	res = e.q(e.member, "trumbo")
	if m := res.Results[0].GetMovie(); m.Cast != nil || m.UserState == nil || res.Results[0].Score != 1 {
		t.Errorf("basic: %v", res.Results[0])
	}
	res = e.find(e.member, "query=trumbo&view=FULL&includeUserState=false")
	if m := res.Results[0].GetMovie(); len(m.Cast) != 1 || m.UserState != nil {
		t.Errorf("full: %v", m)
	}

	// Without access, and what is invalid.
	e.createUser(e.token, "nobody", "GUEST")
	e.status(e.patch("/v1/users/"+e.userID("nobody")+"?updateMask=permissionOverrides", e.token,
		`{"permissionOverrides":["-LIBRARY_READ"]}`), 200)
	nobody := e.signInAs("nobody").AccessToken
	for _, path := range []string{"/v1:search?query=a", "/v1:searchSuggest?query=a"} {
		e.errStatus(e.get(path, nobody), 403, "PERMISSION_DENIED")
		e.errStatus(e.get(path, ""), 401, "UNAUTHENTICATED")
	}
	for path, field := range map[string]string{
		"/v1:search":              "query",
		"/v1:search?query=%20%20": "query",
		"/v1:search?query=" + strings.Repeat("a", 501):     "query",
		"/v1:search?query=a&orderBy=title":                 "orderBy",
		"/v1:search?query=a&types=ALBUM":                   "types",
		"/v1:search?query=a&types=RESULT_TYPE_UNSPECIFIED": "types",
		"/v1:search?query=a&maxPerType=-1":                 "maxPerType",
		"/v1:search?query=a&pageSize=-1":                   "pageSize",
		"/v1:search?query=a&pageToken=nonsense":            "pageToken",
		"/v1:search?query=a&filter=colour%3Dred":           "filter",
		"/v1:searchSuggest":                                "query",
		"/v1:searchSuggest?query=a&limit=-1":               "limit",
		"/v1:searchSuggest?query=a&types=MOVIE":            "types",
	} {
		e.errField(e.get(path, e.token), field)
	}
}

func (e *searchEnv) userID(name string) string {
	e.t.Helper()
	var id string
	if err := e.db.Reader().QueryRowContext(e.t.Context(), "SELECT id FROM users WHERE username = ?", name).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestSearchPages(t *testing.T) {
	e := newSearchEnv(t)
	for i := range 7 {
		e.file(fmt.Sprintf("films/Blade Copy %d (2000).mkv", i), fmt.Sprint("copy", i))
	}
	e.scan("films")
	e.index()

	// A type is capped when several are asked for, but not one alone.
	res := e.q(e.member, "blade")
	if len(res.Results) != 5 || res.GroupCounts["MOVIE"] != 9 || res.GetTotalSize() != 9 || res.NextPageToken != "" {
		t.Errorf("capped: %d %v", len(res.Results), res.GroupCounts)
	}
	if res = e.find(e.member, "query=blade&types=MOVIE"); len(res.Results) != 9 {
		t.Errorf("one type: %d", len(res.Results))
	}
	if res = e.find(e.member, "query=blade&maxPerType=2"); len(res.Results) != 2 {
		t.Errorf("maxPerType: %d", len(res.Results))
	}

	// Later pages keep the ranking of the first.
	first := e.find(e.member, "query=blade&types=MOVIE&pageSize=4")
	if len(first.Results) != 4 || first.NextPageToken == "" {
		t.Fatalf("first page: %v", first)
	}
	e.exec("UPDATE movies SET title = 'Blade' WHERE title = 'Blade Copy 6'")
	e.index()
	second := e.find(e.member, "query=blade&types=MOVIE&pageSize=4&pageToken="+first.NextPageToken)
	third := e.find(e.member, "query=blade&types=MOVIE&pageSize=4&pageToken="+second.NextPageToken)
	seen := map[string]bool{}
	for _, page := range []*fractalv1.SearchResponse{first, second, third} {
		for _, r := range page.Results {
			seen[r.GetMovie().Id] = true
		}
	}
	if len(seen) != 9 || len(third.Results) != 1 || third.NextPageToken != "" || second.GetTotalSize() != 9 {
		t.Errorf("pages: %d titles, %v", len(seen), third)
	}
	// A token is one user's, for one query.
	e.errField(e.get("/v1:search?query=blade&types=MOVIE&pageSize=4&pageToken="+first.NextPageToken, e.token), "pageToken")
	e.errField(e.get("/v1:search?query=blad&types=MOVIE&pageSize=4&pageToken="+first.NextPageToken, e.member), "pageToken")
	e.clock.Advance(search.RankingLife + 1)
	e.errField(e.get("/v1:search?query=blade&types=MOVIE&pageSize=4&pageToken="+first.NextPageToken, e.signInAs("mia").AccessToken), "pageToken")
}

func TestSearchFollowsTheCatalog(t *testing.T) {
	e := newSearchEnv(t)
	trumbo := e.films["Trumbo (2015).mkv"]

	// A change is found by the next search.
	e.status(e.patch("/v1/movies/"+trumbo+"?updateMask=title", e.token, `{"title":"Zebra"}`), 200)
	if got := results(e.q(e.member, "zebra")); got != "Zebra" {
		t.Errorf("renamed: %s", got)
	}
	if got := results(e.q(e.member, "trumbo")); got != "Zebra" { // by its path
		t.Errorf("old name: %s", got)
	}
	e.exec("UPDATE people SET name = 'Zed' WHERE id = 'p_bc'")
	if got := results(e.q(e.member, "zed drive")); got != "Drive" {
		t.Errorf("person renamed: %s", got)
	}
	// A file that goes hides its title; a deleted one is gone.
	e.status(e.del("/v1/movies/"+trumbo, e.token), 200)
	if got := results(e.q(e.member, "zebra")); got != "" {
		t.Errorf("deleted: %s", got)
	}
	for _, id := range []string{e.shows["Breaking Bad S01E01.mkv"], e.shows["Breaking Bad S01E02.mkv"]} {
		e.exec("UPDATE items SET missing_since = 1 WHERE id = ?", id)
	}
	if res := e.q(e.member, "breaking"); len(res.Results) != 0 || res.GetTotalSize() != 0 {
		t.Errorf("missing: %v", res)
	}
}

func TestSearchSuggest(t *testing.T) {
	e := newSearchEnv(t)
	suggest := func(token, params string) string {
		var out []string
		for _, s := range decode(e.authEnv, e.get("/v1:searchSuggest?"+params, token), &fractalv1.SearchSuggestResponse{}).Suggestions {
			out = append(out, fmt.Sprintf("%s %s (%s)", s.Type, s.Text, s.Subtitle))
		}
		return strings.Join(out, "; ")
	}
	if got := suggest(e.member, "query=bre&limit=5"); got != "TV_SHOW Breaking Bad (2008)" {
		t.Errorf("bre: %s", got)
	}
	if got := suggest(e.member, "query=cran"); got != "PERSON Bryan Cranston ()" {
		t.Errorf("hidden: %s", got)
	}
	if got := suggest(e.token, "query=cran&limit=1"); got != "MOVIE Cranston Secrets (2020)" {
		t.Errorf("limit: %s", got)
	}
	if got := suggest(e.member, "query=breaking+pil"); got != "EPISODE Pilot (Breaking Bad · S1E1)" {
		t.Errorf("episode: %s", got)
	}
	// Prose, credits and misspellings are not for suggestions.
	for _, q := range []string{"vampires", "braeking"} {
		if got := suggest(e.member, "query="+q); got != "" {
			t.Errorf("%s: %s", q, got)
		}
	}
	res := decode(e.authEnv, e.get("/v1:searchSuggest?query=season", e.member), &fractalv1.SearchSuggestResponse{})
	if len(res.Suggestions) != 2 || res.Suggestions[0].Id != "1" || !strings.HasPrefix(res.Suggestions[0].TvShowId, "tv_") {
		t.Errorf("season: %v", res)
	}
}

func TestSearchWithoutIndex(t *testing.T) {
	e := newSearchEnv(t)
	e.search.Forget()
	res := e.q(e.member, "eaking")
	if got := results(res); got != "Breaking Bad" || !res.QueryInterpretation.Degraded || res.GroupCounts["TV_SHOW"] != 1 {
		t.Errorf("substring: %s %v", got, res.QueryInterpretation)
	}
	if got := results(e.q(e.member, "cranston")); got != "Bryan Cranston, Trumbo, Drive, Breaking Bad" {
		t.Errorf("person: %s", got)
	}
	got := decode(e.authEnv, e.get("/v1:searchSuggest?query=lade", e.member), &fractalv1.SearchSuggestResponse{})
	if len(got.Suggestions) != 2 {
		t.Errorf("suggest: %v", got)
	}
	e.index()
	if res := e.q(e.member, "eaking"); res.QueryInterpretation.Degraded || len(res.Results) != 0 {
		t.Errorf("indexed: %v", res)
	}
}
