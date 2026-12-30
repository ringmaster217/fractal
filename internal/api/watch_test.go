package api

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// watchFixture is the catalog fixture with its administrator's watch states.
type watchFixture struct {
	*catalogFixture
	episodes []string // S01E01, S01E02, S02E01
}

func newWatchFixture(t *testing.T, eo envOptions) *watchFixture {
	t.Helper()
	f := &watchFixture{catalogFixture: fillCatalog(newCatalogEnvWith(t, eo))}
	tv := f.items("tv")
	f.episodes = []string{tv["S01E01.mkv"], tv["S01E02.mkv"], tv["S02E01.mkv"]}
	return f
}

const myStates = "/v1/users/me/watchStates"

func (f *watchFixture) state(id string) *fractalv1.WatchState {
	f.t.Helper()
	return decode(f.authEnv, f.get(myStates+"/"+id, f.token), &fractalv1.WatchState{})
}

// report is a progress report at so many seconds.
func (f *watchFixture) report(id string, seconds int) *fractalv1.WatchState {
	f.t.Helper()
	return decode(f.authEnv, f.patch(myStates+"/"+id+"?updateMask=position&allowMissing=true", f.token,
		fmt.Sprintf(`{"position":"%ds"}`, seconds)), &fractalv1.WatchState{})
}

func (f *watchFixture) mark(id, verb string) *fractalv1.WatchState {
	f.t.Helper()
	return decode(f.authEnv, f.post(myStates+"/"+id+":"+verb, f.token, ""), &fractalv1.WatchState{})
}

func (f *watchFixture) continuing(query string) *fractalv1.ListContinueWatchingResponse {
	f.t.Helper()
	return decode(f.authEnv, f.get("/v1/users/me/continueWatching"+query, f.token), &fractalv1.ListContinueWatchingResponse{})
}

func TestWatchProgress(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	me := f.state // of the administrator
	f.errStatus(f.get(myStates+"/"+f.alien, f.token), 404, "NOT_FOUND")
	f.errStatus(f.patch(myStates+"/"+f.alien+"?updateMask=position", f.token, `{"position":"60s"}`), 404, "NOT_FOUND")

	got := f.report(f.alien, 600)
	if got.Id != f.alien || got.GetMovieId() != f.alien || got.Played || got.Position.AsDuration() != 10*time.Minute ||
		got.PercentComplete != 16 || got.Duration.AsDuration() != time.Hour || got.LastPlayedTime == nil || got.FirstPlayedTime == nil ||
		got.ItemSummary.GetTitle() != "Alien" {
		t.Fatalf("report: %v", got)
	}
	// Under 2%, there is nothing to resume.
	if got = f.report(f.alien, 30); got.Position.AsDuration() != 0 || got.Played {
		t.Errorf("start: %v", got)
	}
	// From 90% on it has been watched, once.
	f.report(f.alien, 1800)
	f.clock.Advance(time.Minute)
	got = f.report(f.alien, 3300)
	if !got.Played || got.PlayCount != 1 || got.Position.AsDuration() != 0 || got.PlayedTime == nil {
		t.Fatalf("finish: %v", got)
	}
	if got = f.report(f.alien, 3500); got.PlayCount != 1 {
		t.Errorf("credits: %v", got)
	}
	// A report sent before the finish but arriving after changes nothing.
	f.clock.Advance(10 * time.Second)
	got = f.report(f.alien, 1800)
	if !got.Played || got.Position.AsDuration() != 0 {
		t.Fatalf("late report: %v", got)
	}
	got = decode(f.authEnv, f.patch(myStates+"/"+f.alien+"?updateMask=position,played", f.token,
		`{"position":"1800s","played":false}`), &fractalv1.WatchState{})
	if !got.Played || got.Position.AsDuration() != 0 {
		t.Fatalf("late report with played: %v", got)
	}
	// Later on it is a rewatch, and played stays.
	f.clock.Advance(7 * time.Hour)
	f.token = f.signInOK().AccessToken
	if got = f.report(f.alien, 1800); !got.Played || got.Position.AsDuration() != 30*time.Minute {
		t.Errorf("rewatch: %v", got)
	}
	if got = f.report(f.alien, 3400); got.PlayCount != 2 {
		t.Errorf("second viewing: %v", got)
	}
	// Marks.
	if got = f.mark(f.alien, "markUnplayed"); got.Played || got.PlayCount != 2 || got.PlayedTime != nil {
		t.Errorf("unplayed: %v", got)
	}
	if got = f.mark(f.alien, "markPlayed"); !got.Played || got.PlayCount != 3 {
		t.Errorf("played: %v", got)
	}
	if got = f.mark(f.alien, "markPlayed"); got.PlayCount != 3 {
		t.Errorf("played again: %v", got)
	}
	// The count never goes down, and favorite is not playing.
	before := me(f.alien).LastPlayedTime.AsTime()
	f.clock.Advance(time.Minute)
	got = decode(f.authEnv, f.patch(myStates+"/"+f.alien+"?updateMask=playCount,favorite,audioLanguageCode,subtitlesEnabled", f.token,
		`{"playCount":1,"favorite":true,"audioLanguageCode":"fr","subtitlesEnabled":true}`), &fractalv1.WatchState{})
	if got.PlayCount != 3 || !got.Favorite || got.AudioLanguageCode != "fr" || !got.SubtitlesEnabled ||
		!got.LastPlayedTime.AsTime().Equal(before) {
		t.Errorf("favorite: %v", got)
	}

	for path, body := range map[string]string{
		"?updateMask=position":                   `{"position":"-1s"}`,
		"?updateMask=position&allowMissing=true": `{"position":"1s","movieId":"m_other"}`,
		"?updateMask=percentComplete&x=1":        `{}`,
		"?updateMask=nope":                       `{}`,
		"":                                       `{"position":"1s"}`,
	} {
		f.errStatus(f.patch(myStates+"/"+f.alien+path, f.token, body), 400, "INVALID_ARGUMENT")
	}
	f.errStatus(f.patch(myStates+"/m_none?updateMask=position&allowMissing=true", f.token, `{"position":"1s"}`), 404, "NOT_FOUND")
	f.errStatus(f.post(myStates+"/m_none:markPlayed", f.token, ""), 404, "NOT_FOUND")
	f.errStatus(f.post(myStates+"/"+f.alien+":nope", f.token, ""), 404, "NOT_FOUND")

	f.status(f.do("DELETE", myStates+"/"+f.alien, f.token, "", ""), 200)
	f.errStatus(f.get(myStates+"/"+f.alien, f.token), 404, "NOT_FOUND")
	f.errStatus(f.do("DELETE", myStates+"/"+f.alien, f.token, "", ""), 404, "NOT_FOUND")
}

