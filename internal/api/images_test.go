package api

import (
	"encoding/base64"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const posterDetails = `{"id":348,"title":"Alien","release_date":"1979-05-25",
	"poster_path":"/red-400x600.png","backdrop_path":"/gone-1280x720.png",
	"images":{"posters":[{"file_path":"/red-400x600.png","width":400,"height":600},{"file_path":"/green-400x600.png","width":400,"height":600,"iso_639_1":"en"}]},
	"credits":{"cast":[{"id":1,"name":"Sigourney Weaver","order":0,"profile_path":"/blue-100x150.png"}]}}`

// newImageEnv has two films: Alien with pictures, and a copy of it matched to
// an entry with the same poster under another name.
func newImageEnv(t *testing.T) (f *metadataEnv, alien, other string) {
	t.Helper()
	f = newMetadataEnv(t)
	f.tmdb.set("/movie/348", posterDetails)
	f.tmdb.set("/search/movie?Copy", `{"results":[{"id":2,"title":"Copy","release_date":"2000-01-01"}]}`)
	f.tmdb.set("/movie/2", `{"id":2,"title":"Copy","poster_path":"/red-400x600.png?again"}`)
	f.setKey(testKey)
	f.library("films", "MOVIES", "films")
	f.file("films/Alien (1979).mkv", "a")
	f.file("films/Copy (2000).mkv", "c")
	f.scan("films")
	f.lookUp()
	ids := f.items("films")
	return f, ids["Alien (1979).mkv"], ids["Copy (2000).mkv"]
}

func (f *metadataEnv) image(path, token string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), "GET", path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func TestImages(t *testing.T) {
	f, alien, other := newImageEnv(t)
	got := f.movie(alien)
	poster := got.Images.GetPoster()
	if poster == nil || poster.CacheState != fractalv1.Image_CACHED || poster.Path != "/v1/images/"+poster.Id ||
		poster.Width != 400 || poster.Height != 600 || poster.Blurhash == "" || poster.DominantColor != "#c80000" ||
		poster.SizeBytes == 0 || !strings.HasSuffix(poster.SourceUri, "/img/red-400x600.png") {
		t.Fatalf("poster: %v", poster)
	}
	if alt := got.Images.Alternates; len(alt) != 1 || alt[0].CacheState != fractalv1.Image_PENDING || alt[0].LanguageCode != "en" {
		t.Errorf("alternates: %v", alt)
	}
	if got.Cast[0].ProfileImage.GetCacheState() != fractalv1.Image_CACHED {
		t.Errorf("profile: %v", got.Cast[0])
	}
	// The same bytes from two places are one file.
	if again := f.movie(other).Images.GetPoster(); again.Id != poster.Id {
		t.Errorf("%s and %s", again.Id, poster.Id)
	}
	if n := f.count("SELECT count(*) FROM image_files"); n != 2 {
		t.Errorf("%d files", n)
	}
	// A list has the selected images only.
	list := decode(f.authEnv, f.get("/v1/movies", f.token), &fractalv1.ListMoviesResponse{})
	if set := list.Movies[0].Images; set.GetPoster().GetId() != poster.Id || len(set.Alternates) != 0 {
		t.Errorf("basic: %v", set)
	}

	// Delivery, anonymous while that is allowed.
	for query, width := range map[string]int{"": 400, "?size=original": 400, "?size=w92": 92, "?size=w1280": 400} {
		w := f.image(poster.Path+query, "")
		cfg, _, err := image.DecodeConfig(w.Body)
		if w.Code != 200 || err != nil || cfg.Width != width || w.Header().Get("Content-Type") != "image/png" ||
			!strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%q: %d %v %d %v", query, w.Code, err, cfg.Width, w.Header())
		}
	}
	r := httptest.NewRequestWithContext(f.t.Context(), "GET", poster.Path, nil)
	r.Header.Set("If-None-Match", `"`+poster.Id+`"`)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if w.Code != http.StatusNotModified {
		t.Errorf("If-None-Match: %d", w.Code)
	}
	for path, status := range map[string]int{
		poster.Path + "?size=w100": 400, "/v1/images/img_00000000000000000000000000000000": 404, "/v1/images/nope": 404,
		// The backdrop is not at the provider.
		got.Images.GetBackdrop().GetPath(): 404,
		// An alternate is fetched when first asked for.
		got.Images.Alternates[0].Path: 200,
	} {
		if w := f.image(path, ""); w.Code != status || (status != 200 && w.Body.Len() != 0) {
			t.Errorf("%s: %d %q, want %d", path, w.Code, w.Body, status)
		}
	}
	if b := f.movie(alien).Images.GetBackdrop(); b.CacheState != fractalv1.Image_FAILED || b.CacheError == nil {
		t.Errorf("backdrop: %v", b)
	}

	f.status(f.patchSettings(f.token, "imageCache.allowAnonymousImages", `{"imageCache":{"allowAnonymousImages":false}}`), 200)
	if w := f.image(poster.Path, ""); w.Code != 401 || w.Body.Len() != 0 {
		t.Errorf("anonymous off: %d %q", w.Code, w.Body)
	}
	if w := f.image(poster.Path, f.token); w.Code != 200 || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private") {
		t.Errorf("with a token: %d %v", w.Code, w.Header())
	}
}

