package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ringmaster217/fractal/internal/auth"
	"github.com/ringmaster217/fractal/internal/delivery"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

const segmentBytes = 1000

type playEnv struct {
	*jobEnv
	arrival, heat, pilot string
}

// newPlayEnv has two films and an episode, and in place of the delivery routes
// one that serves segmentBytes of anything.
func newPlayEnv(t *testing.T) *playEnv {
	t.Helper()
	root := t.TempDir()
	probe := func(context.Context, string) (*media.Result, error) { return twoLanguages(1920, 1080), nil }
	var env *authEnv
	routes := func(rt *Router, _ *auth.Service) {
		serve := func(segment bool) HandlerFunc {
			m := mediaRequest{item: "item", segment: segment}
			return func(w http.ResponseWriter, r *http.Request) error {
				return deliver(env.playback, m, func(w http.ResponseWriter, r *http.Request, _ *delivery.Grant) (served, error) {
					_, err := io.WriteString(w, strings.Repeat("x", segmentBytes))
					return served{segment: segment, profile: r.PathValue("profile")}, err
				})(w, r)
			}
		}
		rt.Handle("GET", "/v1/test/{item}/manifest", serve(false), Bare())
		rt.Handle("GET", "/v1/test/{item}/segment/{profile}", serve(true), Bare())
	}
	disks := &fakeDisks{free: map[string]int64{}, state: map[string]fractalv1.StorageLocation_State{}}
	env = newAuthEnv(t, envOptions{browseRoots: []string{root}, probe: probe, routes: routes, diskProbe: disks.probe})
	e := &playEnv{jobEnv: &jobEnv{authEnv: env, root: root, disks: disks}}
	e.token = e.setup().AccessToken
	films := e.library("films", "MOVIES", "Arrival (2016).mkv", "Heat (1995).mkv")
	e.arrival, e.heat = films["Arrival (2016).mkv"], films["Heat (1995).mkv"]
	shows := e.library("shows", "TV_SHOWS", "Severance/Season 01/Severance S01E01.mkv")
	e.pilot = shows["Severance S01E01.mkv"]
	return e
}

func (e *playEnv) movie(token, item, device string) response {
	e.t.Helper()
	return e.post("/v1/movies/"+item+":createPlaybackSession", token, fmt.Sprintf(`{"deviceName":%q,"deviceId":%q}`, device, device))
}

func (e *playEnv) create(token, item, device string) *fractalv1.CreatePlaybackSessionResponse {
	e.t.Helper()
	return decode(e.authEnv, e.movie(token, item, device), &fractalv1.CreatePlaybackSessionResponse{})
}

func (e *playEnv) session(id string) *fractalv1.PlaybackSession {
	e.t.Helper()
	return decode(e.authEnv, e.get("/v1/playbackSessions/"+id, e.token), &fractalv1.PlaybackSession{})
}

func (e *playEnv) list(token, query string) []string {
	e.t.Helper()
	var ids []string
	for _, s := range decode(e.authEnv, e.get("/v1/playbackSessions"+query, token), &fractalv1.ListPlaybackSessionsResponse{}).PlaybackSessions {
		ids = append(ids, s.Id)
	}
	slices.Sort(ids)
	return ids
}