func TestWatchThresholdPreferences(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	admin := decode(f.authEnv, f.get("/v1/users/me", f.token), &fractalv1.User{})
	f.status(f.patch("/v1/users/"+admin.Id+"?updateMask=preferences.playedThresholdPercent,preferences.resumeThresholdPercent", f.token,
		`{"preferences":{"playedThresholdPercent":50,"resumeThresholdPercent":10}}`), 200)
	if got := f.report(f.alien, 300); got.Position.AsDuration() != 0 {
		t.Errorf("below resume: %v", got)
	}
	if got := f.report(f.alien, 1800); !got.Played {
		t.Errorf("past played: %v", got)
	}
}

func TestWatchAccess(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	mia := decode(f.authEnv, f.get("/v1/users/me", f.member), &fractalv1.User{})
	theirs := "/v1/users/" + mia.Id + "/watchStates"
	admin := decode(f.authEnv, f.get("/v1/users/me", f.token), &fractalv1.User{})

	// Others' states need SERVER_MANAGE.
	f.errStatus(f.get("/v1/users/"+admin.Id+"/watchStates", f.member), 403, "PERMISSION_DENIED")
	f.errStatus(f.get("/v1/users/"+admin.Id+"/continueWatching", f.member), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/users/"+admin.Id+"/watchStates/"+f.alien+":markPlayed", f.member, ""), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/users/"+admin.Id+"/watchStates:markPlayed", f.member, `{"itemIds":["`+f.alien+`"]}`), 403, "PERMISSION_DENIED")
	f.errStatus(f.get("/v1/users/u_none/watchStates", f.token), 404, "NOT_FOUND")
	f.errStatus(f.get(myStates, ""), 401, "UNAUTHENTICATED")

	// What a member cannot see has no state for them.
	for _, id := range []string{f.brazil, f.pilot, f.show} {
		f.errStatus(f.patch(myStates+"/"+id+"?updateMask=favorite&allowMissing=true", f.member, `{"favorite":true}`), 404, "NOT_FOUND")
		f.errStatus(f.get(myStates+"/"+id, f.member), 404, "NOT_FOUND")
		// Nor when an administrator sets it for them.
		f.errStatus(f.post(theirs+"/"+id+":markPlayed", f.token, ""), 404, "NOT_FOUND")
	}
	f.errStatus(f.post(myStates+":markPlayed", f.member, `{"itemIds":["`+f.brazil+`"]}`), 404, "NOT_FOUND")
	f.errStatus(f.post(myStates+":markPlayed", f.member, `{"tvShowId":"`+f.show+`"}`), 404, "NOT_FOUND")
	f.status(f.post(theirs+"/"+f.alien+":markPlayed", f.token, ""), 200)
	got := decode(f.authEnv, f.get(myStates, f.member), &fractalv1.ListWatchStatesResponse{})
	if len(got.WatchStates) != 1 || got.WatchStates[0].UserId != mia.Id || got.GetTotalSize() != 1 {
		t.Errorf("member's: %v", got)
	}

	// A user without LIBRARY_READ has no business here.
	blind := f.createUser(f.token, "bo", "MEMBER")
	f.status(f.patch("/v1/users/"+blind.Id+"?updateMask=permissionOverrides", f.token, `{"permissionOverrides":["-LIBRARY_READ"]}`), 200)
	token := f.signInAs("bo").AccessToken
	f.errStatus(f.get(myStates, token), 403, "PERMISSION_DENIED")
	f.errStatus(f.get("/v1/users/me/continueWatching", token), 403, "PERMISSION_DENIED")
}