func TestSetImage(t *testing.T) {
	f, alien, _ := newImageEnv(t)
	set := "/v1/movies/" + alien + ":setImage"
	poster := func() *fractalv1.Image { return f.movie(alien).Images.GetPoster() }
	alternate := f.movie(alien).Images.Alternates[0].Id

	f.createUser(f.token, "mia", "MEMBER")
	member := f.signInAs("mia").AccessToken
	f.errStatus(f.post(set, member, `{"type":"POSTER"}`), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/movies/m_none:setImage", f.token, `{"type":"POSTER"}`), 404, "NOT_FOUND")
	f.errField(f.post(set, f.token, `{"type":"STILL"}`), "type")
	f.errField(f.post(set, f.token, `{"type":"POSTER","imageId":"img_other"}`), "imageId")
	f.errField(f.post(set, f.token, `{"type":"POSTER","content":"bm90IGFuIGltYWdl"}`), "content")

	f.status(f.post(set, f.token, `{"type":"POSTER","imageId":"`+alternate+`"}`), 200)
	if got := poster(); !strings.HasSuffix(got.SourceUri, "green-400x600.png") {
		t.Errorf("chosen: %v", got)
	}

	upload := base64.StdEncoding.EncodeToString(pngImage(20, 30, color.NRGBA{R: 1, G: 2, B: 3, A: 255}))
	up := decode(f.authEnv, f.post(set, f.token, `{"type":"POSTER","content":"`+upload+`"}`), &fractalv1.Movie{})
	if p := up.Images.GetPoster(); p.Width != 20 || p.SourceUri != "" || p.CacheState != fractalv1.Image_CACHED {
		t.Errorf("uploaded: %v", p)
	}
	uploaded := poster().Id
	if w := f.image("/v1/images/"+uploaded, ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" {
		t.Errorf("upload served: %d %v", w.Code, w.Header())
	}

	// A lookup leaves the chosen image, and offers the others again.
	f.status(f.post("/v1/movies/"+alien+":refreshMetadata", f.token, ""), 200)
	f.waitAll()
	if got := f.movie(alien).Images; got.Poster.Id != uploaded || len(got.Alternates) != 2 {
		t.Errorf("after refresh: %v", got)
	}

	// Choosing none holds too.
	f.status(f.post(set, f.token, `{"type":"POSTER"}`), 200)
	f.status(f.post("/v1/movies/"+alien+":refreshMetadata", f.token, ""), 200)
	f.waitAll()
	if got := poster(); got != nil {
		t.Errorf("removed, then refreshed: %v", got)
	}
	if w := f.image("/v1/images/"+uploaded, ""); w.Code != 404 {
		t.Errorf("the dropped upload: %d", w.Code)
	}
}

func TestImageCache(t *testing.T) {
	f, alien, _ := newImageEnv(t)
	stats := func() *fractalv1.ImageCacheStats {
		t.Helper()
		return decode(f.authEnv, f.get("/v1/imageCache", f.token), &fractalv1.ImageCacheStats{})
	}
	before := stats()
	// Poster and profile; alternate and a second poster source pending or
	// cached; the backdrop failed.
	if before.CachedCount != 3 || before.PendingCount != 1 || before.FailedCount != 1 || before.TotalSizeBytes == 0 {
		t.Errorf("stats: %v", before)
	}

	f.createUser(f.token, "mia", "MEMBER")
	member := f.signInAs("mia").AccessToken
	f.errStatus(f.get("/v1/imageCache", member), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/imageCache:purge", member, "{}"), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/imageCache:warm", member, "{}"), 403, "PERMISSION_DENIED")
	f.errField(f.post("/v1/imageCache:purge", f.token, `{"types":["TYPE_UNSPECIFIED"]}`), "types")
	f.errField(f.post("/v1/imageCache:warm", f.token, `{"libraryIds":["none"]}`), "libraryIds")

	poster := f.movie(alien).Images.GetPoster()
	purged := decode(f.authEnv, f.post("/v1/imageCache:purge", f.token, `{"types":["POSTER"]}`), &fractalv1.PurgeImageCacheResponse{})
	if purged.PurgedCount != 1 || purged.FreedBytes == 0 {
		t.Errorf("purged: %v", purged)
	}
	if got := f.movie(alien).Images.GetPoster(); got.CacheState != fractalv1.Image_PENDING {
		t.Errorf("after purge: %v", got)
	}
	// The old URL still works: the image is fetched again.
	if w := f.image(poster.Path, ""); w.Code != 200 {
		t.Errorf("after purge: %d", w.Code)
	}

	decode(f.authEnv, f.post("/v1/imageCache:purge", f.token, `{}`), &fractalv1.PurgeImageCacheResponse{})
	op := decode(f.authEnv, f.post("/v1/imageCache:warm", f.token, `{"libraryIds":["films"]}`), &fractalv1.Operation{})
	f.wait(op.Id)
	result := &fractalv1.WarmImageCacheResponse{}
	if err := f.operation(f.token, op.Id).GetResponse().UnmarshalTo(result); err != nil || result.CachedCount != 3 || result.FailedCount != 1 {
		t.Errorf("warm: %v %v", result, err)
	}
	if got := f.movie(alien).Images.GetPoster(); got.CacheState != fractalv1.Image_CACHED || got.Id != poster.Id {
		t.Errorf("after warm: %v", got)
	}

	f.status(f.post("/v1/imageCache:purge", f.token, `{"failedOnly":true}`), 200)
	if got := stats(); got.FailedCount != 0 {
		t.Errorf("failures kept: %v", got)
	}

	// A bound drops what was used longest ago.
	f.status(f.patchSettings(f.token, "imageCache.maxSizeBytes", `{"imageCache":{"maxSizeBytes":"1"}}`), 200)
	f.status(f.post("/v1/imageCache:purge", f.token, `{}`), 200)
	f.status(f.post("/v1/imageCache:warm", f.token, `{}`), 200)
	f.waitAll()
	if n := f.count("SELECT count(*) FROM image_files"); n != 1 {
		t.Errorf("%d files in a cache of one byte", n)
	}
}

