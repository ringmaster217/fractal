package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// fakeTMDB answers from a table of paths; a search is keyed by its path and
// query. It refuses anything without the key.
type fakeTMDB struct {
	mu       sync.Mutex
	replies  map[string]any
	requests []string
	busy     int // answers to give with 429 before serving
}

func pngImage(width, height int, c color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

const testKey = "0123456789abcdef"

func (f *fakeTMDB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name, ok := strings.CutPrefix(r.URL.Path, "/img/"); ok {
		// Pictures need no key. Their colour and size come from the name, as
		// "red-400x600.png"; "gone" is not there.
		var w1, h int
		colour, size, _ := strings.Cut(strings.TrimSuffix(name, ".png"), "-")
		if _, err := fmt.Sscanf(size, "%dx%d", &w1, &h); err != nil || colour == "gone" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngImage(w1, h, map[string]color.NRGBA{
			"red": {R: 200, A: 255}, "green": {G: 200, A: 255}, "blue": {B: 200, A: 255}, "clear": {B: 200, A: 100},
		}[colour]))
		return
	}
	q := r.URL.Query()
	if q.Get("api_key") != testKey {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	path := r.URL.Path
	if query := q.Get("query"); query != "" {
		path += "?" + query
	}
	f.requests = append(f.requests, path)
	if f.busy > 0 {
		f.busy--
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	reply, ok := f.replies[path]
	switch {
	case !ok && strings.HasPrefix(path, "/search/"):
		reply = map[string]any{"results": []any{}}
	case !ok && strings.HasPrefix(path, "/person/"):
		reply = map[string]any{"biography": "Born somewhere.", "birthday": "1949-10-08"}
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func (f *fakeTMDB) set(path string, reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var v any
	if err := json.Unmarshal([]byte(reply), &v); err != nil {
		panic(err)
	}
	f.replies[path] = v
}

const alienDetails = `{"id":348,"title":"Alien","original_title":"Alien","overview":"In space.","tagline":"No one can hear you.",
	"release_date":"1979-05-25","runtime":117,"genres":[{"name":"Horror"}],"production_companies":[{"name":"Brandywine"}],
	"credits":{"cast":[{"id":10205,"name":"Sigourney Weaver","character":"Ripley","order":0,"known_for_department":"Acting"}],
		"crew":[{"id":578,"name":"Ridley Scott","job":"Director","department":"Directing"},{"id":9,"name":"Caterer","job":"Catering","department":"Crew"}]},
	"external_ids":{"imdb_id":"tt0078748"},"alternative_titles":{"titles":[{"iso_3166_1":"BR","title":"Alien, o Oitavo Passageiro"}]},
	"release_dates":{"results":[{"iso_3166_1":"GB","release_dates":[{"certification":"18"}]},{"iso_3166_1":"US","release_dates":[{"certification":""},{"certification":"R"}]}]}}`

type metadataEnv struct {
	*catalogEnv
	tmdb *fakeTMDB
}

func newMetadataEnv(t *testing.T) *metadataEnv {
	t.Helper()
	fake := &fakeTMDB{replies: map[string]any{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	root := t.TempDir()
	probes := &fakeProbe{}
	e := newAuthEnv(t, envOptions{browseRoots: []string{root}, probe: probes.probe, tmdbURL: srv.URL})
	f := &metadataEnv{catalogEnv: &catalogEnv{authEnv: e, root: root, token: e.setup().AccessToken, probes: probes}, tmdb: fake}

	fake.set("/search/movie?Alien", `{"results":[{"id":348,"title":"Alien","release_date":"1979-05-25"},{"id":679,"title":"Aliens","release_date":"1986-07-18"}]}`)
	fake.set("/movie/348", alienDetails)
	fake.set("/search/movie?Home", `{"results":[{"id":1,"title":"Home","release_date":"2015-03-27"},{"id":2,"title":"Home","release_date":"2015-06-01"}]}`)
	return f
}

func (f *metadataEnv) setKey(key string) {
	f.t.Helper()
	f.status(f.patchSettings(f.token, "tmdbApiKey", fmt.Sprintf(`{"tmdbApiKey":%q}`, key)), 200)
}

func (f *metadataEnv) lookUp() {
	f.t.Helper()
	if err := f.authEnv.library.ProcessMetadata(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *metadataEnv) movie(id string) *fractalv1.Movie {
	f.t.Helper()
	return decode(f.authEnv, f.get("/v1/movies/"+id, f.token), &fractalv1.Movie{})
}

func TestMovieMetadata(t *testing.T) {
	f := newMetadataEnv(t)
	f.library("films", "MOVIES", "films")
	f.file("films/Alien (1979).mkv", "a")
	f.file("films/Home (2015).mkv", "h")
	f.file("films/Nobody Knows This (2001).mkv", "n")
	f.file("films/Twins (2012).mkv", "t")
	f.tmdb.set("/search/movie?Twins", `{"results":[{"id":3,"title":"Twins","release_date":"2012-01-01","vote_count":900},
		{"id":4,"title":"Twins","release_date":"2012-02-02"}]}`)
	f.tmdb.set("/movie/3", `{"id":3,"title":"Twins","release_date":"2012-01-01","runtime":100}`)
	f.tmdb.set("/movie/4", `{"id":4,"title":"Twins","release_date":"2012-02-02","runtime":60}`)
	f.scan("films")
	ids := f.items("films")
	alien, home, nobody := ids["Alien (1979).mkv"], ids["Home (2015).mkv"], ids["Nobody Knows This (2001).mkv"]
	if got := f.movie(alien); got.MetadataState != fractalv1.MetadataState_PENDING {
		t.Fatalf("after the scan: %v", got.MetadataState)
	}

	waiting := func() int32 { return f.getLibrary("films").MetadataPendingCount }
	if got := waiting(); got != 4 {
		t.Errorf("waiting after the scan: %d", got)
	}

	// Without a key the parsed names stay, unmatched.
	f.lookUp()
	for _, id := range []string{alien, home, nobody} {
		if got := f.movie(id); got.MetadataState != fractalv1.MetadataState_UNMATCHED {
			t.Errorf("no key: %v", got.MetadataState)
		}
	}
	if len(f.tmdb.requests) != 0 {
		t.Errorf("requests without a key: %v", f.tmdb.requests)
	}
	f.errStatus(f.post("/v1/movies/"+alien+":refreshMetadata", f.token, ""), 400, "FAILED_PRECONDITION")

	if got := waiting(); got != 0 {
		t.Errorf("waiting without a key: %d", got)
	}

	// A key has them looked up again, through a busy provider.
	f.setKey(testKey)
	f.tmdb.busy = 2
	f.lookUp()
	got := f.movie(alien)
	if got.MetadataState != fractalv1.MetadataState_MATCHED || got.TmdbId != 348 || got.ImdbId != "tt0078748" ||
		got.ContentRating != "R" || got.Runtime.GetSeconds() != 117*60 || got.ReleaseDate.GetYear() != 1979 ||
		len(got.Genres) != 1 || len(got.Studios) != 1 || got.Overview == "" || got.Tagline == "" {
		t.Errorf("match: %v", got)
	}
	if len(got.Cast) != 1 || got.Cast[0].Character != "Ripley" || len(got.Crew) != 1 || got.Crew[0].Job != "Director" {
		t.Errorf("credits: %v %v", got.Cast, got.Crew)
	}
	person := decode(f.authEnv, f.get("/v1/people/"+got.Cast[0].PersonId, f.token), &fractalv1.Person{})
	if person.Name != "Sigourney Weaver" || person.Biography == "" || person.BirthDate.GetYear() != 1949 || person.CreditCount != 1 {
		t.Errorf("person: %v", person)
	}
	// The provider's other titles are kept for search.
	if err := f.search.Refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	res := decode(f.authEnv, f.get("/v1:search?query=oitavo+passageiro", f.token), &fractalv1.SearchResponse{})
	if len(res.Results) != 1 || res.Results[0].GetMovie().GetId() != alien {
		t.Errorf("alternate title: %v", res)
	}
	if state := f.movie(home).MetadataState; state != fractalv1.MetadataState_UNMATCHED {
		t.Errorf("ambiguous: %v", state)
	}
	if got := f.movie(ids["Twins (2012).mkv"]); got.TmdbId != 4 {
		t.Errorf("told apart by running time: %v", got)
	}
	if got := f.movie(nobody); got.MetadataState != fractalv1.MetadataState_UNMATCHED || got.Title != "Nobody Knows This" {
		t.Errorf("no match: %v", got)
	}

	// A new scan looks up only what is new.
	f.tmdb.requests = nil
	f.scan("films")
	f.lookUp()
	if len(f.tmdb.requests) != 0 {
		t.Errorf("rescan asked %v", f.tmdb.requests)
	}

	// Refresh: a chosen ID settles an ambiguous title.
	f.tmdb.set("/movie/2", `{"id":2,"title":"Home Again","release_date":"2015-06-01"}`)
	f.status(f.patch("/v1/movies/"+home+"?updateMask=tmdbId", f.token, `{"tmdbId":"2"}`), 200)
	op := decode(f.authEnv, f.post("/v1/movies/"+home+":refreshMetadata", f.token, ""), &fractalv1.Operation{})
	f.wait(op.Id)
	op = f.operation(f.token, op.Id)
	result := &fractalv1.Movie{}
	if err := op.GetResponse().UnmarshalTo(result); err != nil || result.Title != "Home Again" {
		t.Errorf("refresh: %v %v", op, err)
	}

	// A locked title is left alone.
	f.status(f.patch("/v1/movies/"+alien+"?updateMask=title,metadataLocked", f.token, `{"title":"Mine","metadataLocked":true}`), 200)
	f.errStatus(f.post("/v1/movies/"+alien+":refreshMetadata", f.token, ""), 400, "FAILED_PRECONDITION")
	f.setKey(testKey + "x")
	f.setKey(testKey)
	f.lookUp()
	if got := f.movie(alien); got.Title != "Mine" {
		t.Errorf("locked: %q", got.Title)
	}

	f.createUser(f.token, "mia", "MEMBER")
	session := f.signInAs("mia").AccessToken
	f.errStatus(f.post("/v1/movies/"+home+":refreshMetadata", session, ""), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/movies/m_none:refreshMetadata", f.token, ""), 404, "NOT_FOUND")
	f.errStatus(f.post("/v1/movies/"+home+":refreshMetadata?x=1", f.token, ""), 400, "INVALID_ARGUMENT")

	// A refused key fails the lookups without repeating them for every title.
	f.setKey("wrong-key-000000")
	f.status(f.patch("/v1/movies/"+nobody+"?updateMask=title", f.token, `{"title":"Still"}`), 200)
	f.lookUp()
	if state := f.movie(nobody).MetadataState; state != fractalv1.MetadataState_FAILED {
		t.Errorf("refused key: %v", state)
	}
}

func TestShowMetadata(t *testing.T) {
	f := newMetadataEnv(t)
	f.setKey(testKey)
	f.tmdb.set("/search/tv?The Wire", `{"results":[{"id":1438,"name":"The Wire","first_air_date":"2002-06-02"}]}`)
	f.tmdb.set("/tv/1438", `{"id":1438,"name":"The Wire","overview":"Baltimore.","first_air_date":"2002-06-02","last_air_date":"2008-03-09",
		"status":"Ended","genres":[{"name":"Crime"}],"networks":[{"name":"HBO"}],"created_by":[{"id":5,"name":"David Simon"}],
		"aggregate_credits":{"cast":[{"id":17287,"name":"Dominic West","order":0,"roles":[{"character":"McNulty"}]}]},
		"external_ids":{"tvdb_id":79126},"content_ratings":{"results":[{"iso_3166_1":"US","rating":"TV-MA"}]}}`)
	f.tmdb.set("/tv/1438/season/1", `{"id":3900,"name":"Season 1","overview":"The detail.","air_date":"2002-06-02","episodes":[
		{"id":1,"episode_number":1,"name":"The Target","overview":"A trial.","air_date":"2002-06-02","runtime":60,
		 "guest_stars":[{"id":7,"name":"A Guest","character":"Gant"}],"crew":[{"id":8,"name":"A Director","job":"Director","department":"Directing"}]},
		{"id":2,"episode_number":2,"name":"The Detail","runtime":55},
		{"id":3,"episode_number":3,"name":"The Buys","runtime":55}]}`)
	f.library("tv", "TV_SHOWS", "tv")
	f.file("tv/The Wire/Season 1/S01E01.mkv", "1")
	f.file("tv/The Wire/Season 1/S01E02-E03.mkv", "2")
	f.file("tv/The Wire/Season 1/S01E09.mkv", "9")
	f.scan("tv")
	f.lookUp()

	list := decode(f.authEnv, f.get("/v1/tvShows?view=FULL", f.token), &fractalv1.ListTvShowsResponse{})
	show := list.TvShows[0]
	if show.TmdbId != 1438 || show.TvdbId != "79126" || show.Status != fractalv1.TvShow_ENDED || show.ContentRating != "TV-MA" ||
		len(show.Networks) != 1 || len(show.Cast) != 1 || show.Cast[0].Character != "McNulty" || len(show.Crew) != 1 {
		t.Errorf("show: %v", show)
	}
	season := decode(f.authEnv, f.get("/v1/tvShows/"+show.Id+"/seasons/1", f.token), &fractalv1.Season{})
	if season.Overview != "The detail." || season.TmdbId != 3900 {
		t.Errorf("season: %v", season)
	}
	episodes := func() []*fractalv1.Episode {
		return decode(f.authEnv, f.get("/v1/tvShows/"+show.Id+"/seasons/1/episodes?view=FULL", f.token), &fractalv1.ListEpisodesResponse{}).Episodes
	}
	got := episodes()
	if got[0].Title != "The Target" || got[0].Runtime.GetSeconds() != 3600 || len(got[0].GuestStars) != 1 || len(got[0].Crew) != 1 {
		t.Errorf("episode 1: %v", got[0])
	}
	if got[1].Title != "The Detail / The Buys" || got[1].Runtime.GetSeconds() != 110*60 {
		t.Errorf("double episode: %v", got[1])
	}
	if got[2].Title != "Episode 9" {
		t.Errorf("unknown episode: %v", got[2])
	}
	if n := f.count("SELECT count(*) FROM episodes WHERE metadata_state = 3"); n != 1 {
		t.Errorf("%d unmatched episodes", n)
	}

	// Refreshing the show brings its episodes up to date, but the locked one.
	f.status(f.patch("/v1/tvShows/"+show.Id+"/seasons/1/episodes/"+got[0].Id+"?updateMask=title,metadataLocked", f.token,
		`{"title":"Mine","metadataLocked":true}`), 200)
	f.tmdb.set("/tv/1438/season/1", `{"id":3900,"episodes":[{"id":1,"episode_number":1,"name":"New"},{"id":9,"episode_number":9,"name":"Nine"}]}`)
	op := decode(f.authEnv, f.post("/v1/tvShows/"+show.Id+":refreshMetadata", f.token, ""), &fractalv1.Operation{})
	f.wait(op.Id)
	if op = f.operation(f.token, op.Id); op.GetError() != nil {
		t.Fatal(op.GetError())
	}
	got = episodes()
	if got[0].Title != "Mine" || got[2].Title != "Nine" {
		t.Errorf("after refresh: %q %q", got[0].Title, got[2].Title)
	}
	f.errStatus(f.post("/v1/tvShows/tv_none:refreshMetadata", f.token, ""), 404, "NOT_FOUND")

	// Titles that go take their people with them.
	f.status(f.del("/v1/tvShows/"+show.Id, f.token), 200)
	if n := f.count("SELECT count(*) FROM people"); n != 0 {
		t.Errorf("%d people left", n)
	}
}

// What follows the reading of the files in a scan, such as extracting their
// subtitles, can take hours. Titles are not to wait for it.
func TestMetadataDoesNotWaitForTheScanToEnd(t *testing.T) {
	f := newMetadataEnv(t)
	f.setKey(testKey)
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	f.authEnv.library.OnScanned(func(context.Context, catalog.Scanned) error { <-release; return nil })
	ctx, cancel := context.WithCancel(t.Context())
	var worker sync.WaitGroup
	worker.Go(func() { f.authEnv.library.RunMetadata(ctx) })
	t.Cleanup(func() { finish(); cancel(); worker.Wait() })

	f.library("films", "MOVIES", "films")
	f.file("films/Alien (1979).mkv", "a")
	srv := httptest.NewServer(f.h)
	defer srv.Close()
	events, _ := subscribe(t, srv, "topics=libraries", f.token)
	events.expect("ACK", "")
	op := decode(f.authEnv, f.post("/v1/libraries/films:scan", f.token, ""), &fractalv1.Operation{})
	matched := func() bool {
		id, ok := f.items("films")["Alien (1979).mkv"]
		return ok && f.movie(id).MetadataState == fractalv1.MetadataState_MATCHED
	}
	for deadline := time.Now().Add(5 * time.Second); !matched(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("not looked up while the scan was still going")
		}
	}
	// The library is announced with one title to look up, then with none.
	for waited := false; ; {
		frame := events.next()
		if frame.Type != "RESOURCE_UPDATED" || frame.ResourceType != "Library" {
			continue
		}
		count := frame.Payload["metadataPendingCount"]
		if count == float64(1) {
			waited = true
		} else if waited && count == float64(0) {
			break
		}
	}
	finish()
	f.wait(op.Id)
}