func TestWatchedCatalog(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	f.report(f.heat, 900)
	f.mark(f.alien, "markPlayed")

	movie := decode(f.authEnv, f.get("/v1/movies/"+f.heat, f.token), &fractalv1.Movie{})
	if movie.UserState.GetPercentComplete() != 25 || movie.UserState.GetMovieId() != f.heat {
		t.Errorf("movie: %v", movie.UserState)
	}
	if got := f.movies(f.token, "?includeUserState=false").Movies[0]; got.UserState != nil {
		t.Errorf("without: %v", got.UserState)
	}
	// Someone else has watched nothing.
	if got := f.movies(f.member, "").Movies[0]; got.UserState.GetPlayed() || got.UserState == nil {
		t.Errorf("member: %v", got.UserState)
	}
	for filter, want := range map[string]string{`userState.played = true`: "Alien", `userState.played = false`: "Brazil,Heat"} {
		if got := movieTitles(f.movies(f.token, "?filter="+url.QueryEscape(filter)).Movies); got != want {
			t.Errorf("%s: %q, want %q", filter, got, want)
		}
	}

	f.mark(f.episodes[0], "markPlayed")
	show := decode(f.authEnv, f.get("/v1/tvShows/"+f.show, f.token), &fractalv1.TvShow{})
	state := show.UserState
	if state.GetWatchedEpisodeCount() != 1 || state.UnwatchedEpisodeCount != 2 || state.NextUpEpisodeId != f.episodes[1] ||
		state.NextUpSeasonNumber != 1 || state.NextUpEpisodeNumber != 2 || state.Favorite || state.LastPlayedTime == nil {
		t.Errorf("show: %v", state)
	}
	seasons := decode(f.authEnv, f.get("/v1/tvShows/"+f.show+"/seasons", f.token), &fractalv1.ListSeasonsResponse{}).Seasons
	if len(seasons) != 2 || seasons[0].UserState.GetWatchedEpisodeCount() != 1 || seasons[0].UserState.UnwatchedEpisodeCount != 1 ||
		seasons[1].UserState.GetUnwatchedEpisodeCount() != 1 || seasons[1].UserState.NextUpEpisodeId != f.episodes[2] {
		t.Errorf("seasons: %v", seasons)
	}
	episodes := decode(f.authEnv, f.get("/v1/tvShows/"+f.show+"/seasons/-/episodes?filter="+url.QueryEscape("userState.played = true"), f.token),
		&fractalv1.ListEpisodesResponse{}).Episodes
	if len(episodes) != 1 || episodes[0].Id != f.episodes[0] || !episodes[0].UserState.GetPlayed() {
		t.Errorf("episodes: %v", episodes)
	}

	// A show can be a favourite, and nothing else.
	favorite := decode(f.authEnv, f.patch(myStates+"/"+f.show+"?updateMask=favorite&allowMissing=true", f.token,
		`{"tvShowId":"`+f.show+`","favorite":true}`), &fractalv1.WatchState{})
	if !favorite.Favorite || favorite.GetTvShowId() != f.show || favorite.Position != nil ||
		favorite.ItemSummary.GetItemType() != fractalv1.ItemSummary_TV_SHOW || favorite.ItemSummary.Title != "The Wire" {
		t.Errorf("favourite show: %v", favorite)
	}
	show = decode(f.authEnv, f.get("/v1/tvShows/"+f.show, f.token), &fractalv1.TvShow{})
	if !show.UserState.GetFavorite() {
		t.Errorf("show: %v", show.UserState)
	}
	f.errStatus(f.patch(myStates+"/"+f.show+"?updateMask=position", f.token, `{"position":"1s"}`), 400, "INVALID_ARGUMENT")
	f.errStatus(f.post(myStates+"/"+f.show+":markPlayed", f.token, ""), 400, "INVALID_ARGUMENT")
	f.errStatus(f.post(myStates+"/"+f.show+":markUnplayed", f.token, ""), 400, "INVALID_ARGUMENT")

	// All four were written at one instant, so the IDs decide among them.
	for query, want := range map[string]int{
		"?orderBy=updateTime": 4,
		"?filter=" + url.QueryEscape(`movieId = "`+f.heat+`"`):        1,
		"?filter=" + url.QueryEscape("favorite = true"):               1,
		"?filter=" + url.QueryEscape("played = true AND playCount>0"): 2,
	} {
		got := decode(f.authEnv, f.get(myStates+query, f.token), &fractalv1.ListWatchStatesResponse{})
		if len(got.WatchStates) != want || got.GetTotalSize() != int32(want) || got.WatchStates[0].ItemSummary == nil {
			t.Errorf("%s: %v, want %d", query, got, want)
		}
	}
	first := decode(f.authEnv, f.get(myStates+"?pageSize=3", f.token), &fractalv1.ListWatchStatesResponse{})
	rest := decode(f.authEnv, f.get(myStates+"?pageSize=3&pageToken="+first.NextPageToken, f.token), &fractalv1.ListWatchStatesResponse{})
	if len(first.WatchStates) != 3 || len(rest.WatchStates) != 1 || rest.NextPageToken != "" {
		t.Errorf("pages: %v, %v", first, rest)
	}
	f.errStatus(f.get(myStates+"?filter=nope%3D1", f.token), 400, "INVALID_ARGUMENT")
}