func sorted(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

// segment fetches media with a delivery token.
func (e *playEnv) segment(item, token string) response {
	e.t.Helper()
	return e.get("/v1/test/"+item+"/segment/1080p-h264?token="+token, "")
}

// refused is a delivery refusal: a status and nothing else.
func (e *playEnv) refused(r response, status int) {
	e.t.Helper()
	e.status(r, status)
	if r.Body.Len() != 0 {
		e.t.Fatalf("body %s", r.body())
	}
}

// fetch is a media request with a bearer credential and other headers.
func (e *playEnv) fetch(path, token string, header map[string]string) response {
	e.t.Helper()
	req := httptest.NewRequestWithContext(e.t.Context(), "GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return response{w}
}

func (e *playEnv) settings(mask, body string) {
	e.t.Helper()
	e.status(e.patch("/v1/settings?updateMask="+mask, e.token, body), 200)
}

func (e *playEnv) sweep() {
	e.t.Helper()
	if err := e.playback.Sweep(e.t.Context()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *playEnv) finished(id string, state fractalv1.PlaybackSession_State, reason fractalv1.PlaybackSession_TerminationReason) {
	e.t.Helper()
	s := e.session(id)
	if s.State != state || s.TerminationReason != reason || s.EndTime == nil {
		e.t.Fatalf("session %v, want %v %v", s, state, reason)
	}
}

// person makes a user and signs them in.
func (e *playEnv) person(name, role string) (*fractalv1.User, string) {
	e.t.Helper()
	u := e.createUser(e.token, name, role)
	return u, e.signInAs(name).AccessToken
}

func TestCreatePlaybackSession(t *testing.T) {
	e := newPlayEnv(t)
	got := e.create(e.token, e.arrival, "TV")
	s := got.Session
	if s.State != fractalv1.PlaybackSession_STARTING || s.Origin != fractalv1.PlaybackSession_EXPLICIT || s.GetMovieId() != e.arrival ||
		s.ItemSummary.GetTitle() != "Arrival" || s.Duration.AsDuration() != 90*time.Minute || s.AuthSessionId == "" || s.DeviceName != "TV" ||
		s.IpAddress == "" || !strings.HasPrefix(got.Token, "dt_") || !strings.HasPrefix(got.Token, s.DeliveryTokenPrefix) ||
		got.ManifestUrl != "/v1/movies/"+e.arrival+"/dash/manifest.mpd?token="+got.Token ||
		!got.ExpireTime.AsTime().Equal(s.StartTime.AsTime().Add(8*time.Hour)) {
		t.Fatalf("created %v", got)
	}

	row := decode(e.authEnv, e.get("/v1/playbackSessions/"+s.Id, e.token), &fractalv1.PlaybackSession{})
	if row.Id != s.Id {
		t.Fatalf("read %v", row)
	}
	if n := e.count("SELECT count(*) FROM playback_sessions WHERE token_hash = CAST(? AS BLOB)", got.Token); n != 0 {
		t.Fatal("the token is stored as it is")
	}

	for _, path := range []string{"/v1/episodes/" + e.pilot, "/v1/tvShows/{show}/seasons/{season}/episodes/" + e.pilot} {
		if strings.Contains(path, "{show}") {
			var show, season string
			if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT tv_show_id, season_number FROM episodes WHERE id = ?",
				e.pilot).Scan(&show, &season); err != nil {
				t.Fatal(err)
			}
			path = strings.NewReplacer("{show}", show, "{season}", season).Replace(path)
		}
		got := decode(e.authEnv, e.post(path+":createPlaybackSession", e.token, `{}`), &fractalv1.CreatePlaybackSessionResponse{})
		if got.Session.GetEpisodeId() != e.pilot || got.ManifestUrl != "/v1/episodes/"+e.pilot+"/dash/manifest.mpd?token="+got.Token {
			t.Fatalf("%s: %v", path, got)
		}
	}

	e.errStatus(e.movie("", e.arrival, "TV"), 401, "UNAUTHENTICATED")
	e.errStatus(e.movie(e.token, "m_none", "TV"), 404, "NOT_FOUND")
	e.errStatus(e.movie(e.token, e.pilot, "TV"), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/episodes/"+e.arrival+":createPlaybackSession", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/tvShows/tv_none/seasons/x/episodes/"+e.pilot+":createPlaybackSession", e.token, `{}`), 404, "NOT_FOUND")
	e.errField(e.movie(e.token, e.arrival, strings.Repeat("x", 201)), "deviceName")

	body := fmt.Sprintf(`{"username":"nobody","password":%q,"role":"GUEST","permissionOverrides":["-LIBRARY_READ"]}`, password)
	e.status(e.post("/v1/users", e.token, body), 200)
	e.errStatus(e.movie(e.signInAs("nobody").AccessToken, e.arrival, "TV"), 403, "PERMISSION_DENIED")

	// A film in a library the user may not see is not there.
	body = fmt.Sprintf(`{"username":"kid","password":%q,"role":"GUEST","libraryIds":["shows"]}`, password)
	e.status(e.post("/v1/users", e.token, body), 200)
	e.errStatus(e.movie(e.signInAs("kid").AccessToken, e.arrival, "TV"), 404, "NOT_FOUND")
}

func TestReadAndUpdatePlaybackSessions(t *testing.T) {
	e := newPlayEnv(t)
	_, member := e.person("mia", "MEMBER")
	_, other := e.person("omar", "MEMBER")
	mine := e.create(member, e.arrival, "Phone").Session.Id
	owners := e.create(e.token, e.heat, "TV").Session.Id

	e.status(e.get("/v1/playbackSessions/"+mine, member), 200)
	e.status(e.get("/v1/playbackSessions/"+mine, e.token), 200)
	e.errStatus(e.get("/v1/playbackSessions/"+mine, other), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/playbackSessions/ps_none", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/playbackSessions/"+mine, ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/playbackSessions", ""), 401, "UNAUTHENTICATED")

	for name, c := range map[string]struct {
		token, query string
		want         []string
	}{
		"own":                 {member, "", sorted(mine)},
		"none":                {other, "", nil},
		"all":                 {e.token, "", sorted(mine, owners)},
		"another's by filter": {member, "?filter=state%20%3D%20STARTING%20OR%20userId%20!%3D%20%22x%22", sorted(mine)},
		"by film":             {e.token, "?filter=movieId%20%3D%20" + e.heat, sorted(owners)},
		"by device":           {e.token, "?filter=deviceId%20%3D%20Phone&orderBy=lastActivityTime", sorted(mine)},
	} {
		if got := e.list(c.token, c.query); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	page := decode(e.authEnv, e.get("/v1/playbackSessions?pageSize=1", e.token), &fractalv1.ListPlaybackSessionsResponse{})
	if len(page.PlaybackSessions) != 1 || page.GetTotalSize() != 2 || page.NextPageToken == "" {
		t.Fatalf("page %v", page)
	}
	e.errStatus(e.get("/v1/playbackSessions?filter=nonsense%20%3D%201", e.token), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/playbackSessions?orderBy=userId", e.token), 400, "INVALID_ARGUMENT")

	patch := func(token, id, mask, body string) response {
		return e.patch("/v1/playbackSessions/"+id+"?updateMask="+mask, token, body)
	}
	got := decode(e.authEnv, patch(member, mine, "position,state,audioLanguageCode,subtitlesEnabled",
		`{"position":"60s","state":"PAUSED","audioLanguageCode":"ja","subtitlesEnabled":true}`), &fractalv1.PlaybackSession{})
	if got.State != fractalv1.PlaybackSession_PAUSED || got.Position.AsDuration() != time.Minute || got.AudioLanguageCode != "ja" ||
		!got.SubtitlesEnabled {
		t.Fatalf("updated %v", got)
	}
	e.errStatus(patch(e.token, mine, "position", `{"position":"1s"}`), 403, "PERMISSION_DENIED")
	e.errStatus(patch(other, mine, "position", `{"position":"1s"}`), 404, "NOT_FOUND")
	e.errStatus(patch(member, "ps_none", "position", `{"position":"1s"}`), 404, "NOT_FOUND")
	e.errStatus(patch("", mine, "position", `{"position":"1s"}`), 401, "UNAUTHENTICATED")
	e.errField(patch(member, mine, "deviceName", `{"deviceName":"x"}`), "updateMask")
	e.errField(patch(member, mine, "state", `{"state":"TERMINATED"}`), "state")
	e.errField(patch(member, mine, "position", `{"position":"86400s"}`), "position")
	e.errStatus(e.patch("/v1/playbackSessions/"+mine, member, `{"position":"1s"}`), 400, "INVALID_ARGUMENT")

	got = decode(e.authEnv, patch(member, mine, "state", `{"state":"ENDED"}`), &fractalv1.PlaybackSession{})
	if got.State != fractalv1.PlaybackSession_ENDED || got.TerminationReason != fractalv1.PlaybackSession_CLIENT_STOPPED || got.EndTime == nil {
		t.Fatalf("ended %v", got)
	}
	e.errStatus(patch(member, mine, "position", `{"position":"1s"}`), 400, "FAILED_PRECONDITION")
	if got := e.list(member, ""); got != nil {
		t.Errorf("an ended session is listed by default: %v", got)
	}
	if got := e.list(member, "?filter=state%20%3D%20ENDED"); !slices.Equal(got, sorted(mine)) {
		t.Errorf("ended: %v", got)
	}
}

func TestTerminatePlaybackSession(t *testing.T) {
	e := newPlayEnv(t)
	member, token := e.person("mia", "MEMBER")
	_, other := e.person("omar", "MEMBER")
	owner := decode(e.authEnv, e.get("/v1/users/me", e.token), &fractalv1.User{})

	srv := httptest.NewServer(e.h)
	defer srv.Close()
	client, _ := subscribe(t, srv, "topics=users/me/playbackSessions", token)

	played := e.create(token, e.arrival, "Phone")
	id := played.Session.Id
	client.expect("ACK", "")
	client.expect("RESOURCE_CREATED", "")
	e.status(e.segment(e.arrival, played.Token), 200)
	client.expect("RESOURCE_UPDATED", "")

	stop := "/v1/playbackSessions/" + id + ":terminate"
	e.errStatus(e.post(stop, "", `{}`), 401, "UNAUTHENTICATED")
	e.errStatus(e.post(stop, other, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/playbackSessions/ps_none:terminate", e.token, `{}`), 404, "NOT_FOUND")
	e.errField(e.post(stop, e.token, `{"reason":"ITEM_DELETED"}`), "reason")
	e.errField(e.post(stop, e.token, `{"message":"`+strings.Repeat("x", 501)+`"}`), "message")

	got := decode(e.authEnv, e.post(stop, e.token, `{"message":"Bedtime"}`), &fractalv1.PlaybackSession{})
	if got.State != fractalv1.PlaybackSession_TERMINATED || got.TerminationReason != fractalv1.PlaybackSession_ADMIN_TERMINATED ||
		got.TerminatedByUserId != owner.Id || got.TerminationMessage != "Bedtime" || got.UserId != member.Id {
		t.Fatalf("terminated %v", got)
	}
	// The next request is refused.
	e.refused(e.segment(e.arrival, played.Token), 401)
	e.refused(e.get("/v1/test/"+e.arrival+"/manifest?token="+played.Token, ""), 401)
	for {
		f := client.next()
		if f.Type == "PLAYBACK_TERMINATED" {
			if f.ResourceID != id || f.Payload["terminationMessage"] != "Bedtime" || f.Payload["terminationReason"] != "ADMIN_TERMINATED" {
				t.Fatalf("event %v", f)
			}
			break
		}
	}
	// Again, it is as it was.
	again := decode(e.authEnv, e.post(stop, token, `{}`), &fractalv1.PlaybackSession{})
	if again.TerminationReason != fractalv1.PlaybackSession_ADMIN_TERMINATED {
		t.Fatalf("again %v", again)
	}

	second := e.create(token, e.arrival, "Phone").Session.Id
	got = decode(e.authEnv, e.post("/v1/playbackSessions/"+second+":terminate", token, `{}`), &fractalv1.PlaybackSession{})
	if got.TerminationReason != fractalv1.PlaybackSession_USER_TERMINATED || got.TerminatedByUserId != member.Id {
		t.Fatalf("own %v", got)
	}
}

func TestDeliveryTokens(t *testing.T) {
	e := newPlayEnv(t)
	played := e.create(e.token, e.arrival, "TV")
	e.status(e.segment(e.arrival, played.Token), 200)
	e.status(e.get("/v1/test/"+e.arrival+"/manifest?token="+played.Token, ""), 200)
	// As a bearer credential it streams too.
	e.status(e.fetch("/v1/test/"+e.arrival+"/segment/720p-h264", played.Token, nil), 200)

	e.refused(e.segment(e.heat, played.Token), 403)
	e.refused(e.fetch("/v1/test/"+e.heat+"/segment/720p-h264", played.Token, nil), 403)
	e.refused(e.segment(e.arrival, "dt_nonsense"), 401)
	e.refused(e.segment(e.arrival, e.token), 401)
	e.refused(e.get("/v1/test/"+e.arrival+"/segment/720p-h264", ""), 401)
	for _, path := range []string{"/v1/users/me", "/v1/movies/" + e.arrival, "/v1/playbackSessions/" + played.Session.Id} {
		e.errStatus(e.get(path, played.Token), 403, "PERMISSION_DENIED")
	}
	e.errStatus(e.post("/v1/playbackSessions/"+played.Session.Id+":terminate", played.Token, `{}`), 403, "PERMISSION_DENIED")

	s := e.session(played.Session.Id)
	if s.State != fractalv1.PlaybackSession_PLAYING || s.SegmentCount != 2 || s.BytesDelivered != 3*segmentBytes ||
		s.CurrentVideoProfileId != "720p-h264" || s.AverageBitrateBps != 3*segmentBytes*8 {
		t.Fatalf("counted %v", s)
	}
	// Pictures can be fetched with one when they are not public.
	image := "/v1/images/img_none"
	e.settings("imageCache.allowAnonymousImages", `{"imageCache":{"allowAnonymousImages":false}}`)
	e.refused(e.get(image, ""), 401)
	e.refused(e.get(image+"?token="+played.Token, ""), 404)
	e.refused(e.get(image, played.Token), 404)

	e.clock.Advance(8 * time.Hour)
	e.refused(e.segment(e.arrival, played.Token), 401)
}

func TestImplicitSessions(t *testing.T) {
	e := newPlayEnv(t)
	_, token := e.person("mia", "MEMBER")
	_, other := e.person("omar", "MEMBER")
	segment := "/v1/test/" + e.arrival + "/segment/1080p-h264"
	all := func() []*fractalv1.PlaybackSession {
		return decode(e.authEnv, e.get("/v1/playbackSessions?filter=origin%20%3D%20IMPLICIT", e.token),
			&fractalv1.ListPlaybackSessionsResponse{}).PlaybackSessions
	}

	// A list of media makes no session; media does.
	e.status(e.fetch("/v1/test/"+e.arrival+"/manifest", token, nil), 200)
	if got := all(); len(got) != 0 {
		t.Fatalf("sessions %v", got)
	}
	agent := map[string]string{"User-Agent": "cast/1"}
	e.status(e.fetch(segment, token, agent), 200)
	e.status(e.fetch(segment, token, agent), 200)
	got := all()
	if len(got) != 1 || got[0].SegmentCount != 2 || got[0].BytesDelivered != 2*segmentBytes || got[0].UserAgent != "cast/1" ||
		got[0].State != fractalv1.PlaybackSession_PLAYING || got[0].DeliveryTokenPrefix != "" {
		t.Fatalf("sessions %v", got)
	}
	id := got[0].Id
	// Another device is another stream, but with the user's limit of 2 the
	// third is refused.
	e.status(e.fetch(segment, token, map[string]string{"User-Agent": "cast/2"}), 200)
	e.settings("playback.maxConcurrentStreamsPerUser", `{"playback":{"maxConcurrentStreamsPerUser":2}}`)
	e.refused(e.fetch(segment, token, map[string]string{"User-Agent": "cast/3"}), 429)

	// A named session is used, and only by its owner and for its item.
	named := map[string]string{"X-Playback-Session": id, "User-Agent": "cast/3"}
	e.status(e.fetch(segment, token, named), 200)
	if s := e.session(id); s.SegmentCount != 3 {
		t.Fatalf("named %v", s)
	}
	e.refused(e.fetch(segment, other, named), 403)
	e.refused(e.fetch("/v1/test/"+e.heat+"/segment/x", token, named), 403)
	e.refused(e.fetch("/v1/test/m_none/segment/x", token, nil), 404)

	// Terminated, it stays so: asking again does not start over.
	e.status(e.post("/v1/playbackSessions/"+id+":terminate", e.token, `{}`), 200)
	e.refused(e.fetch(segment, token, named), 401)
	e.refused(e.fetch(segment, token, agent), 401)

	// Without the permission, or sight of the library, there is nothing.
	body := fmt.Sprintf(`{"username":"nobody","password":%q,"role":"GUEST","permissionOverrides":["-LIBRARY_READ"]}`, password)
	e.status(e.post("/v1/users", e.token, body), 200)
	e.refused(e.fetch(segment, e.signInAs("nobody").AccessToken, nil), 403)
	body = fmt.Sprintf(`{"username":"kid","password":%q,"role":"GUEST","libraryIds":["shows"]}`, password)
	e.status(e.post("/v1/users", e.token, body), 200)
	e.refused(e.fetch(segment, e.signInAs("kid").AccessToken, nil), 404)

	// An API key streams, and is counted.
	key := decode(e.authEnv, e.post("/v1/users/me/apiKeys", e.token, `{"displayName":"box"}`), &fractalv1.ApiKey{})
	e.status(e.fetch(segment, key.Secret, nil), 200)
	e.sweep()
	if n := e.count("SELECT count(*) FROM playback_sessions WHERE api_key_id != '' AND state = 2 AND segment_count = 1"); n != 1 {
		t.Fatalf("%d sessions of the key", n)
	}
	e.status(e.do("DELETE", "/v1/users/me/apiKeys/"+key.Id, e.token, "", ""), 200)
	if n := e.count("SELECT count(*) FROM playback_sessions WHERE api_key_id != '' AND termination_reason = ?",
		int(fractalv1.PlaybackSession_SIGNED_OUT)); n != 1 {
		t.Fatal("the key's stream was not ended")
	}
}

func quota(t *testing.T, r response) []string {
	t.Helper()
	var body struct {
		Error struct {
			Message string
			Details []struct {
				Violations []struct{ Subject, Description string }
			}
		}
	}
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	out := []string{body.Error.Message}
	for _, d := range body.Error.Details {
		for _, v := range d.Violations {
			out = append(out, v.Subject+": "+v.Description)
		}
	}
	return out
}

func TestStreamLimits(t *testing.T) {
	e := newPlayEnv(t)
	member, token := e.person("mia", "MEMBER")
	e.settings("playback.maxConcurrentStreamsPerUser", `{"playback":{"maxConcurrentStreamsPerUser":2}}`)

	first := e.create(token, e.arrival, "Living Room TV")
	e.clock.Advance(time.Second)
	e.create(token, e.heat, "Phone")
	r := e.movie(token, e.arrival, "Tablet")
	e.errStatus(r, 429, "RESOURCE_EXHAUSTED")
	since := e.clock.Now().Add(-time.Second).UTC().Format("15:04")
	got := quota(t, r)
	if len(got) != 3 || got[0] != "Stream limit reached (2 of 2)." ||
		got[1] != member.Id+": Playing on Living Room TV since "+since+" UTC" || !strings.Contains(got[2], "Phone") {
		t.Fatalf("limit %q", got)
	}

	// The user's own limit comes before the server's.
	set := func(n int) {
		e.status(e.patch("/v1/users/"+member.Id+"?updateMask=maxConcurrentStreams", e.token,
			fmt.Sprintf(`{"maxConcurrentStreams":%d}`, n)), 200)
	}
	set(3)
	third := e.create(token, e.arrival, "Tablet").Session.Id
	e.errStatus(e.movie(token, e.arrival, "Laptop"), 429, "RESOURCE_EXHAUSTED")
	set(-1)
	fourth := e.create(token, e.arrival, "Laptop").Session.Id
	for _, id := range []string{third, fourth} {
		e.status(e.post("/v1/playbackSessions/"+id+":terminate", token, `{}`), 200)
	}
	set(0)

	// Ending the oldest instead: the one least recently heard from.
	e.settings("playback.terminateOldestOnLimit", `{"playback":{"terminateOldestOnLimit":true}}`)
	e.clock.Advance(time.Second)
	e.status(e.segment(e.arrival, first.Token), 200)
	phone := e.list(token, "?filter=deviceId%20%3D%20Phone")[0]
	tablet := e.create(token, e.arrival, "Tablet").Session.Id
	e.finished(phone, fractalv1.PlaybackSession_TERMINATED, fractalv1.PlaybackSession_CONCURRENT_STREAM_LIMIT)
	if got := e.list(token, ""); !slices.Equal(got, sorted(first.Session.Id, tablet)) {
		t.Fatalf("playing %v", got)
	}

	// The server's total.
	e.settings("playback.maxConcurrentStreamsTotal,playback.terminateOldestOnLimit",
		`{"playback":{"maxConcurrentStreamsTotal":2,"terminateOldestOnLimit":false}}`)
	r = e.movie(e.token, e.arrival, "Office")
	e.errStatus(r, 429, "RESOURCE_EXHAUSTED")
	if got := quota(t, r); got[0] != "Server stream limit reached (2 of 2)." || strings.Contains(strings.Join(got, " "), "Tablet") {
		t.Fatalf("total %q", got)
	}
	e.settings("playback.terminateOldestOnLimit", `{"playback":{"terminateOldestOnLimit":true}}`)
	e.create(e.token, e.arrival, "Office")
	e.finished(first.Session.Id, fractalv1.PlaybackSession_TERMINATED, fractalv1.PlaybackSession_CONCURRENT_STREAM_LIMIT)
}

func TestPlaybackTimers(t *testing.T) {
	e := newPlayEnv(t)
	playing := e.create(e.token, e.arrival, "TV")
	paused := e.create(e.token, e.heat, "Phone")
	e.status(e.segment(e.arrival, playing.Token), 200)
	e.status(e.patch("/v1/playbackSessions/"+paused.Session.Id+"?updateMask=state", e.token, `{"state":"PAUSED"}`), 200)
	state := func(id string) fractalv1.PlaybackSession_State { return e.session(id).State }

	e.clock.Advance(61 * time.Second)
	e.sweep()
	if a, b := state(playing.Session.Id), state(paused.Session.Id); a != fractalv1.PlaybackSession_IDLE || b != fractalv1.PlaybackSession_PAUSED {
		t.Fatalf("after a minute: %v, %v", a, b)
	}
	e.status(e.segment(e.arrival, playing.Token), 200)
	e.status(e.segment(e.heat, paused.Token), 200)
	if a, b := state(playing.Session.Id), state(paused.Session.Id); a != fractalv1.PlaybackSession_PLAYING || b != fractalv1.PlaybackSession_PAUSED {
		t.Fatalf("fetching again: %v, %v", a, b)
	}

	e.clock.Advance(5 * time.Minute)
	e.sweep()
	e.token = e.signInOK().AccessToken
	e.finished(playing.Session.Id, fractalv1.PlaybackSession_ENDED, fractalv1.PlaybackSession_IDLE_TIMEOUT)
	e.finished(paused.Session.Id, fractalv1.PlaybackSession_ENDED, fractalv1.PlaybackSession_IDLE_TIMEOUT)
	e.refused(e.segment(e.arrival, playing.Token), 401)

	long := e.create(e.token, e.arrival, "TV").Session.Id
	e.settings("playback.sessionEndTimeout", `{"playback":{"sessionEndTimeout":"86400s"}}`)
	e.clock.Advance(8 * time.Hour)
	e.sweep()
	e.token = e.signInOK().AccessToken
	e.finished(long, fractalv1.PlaybackSession_EXPIRED, fractalv1.PlaybackSession_TOKEN_EXPIRED)

	// A day after they finish they are gone.
	e.clock.Advance(25 * time.Hour)
	e.sweep()
	e.token = e.signInOK().AccessToken
	if n := e.count("SELECT count(*) FROM playback_sessions"); n != 0 {
		t.Fatalf("%d sessions kept", n)
	}
}

func TestPlaybackEndsWithAccess(t *testing.T) {
	e := newPlayEnv(t)
	member, token := e.person("mia", "MEMBER")
	start := func(item string) *fractalv1.CreatePlaybackSessionResponse {
		t.Helper()
		got := e.create(token, item, "Phone")
		e.status(e.segment(item, got.Token), 200)
		return got
	}
	ended := func(p *fractalv1.CreatePlaybackSessionResponse, item string, reason fractalv1.PlaybackSession_TerminationReason) {
		t.Helper()
		e.finished(p.Session.Id, fractalv1.PlaybackSession_TERMINATED, reason)
		e.refused(e.segment(item, p.Token), 401)
	}
	update := func(mask, body string) {
		t.Helper()
		e.status(e.patch("/v1/users/"+member.Id+"?updateMask="+mask, e.token, body), 200)
		token = e.signInAs("mia").AccessToken
	}

	out := start(e.arrival)
	e.status(e.post("/v1/auth:signOut", token, ""), 200)
	ended(out, e.arrival, fractalv1.PlaybackSession_SIGNED_OUT)
	token = e.signInAs("mia").AccessToken

	narrowed := start(e.arrival)
	kept := decode(e.authEnv, e.post("/v1/episodes/"+e.pilot+":createPlaybackSession", token, `{}`),
		&fractalv1.CreatePlaybackSessionResponse{})
	update("libraryIds", `{"libraryIds":["shows"]}`)
	ended(narrowed, e.arrival, fractalv1.PlaybackSession_PERMISSION_REVOKED)
	e.status(e.segment(e.pilot, kept.Token), 200)
	update("libraryIds", `{"libraryIds":[]}`)

	banned := start(e.arrival)
	update("permissionOverrides", `{"permissionOverrides":["-LIBRARY_READ"]}`)
	ended(banned, e.arrival, fractalv1.PlaybackSession_PERMISSION_REVOKED)
	update("permissionOverrides", `{"permissionOverrides":[]}`)

	deleted := start(e.heat)
	e.status(e.do("DELETE", "/v1/movies/"+e.heat, e.token, "", ""), 200)
	ended(deleted, e.heat, fractalv1.PlaybackSession_ITEM_DELETED)
	if s := e.session(deleted.Session.Id); s.ItemSummary.GetTitle() != "Heat" {
		t.Fatalf("summary of a deleted item %v", s.ItemSummary)
	}

	stopped := start(e.arrival)
	if err := e.playback.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	ended(stopped, e.arrival, fractalv1.PlaybackSession_SERVER_SHUTDOWN)
}
