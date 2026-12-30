package api

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// catalogFixture is a server with two movie libraries and a show, and a member
// who may see only "films".
type catalogFixture struct {
	*catalogEnv
	member      string // the member's token
	alien, heat string // movies in "films"
	brazil      string // a movie in "other"
	show, pilot string // in "tv"
}

func newCatalogFixture(t *testing.T) *catalogFixture {
	t.Helper()
	return fillCatalog(newCatalogEnv(t))
}

// fillCatalog puts the fixture's libraries into e.
func fillCatalog(e *catalogEnv) *catalogFixture {
	t := e.t
	t.Helper()
	e.library("films", "MOVIES", "films")
	e.library("other", "MOVIES", "other")
	e.library("tv", "TV_SHOWS", "tv")
	e.file("films/Alien (1979).mkv", "a")
	e.file("films/Heat (1995).mkv", "h")
	e.file("other/Brazil (1985).mkv", "b")
	e.file("tv/The Wire/Season 1/S01E01.mkv", "1")
	e.file("tv/The Wire/Season 1/S01E02.mkv", "2")
	e.file("tv/The Wire/Season 2/S02E01.mkv", "3")
	for _, id := range []string{"films", "other", "tv"} {
		e.scan(id)
	}
	f := &catalogFixture{catalogEnv: e}
	films, other, tv := e.items("films"), e.items("other"), e.items("tv")
	f.alien, f.heat, f.brazil, f.pilot = films["Alien (1979).mkv"], films["Heat (1995).mkv"], other["Brazil (1985).mkv"], tv["S01E01.mkv"]
	list := decode(e.authEnv, e.get("/v1/tvShows", e.token), &fractalv1.ListTvShowsResponse{})
	f.show = list.TvShows[0].Id

	member := e.createUser(e.token, "mia", "MEMBER")
	e.status(e.patch("/v1/users/"+member.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["films"]}`), 200)
	f.member = e.signInAs("mia").AccessToken

	// Credits, as a metadata lookup would leave them.
	for _, p := range []string{"p_both", "p_hidden", "p_tv"} {
		e.exec("INSERT INTO people (id, name, sort_name, create_time, update_time) VALUES (?, ?, ?, 1, 1)", p, p, p)
	}
	credit := func(id, person string, item, showID any, season any, kind int) {
		e.exec(`INSERT INTO credits (credit_id, person_id, item_id, tv_show_id, season_number, credit_type, character, job)
			VALUES (?, ?, ?, ?, ?, ?, 'Ripley', 'Director')`, id, person, item, showID, season, kind)
	}
	credit("c1", "p_both", f.alien, nil, nil, 1)
	credit("c2", "p_both", f.brazil, nil, nil, 2)
	credit("c3", "p_hidden", f.brazil, nil, nil, 1)
	credit("c4", "p_tv", nil, f.show, nil, 1)
	credit("c5", "p_tv", nil, f.show, 2, 1)
	credit("c6", "p_tv", f.pilot, nil, nil, 2)
	return f
}

func movieTitles(list []*fractalv1.Movie) string {
	var out []string
	for _, m := range list {
		out = append(out, m.Title)
	}
	return strings.Join(out, ",")
}

func (f *catalogFixture) movies(token, query string) *fractalv1.ListMoviesResponse {
	f.t.Helper()
	return decode(f.authEnv, f.get("/v1/movies"+query, token), &fractalv1.ListMoviesResponse{})
}

func TestMovies(t *testing.T) {
	f := newCatalogFixture(t)

	all := f.movies(f.token, "")
	if movieTitles(all.Movies) != "Alien,Brazil,Heat" || all.GetTotalSize() != 3 {
		t.Fatalf("all: %v", all)
	}
	first := all.Movies[0]
	if len(first.Cast) != 0 || first.Source.GetLibraryId() != "films" || first.Source.FilePath == "" ||
		first.Source.SizeBytes != 1 || first.Playback.GetState() != fractalv1.PlaybackInfo_NOT_TRANSCODED || first.UserState.GetId() != first.Id {
		t.Errorf("basic: %v", first)
	}
	page := f.movies(f.token, "?pageSize=2&orderBy=title+desc")
	if movieTitles(page.Movies) != "Heat,Brazil" || page.NextPageToken == "" {
		t.Fatalf("page 1: %v", page)
	}
	page = f.movies(f.token, "?pageSize=2&orderBy=title+desc&pageToken="+page.NextPageToken)
	if movieTitles(page.Movies) != "Alien" || page.NextPageToken != "" {
		t.Errorf("page 2: %v", page)
	}
	for filter, want := range map[string]string{
		`title:"ali"`:                                "Alien",
		`source.libraryId = "other"`:                 "Brazil",
		`cast.personId = "p_both"`:                   "Alien",
		`crew.personId = "p_both"`:                   "Brazil",
		`userState.played = false`:                   "Alien,Brazil,Heat",
		`playback.state = NOT_TRANSCODED`:            "Alien,Brazil,Heat",
		`playback.state = READY`:                     "",
		`metadataState = PENDING AND title = "Heat"`: "Heat",
	} {
		if got := movieTitles(f.movies(f.token, "?filter="+url.QueryEscape(filter)).Movies); got != want {
			t.Errorf("%s: %q, want %q", filter, got, want)
		}
	}
	f.errStatus(f.get("/v1/movies?filter=nope%3D1", f.token), 400, "INVALID_ARGUMENT")
	f.errStatus(f.get("/v1/movies?orderBy=genres", f.token), 400, "INVALID_ARGUMENT")
	f.errStatus(f.get("/v1/movies", ""), 401, "UNAUTHENTICATED")

	// The restricted member sees "films" only, everywhere.
	mine := f.movies(f.member, "")
	if movieTitles(mine.Movies) != "Alien,Heat" || mine.GetTotalSize() != 2 {
		t.Errorf("member: %v", mine)
	}
	if got := f.movies(f.member, "?filter="+url.QueryEscape(`source.libraryId = "other"`)); len(got.Movies) != 0 {
		t.Errorf("member filtering: %v", got)
	}
	got := decode(f.authEnv, f.get("/v1/movies/"+f.alien, f.member), &fractalv1.Movie{})
	if len(got.Cast) != 1 || got.Cast[0].Character != "Ripley" || got.Cast[0].Name != "p_both" || got.Etag == "" {
		t.Errorf("full: %v", got)
	}
	basic := decode(f.authEnv, f.get("/v1/movies/"+f.alien+"?view=BASIC&includeUserState=false", f.member), &fractalv1.Movie{})
	if len(basic.Cast) != 0 {
		t.Errorf("basic: %v", basic)
	}
	f.errStatus(f.get("/v1/movies/"+f.brazil, f.member), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/movies/m_none", f.token), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/movies/"+f.pilot, f.token), 404, "NOT_FOUND")

	batch := decode(f.authEnv, f.get("/v1/movies:batchGet?ids="+f.heat+"&ids="+f.alien, f.member), &fractalv1.BatchGetMoviesResponse{})
	if movieTitles(batch.Movies) != "Heat,Alien" {
		t.Errorf("batch: %v", batch)
	}
	f.errStatus(f.get("/v1/movies:batchGet?ids="+f.heat+"&ids="+f.brazil, f.member), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/movies:batchGet", f.member), 400, "INVALID_ARGUMENT")

	// Edit.
	path := "/v1/movies/" + f.alien
	f.errStatus(f.patch(path+"?updateMask=title", f.member, `{"title":"X"}`), 403, "PERMISSION_DENIED")
	f.errStatus(f.patch("/v1/movies/m_none?updateMask=title", f.token, `{"title":"X"}`), 404, "NOT_FOUND")
	f.errField(f.patch(path+"?updateMask=title", f.token, `{"title":" "}`), "movie.title")
	f.errField(f.patch(path+"?updateMask=imdbId", f.token, `{"imdbId":"x"}`), "movie.imdbId")
	f.errField(f.patch(path+"?updateMask=releaseDate", f.token, `{"releaseDate":{"year":2001,"month":2,"day":30}}`), "movie.releaseDate")
	f.errStatus(f.patch(path, f.token, `{"title":"X"}`), 400, "INVALID_ARGUMENT")
	f.errStatus(f.patch(path+"?updateMask=title", f.token, `{"title":"X","etag":"old"}`), 409, "ABORTED")
	updated := decode(f.authEnv, f.patch(path+"?updateMask=title,genres,releaseDate,metadataLocked", f.token,
		`{"title":"The Alien","genres":["Horror","Science Fiction","Horror"],"releaseDate":{"year":1979,"month":5,"day":25},"metadataLocked":true}`),
		&fractalv1.Movie{})
	if updated.Title != "The Alien" || updated.SortTitle != "Alien" || len(updated.Genres) != 2 || !updated.MetadataLocked ||
		updated.Etag == got.Etag || updated.Source.FilePath != got.Source.FilePath {
		t.Errorf("updated: %v", updated)
	}
	if got := movieTitles(f.movies(f.token, "?filter="+url.QueryEscape(`genres:"horror" AND releaseDate >= "1979-01-01"`)).Movies); got != "The Alien" {
		t.Errorf("after edit: %q", got)
	}

	// Delete.
	f.errStatus(f.del(path, f.member), 403, "PERMISSION_DENIED")
	f.errStatus(f.del("/v1/movies/m_none", f.token), 404, "NOT_FOUND")
	f.errStatus(f.del(path+"?etag=old", f.token), 409, "ABORTED")
	f.status(f.del(path, f.token), 200)
	f.errStatus(f.get(path, f.token), 404, "NOT_FOUND")
	if n := f.count("SELECT count(*) FROM credits WHERE credit_id = 'c1'"); n != 0 {
		t.Error("the credit stayed")
	}
}

func TestShows(t *testing.T) {
	f := newCatalogFixture(t)
	base := "/v1/tvShows/" + f.show

	got := decode(f.authEnv, f.get(base, f.token), &fractalv1.TvShow{})
	if got.Title != "The Wire" || got.SortTitle != "Wire" || got.SeasonCount != 2 || got.EpisodeCount != 3 ||
		got.PlaybackRollup.TotalCount != 3 || got.PlaybackRollup.NotTranscodedCount != 3 || len(got.Cast) != 1 {
		t.Errorf("show: %v", got)
	}
	f.errStatus(f.get(base, f.member), 404, "NOT_FOUND")
	f.errStatus(f.get(base+"/seasons", f.member), 404, "NOT_FOUND")
	f.errStatus(f.get(base+"/seasons/1/episodes", f.member), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/episodes/"+f.pilot, f.member), 404, "NOT_FOUND")
	if l := decode(f.authEnv, f.get("/v1/tvShows", f.member), &fractalv1.ListTvShowsResponse{}); len(l.TvShows) != 0 || l.GetTotalSize() != 0 {
		t.Errorf("member lists %v", l)
	}
	if l := decode(f.authEnv, f.get("/v1/tvShows/-/seasons/-/episodes", f.member), &fractalv1.ListEpisodesResponse{}); len(l.Episodes) != 0 {
		t.Errorf("member lists %v", l)
	}

	seasons := decode(f.authEnv, f.get(base+"/seasons", f.token), &fractalv1.ListSeasonsResponse{})
	if len(seasons.Seasons) != 2 || seasons.Seasons[0].Id != "1" || seasons.Seasons[0].EpisodeCount != 2 || seasons.GetTotalSize() != 2 {
		t.Errorf("seasons: %v", seasons)
	}
	two := decode(f.authEnv, f.get(base+"/seasons/2", f.token), &fractalv1.Season{})
	if two.TvShowId != f.show || two.SeasonNumber != 2 || two.Title != "Season 2" || len(two.Cast) != 1 || two.PlaybackRollup.TotalCount != 1 {
		t.Errorf("season 2: %v", two)
	}
	for _, path := range []string{"/seasons/3", "/seasons/x", "/seasons/3/episodes", "/seasons/2/episodes/" + f.pilot} {
		f.errStatus(f.get(base+path, f.token), 404, "NOT_FOUND")
	}
	f.errStatus(f.get("/v1/tvShows/tv_none/seasons", f.token), 404, "NOT_FOUND")

	numbers := func(path string) string {
		t.Helper()
		l := decode(f.authEnv, f.get(path, f.token), &fractalv1.ListEpisodesResponse{})
		var out []string
		for _, e := range l.Episodes {
			out = append(out, fmt.Sprintf("%d.%d", e.SeasonNumber, e.EpisodeNumber))
		}
		return strings.Join(out, " ")
	}
	for path, want := range map[string]string{
		base + "/seasons/1/episodes":                           "1.1 1.2",
		base + "/seasons/-/episodes":                           "1.1 1.2 2.1",
		"/v1/tvShows/-/seasons/-/episodes":                     "1.1 1.2 2.1",
		"/v1/tvShows/-/seasons/2/episodes":                     "2.1",
		base + "/seasons/-/episodes?orderBy=seasonNumber+desc": "2.1 1.1 1.2",
		base + "/seasons/-/episodes?filter=episodeNumber%3D1":  "1.1 2.1",
	} {
		if got := numbers(path); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}

	canonical := base + "/seasons/1/episodes/" + f.pilot
	alias := decode(f.authEnv, f.get("/v1/episodes/"+f.pilot, f.token), &fractalv1.Episode{})
	full := decode(f.authEnv, f.get(canonical, f.token), &fractalv1.Episode{})
	if alias.Id != f.pilot || alias.TvShowId != f.show || full.Etag != alias.Etag || len(full.Crew) != 1 {
		t.Errorf("episode: %v / %v", alias, full)
	}

	// Edits.
	for _, c := range []struct{ path, body string }{
		{base + "?updateMask=title", `{"title":"The Wire "}`},
		{base + "/seasons/1?updateMask=title,overview", `{"title":"One","overview":"Baltimore"}`},
		{canonical + "?updateMask=title", `{"title":"The Target"}`},
	} {
		f.errStatus(f.patch(c.path, f.member, c.body), 403, "PERMISSION_DENIED")
		f.status(f.patch(c.path, f.token, c.body), 200)
	}
	f.errField(f.patch(base+"?updateMask=title", f.token, `{"title":""}`), "tvShow.title")
	f.errField(f.patch(canonical+"?updateMask=endEpisodeNumber,episodeNumber", f.token, `{"episodeNumber":3,"endEpisodeNumber":2}`), "episode.endEpisodeNumber")
	f.errStatus(f.patch(base+"/seasons/9?updateMask=title", f.token, `{"title":"x"}`), 404, "NOT_FOUND")
	f.errStatus(f.patch(base+"/seasons/2/episodes/"+f.pilot+"?updateMask=title", f.token, `{"title":"x"}`), 404, "NOT_FOUND")
	if got := decode(f.authEnv, f.get(base+"/seasons/1", f.token), &fractalv1.Season{}); got.Title != "One" || got.Overview != "Baltimore" {
		t.Errorf("season: %v", got)
	}
	// The alias takes no writes.
	f.status(f.patch("/v1/episodes/"+f.pilot+"?updateMask=title", f.token, `{"title":"x"}`), 405)

	// Deletes.
	f.errStatus(f.del(canonical, f.member), 403, "PERMISSION_DENIED")
	f.status(f.del(canonical, f.token), 200)
	f.errStatus(f.del(canonical, f.token), 404, "NOT_FOUND")
	f.errStatus(f.del(base, f.member), 403, "PERMISSION_DENIED")
	f.status(f.del(base, f.token), 200)
	f.errStatus(f.get(base, f.token), 404, "NOT_FOUND")
	if n := f.count("SELECT (SELECT count(*) FROM items WHERE kind = 2) + (SELECT count(*) FROM episodes) + (SELECT count(*) FROM seasons)"); n != 0 {
		t.Errorf("%d rows left", n)
	}
}

func TestPeople(t *testing.T) {
	f := newCatalogFixture(t)
	names := func(token string) string {
		t.Helper()
		l := decode(f.authEnv, f.get("/v1/people", token), &fractalv1.ListPeopleResponse{})
		var out []string
		for _, p := range l.People {
			out = append(out, fmt.Sprintf("%s:%d", p.Name, p.CreditCount))
		}
		if int(l.GetTotalSize()) != len(l.People) {
			t.Errorf("totalSize %d", l.GetTotalSize())
		}
		return strings.Join(out, " ")
	}
	if got := names(f.token); got != "p_both:2 p_hidden:1 p_tv:2" {
		t.Errorf("all: %s", got)
	}
	if got := names(f.member); got != "p_both:1" {
		t.Errorf("member: %s", got)
	}
	f.errStatus(f.get("/v1/people/p_hidden", f.member), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/people/p_hidden/credits", f.member), 404, "NOT_FOUND")
	f.errStatus(f.get("/v1/people/p_none", f.token), 404, "NOT_FOUND")

	credits := func(token, person string) []string {
		t.Helper()
		l := decode(f.authEnv, f.get("/v1/people/"+person+"/credits", token), &fractalv1.ListPersonCreditsResponse{})
		var out []string
		for _, c := range l.Credits {
			out = append(out, c.GetMovie().GetTitle()+c.GetTvShow().GetTitle()+c.GetEpisode().GetTitle())
		}
		slices.Sort(out)
		return out
	}
	if got := credits(f.token, "p_both"); fmt.Sprint(got) != "[Alien Brazil]" {
		t.Errorf("credits: %v", got)
	}
	if got := credits(f.member, "p_both"); fmt.Sprint(got) != "[Alien]" {
		t.Errorf("member's credits: %v", got)
	}
	if got := credits(f.token, "p_tv"); fmt.Sprint(got) != "[Episode 1 The Wire]" {
		t.Errorf("tv credits: %v", got)
	}
	f.errStatus(f.get("/v1/people/p_tv/credits?pageSize=-1", f.token), 400, "INVALID_ARGUMENT")

	f.errStatus(f.patch("/v1/people/p_both?updateMask=name", f.member, `{"name":"X"}`), 403, "PERMISSION_DENIED")
	f.errStatus(f.patch("/v1/people/p_none?updateMask=name", f.token, `{"name":"X"}`), 404, "NOT_FOUND")
	f.errField(f.patch("/v1/people/p_both?updateMask=name", f.token, `{"name":""}`), "person.name")
	got := decode(f.authEnv, f.patch("/v1/people/p_both?updateMask=name,biography", f.token, `{"name":"Sigourney","biography":"Actor."}`),
		&fractalv1.Person{})
	if got.Name != "Sigourney" || got.Biography != "Actor." || got.CreditCount != 2 {
		t.Errorf("updated: %v", got)
	}
}

func TestCatalogEvents(t *testing.T) {
	f := newCatalogFixture(t)
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	all, _ := subscribe(t, srv, "topics=catalog", f.token)
	all.expect("ACK", "")
	mine, _ := subscribe(t, srv, "topics=catalog", f.member)
	mine.expect("ACK", "")

	f.status(f.patch("/v1/movies/"+f.brazil+"?updateMask=title", f.token, `{"title":"Brazil (cut)"}`), 200)
	f.status(f.del("/v1/movies/"+f.alien, f.token), 200)
	if ev := all.expect("RESOURCE_UPDATED", "catalog"); ev.Payload["title"] != "Brazil (cut)" {
		t.Errorf("update: %v", ev.Payload)
	}
	all.expect("RESOURCE_DELETED", "catalog")
	// The member hears nothing of the other library.
	if ev := mine.expect("RESOURCE_DELETED", "catalog"); ev.Payload["id"] != f.alien {
		t.Errorf("delete: %v", ev.Payload)
	}
	// A rescan finds the deleted file again.
	f.scan("films")
	if ev := all.expect("RESOURCE_CREATED", "catalog"); ev.Payload["title"] != "Alien" {
		t.Errorf("rescan: %v", ev.Payload)
	}
}

func TestCatalogFiltersOfTheWebUI(t *testing.T) {
	t.Parallel()
	f := newCatalogFixture(t)
	f.exec(`UPDATE items SET source = json_set(source, '$.video', json('{"codec":"hevc"}')) WHERE id = ?`, f.alien)
	f.exec(`INSERT INTO renditions (item_id, profile_id, stream_index, kind, storage_location_id, path, revision, size_bytes,
		info, segment_durations, spec, source_size, source_mtime, create_time)
		VALUES (?, 'uhd', 0, 1, 'stg', 'x', 1, 1, '{"dynamicRange":"HDR10"}', '[]', '{}', 1, 1, 1)`, f.heat)

	movies := func(filter string) string {
		t.Helper()
		out := decode(f.authEnv, f.get("/v1/movies?filter="+url.QueryEscape(filter), f.token), &fractalv1.ListMoviesResponse{})
		return movieTitles(out.Movies)
	}
	if got := movies(`source.video.codec = "hevc"`); got != "Alien" {
		t.Errorf("codec: %q", got)
	}
	if got := movies(`playback.dynamicRanges:hdr10 OR playback.dynamicRanges:HLG`); got != "Heat" {
		t.Errorf("dynamic range: %q", got)
	}

	shows := func(filter, token string) int {
		t.Helper()
		out := decode(f.authEnv, f.get("/v1/tvShows?filter="+url.QueryEscape(filter), token), &fractalv1.ListTvShowsResponse{})
		if int(out.GetTotalSize()) != len(out.TvShows) {
			t.Errorf("total %d for %d shows", out.GetTotalSize(), len(out.TvShows))
		}
		return len(out.TvShows)
	}
	if shows("userState.unwatchedEpisodeCount > 0", f.token) != 1 || shows("userState.unwatchedEpisodeCount = 3", f.token) != 1 {
		t.Error("a show not yet watched is not unwatched")
	}
	f.status(f.post("/v1/users/me/watchStates:markPlayed", f.token, `{"tvShowId":"`+f.show+`"}`), 200)
	if shows("userState.unwatchedEpisodeCount > 0", f.token) != 0 || shows("userState.unwatchedEpisodeCount = 0", f.token) != 1 {
		t.Error("a watched show is still unwatched")
	}
	// Another viewer's watching is not this one's, and hidden shows stay hidden.
	if shows("userState.unwatchedEpisodeCount > 0", f.member) != 0 || shows("userState.unwatchedEpisodeCount = 0", f.member) != 0 {
		t.Error("a member without the TV library sees its shows")
	}
	f.status(f.get("/v1/tvShows?filter="+url.QueryEscape("userState.unwatchedEpisodeCount = many"), f.token), 400)
}