func TestContinueWatching(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	if got := f.continuing(""); len(got.Items) != 0 || got.GetTotalSize() != 0 {
		t.Fatalf("nothing: %v", got)
	}
	f.mark(f.episodes[0], "markPlayed")
	f.clock.Advance(time.Minute)
	f.report(f.heat, 900)
	f.clock.Advance(time.Minute)
	f.mark(f.alien, "markPlayed") // watched films are done with

	got := f.continuing("").Items
	if len(got) != 2 || got[0].GetMovieId() != f.heat || got[0].Reason != fractalv1.ContinueWatchingItem_IN_PROGRESS ||
		got[0].Title != "Heat" || got[0].WatchState.GetPercentComplete() != 25 ||
		got[1].GetEpisodeId() != f.episodes[1] || got[1].Reason != fractalv1.ContinueWatchingItem_NEXT_UP ||
		got[1].Title != "The Wire" || got[1].TvShowId != f.show || !strings.HasPrefix(got[1].Subtitle, "S01E02") ||
		got[1].WatchState.GetEpisodeId() != f.episodes[1] {
		t.Fatalf("continue: %v", got)
	}
	// A show appears once, with what is under way.
	f.clock.Advance(time.Minute)
	f.report(f.episodes[2], 900)
	got = f.continuing("").Items
	if len(got) != 2 || got[0].GetEpisodeId() != f.episodes[2] || got[0].Reason != fractalv1.ContinueWatchingItem_IN_PROGRESS {
		t.Errorf("in progress: %v", got)
	}
	page := f.continuing("?pageSize=1")
	if len(page.Items) != 1 || page.NextPageToken == "" || page.GetTotalSize() != 2 {
		t.Fatalf("page 1: %v", page)
	}
	page = f.continuing("?pageSize=1&pageToken=" + page.NextPageToken)
	if len(page.Items) != 1 || page.Items[0].GetMovieId() != f.heat || page.NextPageToken != "" {
		t.Errorf("page 2: %v", page)
	}
	f.errStatus(f.get("/v1/users/me/continueWatching?pageToken=nope", f.token), 400, "INVALID_ARGUMENT")
	f.errStatus(f.get("/v1/users/me/continueWatching?pageSize=-1", f.token), 400, "INVALID_ARGUMENT")
	// Watched to the end, the show goes.
	f.mark(f.episodes[2], "markPlayed")
	f.mark(f.episodes[1], "markPlayed")
	if got = f.continuing("").Items; len(got) != 1 || got[0].GetMovieId() != f.heat {
		t.Errorf("finished: %v", got)
	}
}