func TestAvatar(t *testing.T) {
	f := newMetadataEnv(t)
	mia := f.createUser(f.token, "mia", "MEMBER")
	f.createUser(f.token, "noah", "MEMBER")
	member := f.signInAs("mia").AccessToken
	picture := base64.StdEncoding.EncodeToString(pngImage(1000, 1000, color.NRGBA{G: 9, A: 255}))

	got := decode(f.authEnv, f.post("/v1/users/me:setAvatar", member, `{"content":"`+picture+`"}`), &fractalv1.User{})
	if got.Avatar.GetWidth() != 512 || got.Avatar.GetType() != fractalv1.Image_AVATAR {
		t.Fatalf("avatar: %v", got.Avatar)
	}
	if w := f.image(got.Avatar.Path, ""); w.Code != 200 {
		t.Errorf("served: %d", w.Code)
	}
	if signedIn := f.signInAs("mia"); signedIn.User.Avatar.GetId() != got.Avatar.Id {
		t.Errorf("sign-in: %v", signedIn.User)
	}
	noah := f.signInAs("noah").AccessToken
	f.errStatus(f.post("/v1/users/"+mia.Id+":setAvatar", noah, `{}`), 403, "PERMISSION_DENIED")
	f.errStatus(f.post("/v1/users/u_none:setAvatar", f.token, `{}`), 404, "NOT_FOUND")
	f.errField(f.post("/v1/users/me:setAvatar", member, `{"content":"aGk="}`), "content")

	removed := decode(f.authEnv, f.post("/v1/users/"+mia.Id+":setAvatar", f.token, `{}`), &fractalv1.User{})
	if removed.Avatar != nil {
		t.Errorf("removed: %v", removed.Avatar)
	}
	if w := f.image(got.Avatar.Path, ""); w.Code != 404 {
		t.Errorf("the old avatar: %d", w.Code)
	}
}

// waitAll waits for every operation to finish.
func (f *metadataEnv) waitAll() {
	f.t.Helper()
	for _, op := range f.listOperations(f.token, "").Operations {
		f.wait(op.Id)
	}
}