func TestBulkMarkPlayed(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	bulk := func(verb, body string) *fractalv1.BatchMarkPlayedResponse {
		t.Helper()
		return decode(f.authEnv, f.post(myStates+":"+verb, f.token, body), &fractalv1.BatchMarkPlayedResponse{})
	}
	got := bulk("markPlayed", `{"tvShowId":"`+f.show+`","seasonNumber":1}`)
	if got.MarkedCount != 2 || got.UnchangedCount != 0 || len(got.ItemIds) != 2 {
		t.Errorf("season: %v", got)
	}
	if got = bulk("markPlayed", `{"tvShowId":"`+f.show+`"}`); got.MarkedCount != 1 || got.UnchangedCount != 2 {
		t.Errorf("show: %v", got)
	}
	if got = bulk("markUnplayed", `{"itemIds":["`+f.episodes[0]+`","`+f.alien+`","`+f.episodes[0]+`"]}`); got.MarkedCount != 1 ||
		got.UnchangedCount != 1 {
		t.Errorf("unplayed: %v", got)
	}
	// Nothing is recorded of what was not watched.
	f.errStatus(f.get(myStates+"/"+f.alien, f.token), 404, "NOT_FOUND")
	if got = bulk("markPlayed", `{"filter":"episode.seasonNumber = 1"}`); got.MarkedCount != 1 || got.UnchangedCount != 1 {
		t.Errorf("filter: %v", got)
	}
	if got = bulk("markPlayed", `{"filter":"movie.title:\"a\""}`); got.MarkedCount != 3 { // Alien, Brazil, Heat
		t.Errorf("movie filter: %v", got)
	}
	if got = bulk("markUnplayed", `{"filter":"episode.userState.played = true"}`); got.MarkedCount != 3 {
		t.Errorf("state filter: %v", got)
	}
	for _, body := range []string{
		`{}`, `{"tvShowId":"` + f.show + `","itemIds":["x"]}`, `{"itemIds":["x"],"filter":"movie.year = 1979"}`,
		`{"seasonNumber":1,"itemIds":["x"]}`, `{"filter":"nope = 1"}`, `{"filter":"movie.year = 1979 AND episode.seasonNumber = 1"}`,
		`not json`,
	} {
		f.errStatus(f.post(myStates+":markPlayed", f.token, body), 400, "INVALID_ARGUMENT")
	}
	for _, body := range []string{`{"tvShowId":"s_none"}`, `{"tvShowId":"` + f.show + `","seasonNumber":9}`, `{"itemIds":["m_none"]}`} {
		f.errStatus(f.post(myStates+":markPlayed", f.token, body), 404, "NOT_FOUND")
	}
}

func TestBulkMarkPlayedOperation(t *testing.T) {
	f := newWatchFixture(t, envOptions{bulkLimit: 2})
	op := decode(f.authEnv, f.post(myStates+":markPlayed", f.token, `{"tvShowId":"`+f.show+`"}`), &fractalv1.Operation{})
	f.wait(op.Id)
	op = f.operation(f.token, op.Id)
	meta, resp := &fractalv1.BatchMarkPlayedMetadata{}, &fractalv1.BatchMarkPlayedResponse{}
	if err := op.Metadata.UnmarshalTo(meta); err != nil {
		t.Fatal(err)
	}
	if err := op.GetResponse().UnmarshalTo(resp); err != nil {
		t.Fatal(err)
	}
	if !op.Done || meta.TotalCount != 3 || meta.ProcessedCount != 3 || resp.MarkedCount != 3 {
		t.Errorf("operation: %v, %v, %v", op, meta, resp)
	}
}

func TestBatchUpdateWatchStates(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	batch := func(body string) response { return f.post(myStates+":batchUpdate", f.token, body) }
	update := func(id, more string) string {
		return `{"watchState":{"id":"` + id + `","position":"600s"` + more + `},"updateMask":"position","allowMissing":true}`
	}
	got := decode(f.authEnv, batch(`{"requests":[`+update(f.alien, "")+`,`+update(f.heat, "")+`]}`),
		&fractalv1.BatchUpdateWatchStatesResponse{})
	if len(got.WatchStates) != 2 || got.WatchStates[0].Id != f.alien || got.WatchStates[1].Position.AsDuration() != 10*time.Minute {
		t.Fatalf("batch: %v", got)
	}
	// All or nothing.
	f.errStatus(batch(`{"requests":[`+update(f.brazil, "")+`,`+update("m_none", "")+`]}`), 404, "NOT_FOUND")
	f.errStatus(f.get(myStates+"/"+f.brazil, f.token), 404, "NOT_FOUND")
	for _, body := range []string{
		`{}`, `{"requests":[{}]}`, `{"requests":[` + update(f.alien, `,"movieId":"`+f.heat+`"`) + `]}`,
		`{"requests":[{"userId":"u_other","watchState":{"id":"` + f.alien + `"},"updateMask":"position"}]}`,
	} {
		f.errStatus(batch(body), 400, "INVALID_ARGUMENT")
	}
}

func TestWatchPlaybackSession(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	created := decode(f.authEnv, f.post("/v1/movies/"+f.alien+":createPlaybackSession", f.token,
		`{"deviceId":"tv-1","deviceName":"Living room"}`), &fractalv1.CreatePlaybackSessionResponse{})
	session := created.Session.Id
	report := func(id, sessionID, token string) response {
		return f.patch(myStates+"/"+id+"?updateMask=position,audioLanguageCode&allowMissing=true", token,
			`{"position":"600s","audioLanguageCode":"fr","playbackSessionId":"`+sessionID+`"}`)
	}
	got := decode(f.authEnv, report(f.alien, session, f.token), &fractalv1.WatchState{})
	if got.LastDeviceId != "tv-1" || got.LastDeviceName != "Living room" || got.PlaybackSessionId != "" {
		t.Errorf("state: %v", got)
	}
	ps := decode(f.authEnv, f.get("/v1/playbackSessions/"+session, f.token), &fractalv1.PlaybackSession{})
	if ps.Position.AsDuration() != 10*time.Minute || ps.AudioLanguageCode != "fr" {
		t.Errorf("session: %v", ps)
	}
	f.errStatus(report(f.heat, session, f.token), 400, "INVALID_ARGUMENT")
	f.errStatus(report(f.alien, "ps_none", f.token), 400, "INVALID_ARGUMENT")
	f.errStatus(report(f.alien, session, f.member), 400, "INVALID_ARGUMENT")
	// A finished session hears no more, and the state is still saved.
	f.status(f.post("/v1/playbackSessions/"+session+":terminate", f.token, ""), 200)
	f.status(report(f.alien, session, f.token), 200)

	// Without a session, the device of the sign-in.
	if got := f.report(f.heat, 600); got.LastDeviceName == "Living room" {
		t.Errorf("own device: %v", got)
	}
}

func TestWatchStateEvents(t *testing.T) {
	f := newWatchFixture(t, envOptions{})
	admin := decode(f.authEnv, f.get("/v1/users/me", f.token), &fractalv1.User{})
	srv := httptest.NewServer(f.h)
	t.Cleanup(srv.Close)
	topic := "users/" + admin.Id + "/watchStates"
	client, _ := subscribe(t, srv, "topics="+topic, f.token)
	client.expect("ACK", "")

	f.report(f.alien, 30)
	client.expect("RESOURCE_CREATED", topic)
	f.report(f.alien, 600)
	event := client.expect("RESOURCE_UPDATED", topic)
	if event.Payload["id"] != f.alien || event.Payload["position"] != "600s" {
		t.Errorf("event: %v", event.Payload)
	}
	f.status(f.do("DELETE", myStates+"/"+f.alien, f.token, "", ""), 200)
	if event = client.expect("RESOURCE_DELETED", topic); event.Payload["id"] != f.alien {
		t.Errorf("event: %v", event.Payload)
	}
}
