package api

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The method index of spec §12, and who may call each method.

type access int

const (
	public     access = iota // no credential
	anyUser                  // any user-plane credential
	needs                    // a user-plane credential with perm
	selfOr                   // {user} themselves, or SERVER_MANAGE
	selfOnly                 // {user} themselves
	watch                    // LIBRARY_READ, and SERVER_MANAGE too for another's
	workerOnly               // the worker named in the path
	leased                   // a worker token; the lease decides the rest
	drain                    // SERVER_MANAGE, or the worker itself
	delivered                // LIBRARY_READ, or the item's delivery token
	socket                   // any user-plane credential, or a ticket
	picture                  // nothing, while anonymous images are allowed
	ownExport                // SERVER_MANAGE, or the user whose data it is
)

const (
	mayRead   = fractalv1.Permission_LIBRARY_READ
	mayQueue  = fractalv1.Permission_TRANSCODE_MANAGE
	mayDelete = fractalv1.Permission_MEDIA_DELETE
	mayEdit   = fractalv1.Permission_METADATA_EDIT
	mayManage = fractalv1.Permission_SERVER_MANAGE
)

type apiMethod struct {
	n      int // the number in the index
	route  string
	access access
	perm   fractalv1.Permission // for needs
}

const (
	moviePath   = "/v1/movies/{movie}"
	episodePath = "/v1/episodes/{episode}"
	showPath    = "/v1/tvShows/{tvShow}"
	seasonPath  = showPath + "/seasons/{season}"
	longEpisode = seasonPath + "/episodes/{episode}"
	userPath    = "/v1/users/{user}"
	watchPath   = userPath + "/watchStates"
	jobPath     = "/v1/transcodeJobs/{transcodeJob}"
	taskPath    = "/v1/transcodeJobs/{job}/tasks/{task}"
	leasePath_  = "/v1/workers/{worker}/leases/{lease}"
)

// crud is the five standard methods of a collection, numbered from n in the
// order Create, Get, List, Update, Delete.
func crud(n int, collection, id string, a access, reading, writing fractalv1.Permission) []apiMethod {
	one := collection + "/{" + id + "}"
	return []apiMethod{
		{n, "POST " + collection, a, writing},
		{n + 1, "GET " + one, a, reading},
		{n + 2, "GET " + collection, a, reading},
		{n + 3, "PATCH " + one, a, writing},
		{n + 4, "DELETE " + one, a, writing},
	}
}

func methodIndex() []apiMethod {
	all := []apiMethod{
		// Identity.
		{1, "GET /v1/serverInfo", public, 0},
		{2, "POST /v1/auth:setup", public, 0},
		{3, "POST /v1/auth:signIn", public, 0},
		{4, "POST /v1/auth:refresh", public, 0},
		{5, "POST /v1/auth:signOut", anyUser, 0},
		{6, "POST /v1/auth:signOutAll", anyUser, 0},
		{7, "POST /v1/users", needs, mayManage},
		{8, "GET " + userPath, selfOr, 0},
		{9, "GET /v1/users/me", anyUser, 0},
		{10, "GET /v1/users", needs, mayManage},
		{11, "PATCH " + userPath, selfOr, 0},
		{12, "DELETE " + userPath, needs, mayManage},
		{13, "POST " + userPath + ":changePassword", selfOr, 0},
		{14, "POST " + userPath + ":setAvatar", selfOr, 0},
		{15, "GET " + userPath + "/sessions", selfOr, 0},
		{16, "GET " + userPath + "/sessions/{session}", selfOr, 0},
		{17, "DELETE " + userPath + "/sessions/{session}", selfOr, 0},
		{18, "POST " + userPath + "/apiKeys", selfOnly, 0},
		{19, "GET " + userPath + "/apiKeys", selfOr, 0},
		{20, "GET " + userPath + "/apiKeys/{apiKey}", selfOr, 0},
		{21, "DELETE " + userPath + "/apiKeys/{apiKey}", selfOr, 0},

		// Configuration, portability and health.
		{22, "GET /v1/settings", needs, mayManage},
		{23, "PATCH /v1/settings", needs, mayManage},
		{24, "GET /v1/transcodeCapabilities", needs, mayQueue},
		{25, "GET /v1/health", needs, mayManage},
		// 26 and 27, the probes, are not under /v1.
		{33, "POST /v1/libraries/{library}:scan", needs, mayManage},
		{44, "GET /v1/filesystem:browse", needs, mayManage},
		{45, "GET /v1/filesystem:complete", needs, mayManage},
		{46, "GET /v1/filesystem:validate", needs, mayManage},
		{47, "GET /v1/filesystem:listRoots", needs, mayManage},
		{48, "GET /v1/imageCache", needs, mayManage},
		{49, "POST /v1/imageCache:warm", needs, mayManage},
		{50, "POST /v1/imageCache:purge", needs, mayManage},
		{51, "POST /v1/exports", needs, mayManage},
		{52, "GET /v1/exports/{export}", ownExport, 0},
		{53, "GET /v1/exports", needs, mayManage},
		{54, "DELETE /v1/exports/{export}", needs, mayManage},
		{55, "POST " + userPath + ":exportData", selfOr, 0},
		{56, "POST /v1/imports", needs, mayManage},
		{57, "GET /v1/imports/{import}", needs, mayManage},
		{58, "GET /v1/imports", needs, mayManage},
		{211, "GET /v1/softwareUpdate", needs, mayManage},
		{212, "POST /v1/softwareUpdate:check", needs, mayManage},
		{213, "POST /v1/softwareUpdate:install", needs, mayManage},

		// Search and catalog.
		{59, "GET /v1:search", needs, mayRead},
		{60, "GET /v1:searchSuggest", needs, mayRead},
		{61, "GET " + moviePath, needs, mayRead},
		{62, "GET /v1/movies", needs, mayRead},
		{63, "GET /v1/movies:batchGet", needs, mayRead},
		{64, "PATCH " + moviePath, needs, mayEdit},
		{65, "DELETE " + moviePath, needs, mayDelete},
		{66, "POST " + moviePath + ":refreshMetadata", needs, mayEdit},
		{67, "POST " + moviePath + ":setImage", needs, mayEdit},
		{68, "POST " + moviePath + ":deleteRenditions", needs, mayDelete},
		{69, "GET " + showPath, needs, mayRead},
		{70, "GET /v1/tvShows", needs, mayRead},
		{71, "PATCH " + showPath, needs, mayEdit},
		{72, "DELETE " + showPath, needs, mayDelete},
		{73, "POST " + showPath + ":refreshMetadata", needs, mayEdit},
		{74, "POST " + showPath + ":setImage", needs, mayEdit},
		{75, "GET " + seasonPath, needs, mayRead},
		{76, "GET " + showPath + "/seasons", needs, mayRead},
		{77, "PATCH " + seasonPath, needs, mayEdit},
		{78, "POST " + seasonPath + ":setImage", needs, mayEdit},
		{79, "GET " + longEpisode, needs, mayRead},
		{80, "GET " + episodePath, needs, mayRead},
		{81, "GET " + seasonPath + "/episodes", needs, mayRead},
		{82, "PATCH " + longEpisode, needs, mayEdit},
		{83, "DELETE " + longEpisode, needs, mayDelete},
		{84, "POST " + longEpisode + ":setImage", needs, mayEdit},
		{85, "POST " + episodePath + ":deleteRenditions", needs, mayDelete},
		{86, "GET /v1/people/{person}", needs, mayRead},
		{87, "GET /v1/people", needs, mayRead},
		{88, "PATCH /v1/people/{person}", needs, mayEdit},
		{89, "GET /v1/people/{person}/credits", needs, mayRead},

		// Watch state and playback sessions.
		{90, "GET " + watchPath + "/{item}", watch, 0},
		{91, "GET " + watchPath, watch, 0},
		{92, "PATCH " + watchPath + "/{item}", watch, 0},
		{93, "POST " + watchPath + ":batchUpdate", watch, 0},
		{94, "DELETE " + watchPath + "/{item}", watch, 0},
		{95, "POST " + watchPath + "/{item}:markPlayed", watch, 0},
		{96, "POST " + watchPath + "/{item}:markUnplayed", watch, 0},
		{97, "POST " + watchPath + ":markPlayed", watch, 0},
		{98, "POST " + watchPath + ":markUnplayed", watch, 0},
		{99, "GET " + userPath + "/continueWatching", watch, 0},
		{100, "POST " + moviePath + ":createPlaybackSession", needs, mayRead},
		{101, "POST " + episodePath + ":createPlaybackSession", needs, mayRead},
		{102, "GET /v1/playbackSessions/{playbackSession}", anyUser, 0},
		{103, "GET /v1/playbackSessions", anyUser, 0},
		{104, "PATCH /v1/playbackSessions/{playbackSession}", anyUser, 0},
		{105, "POST /v1/playbackSessions/{playbackSession}:terminate", anyUser, 0},

		{148, "POST " + seasonPath + ":detectMarkers", needs, mayQueue},

		// Transcoding.
		{149, "POST /v1/transcodeJobs", needs, mayQueue},
		{150, "POST /v1/transcodeJobs:batchCreate", needs, mayQueue},
		{151, "GET " + jobPath, needs, mayQueue},
		{152, "GET /v1/transcodeJobs", needs, mayQueue},
		{153, "PATCH " + jobPath, needs, mayQueue},
		{154, "DELETE " + jobPath, needs, mayQueue},
		{155, "POST " + jobPath + ":cancel", needs, mayQueue},
		{156, "POST " + jobPath + ":retry", needs, mayQueue},
		{157, "POST /v1/transcodeJobs:purge", needs, mayQueue},
		{158, "GET " + taskPath, needs, mayQueue},
		{159, "GET /v1/transcodeJobs/{job}/tasks", needs, mayQueue},
		{160, "POST " + taskPath + ":cancel", needs, mayQueue},
		{161, "POST " + taskPath + ":retry", needs, mayQueue},
		{162, "POST " + moviePath + ":transcode", needs, mayQueue},
		{162, "POST /v1/movies:transcode", needs, mayQueue},
		{163, "POST " + showPath + ":transcode", needs, mayQueue},
		{163, "POST " + seasonPath + ":transcode", needs, mayQueue},
		{163, "POST " + episodePath + ":transcode", needs, mayQueue},
		{163, "POST " + episodePath + ":transcribe", needs, mayQueue},
		{163, "POST " + moviePath + ":transcribe", needs, mayQueue},

		// Workers.
		{169, "POST /v1/workerPools/{workerPool}:rotateEnrollmentToken", needs, mayManage},
		{175, "POST /v1/workers/{worker}:rotateRegistrationToken", needs, mayManage},
		{176, "POST /v1/workers/{worker}:drain", drain, 0},
		{177, "POST /v1/workers/{worker}:resume", needs, mayManage},
		{178, "GET /v1/workers/{worker}/leases", needs, mayManage},
		{179, "POST /v1/workers:register", public, 0},
		{180, "POST /v1/workers/{worker}:heartbeat", workerOnly, 0},
		{181, "POST /v1/workers/{worker}:leaseTask", workerOnly, 0},
		{182, "POST " + leasePath_ + ":extend", workerOnly, 0},
		{183, "POST " + leasePath_ + ":complete", workerOnly, 0},
		{183, "POST " + leasePath_ + ":fail", workerOnly, 0},
		{183, "POST " + leasePath_ + ":release", workerOnly, 0},
		{184, "POST /v1/workers/{worker}:deregister", workerOnly, 0},

		// Delivery and events.
		{199, "GET /v1/images/{image}", picture, 0},
		{200, "GET /v1/exports/{export}/content", ownExport, 0},
		{201, "GET " + taskPath + "/log", needs, mayQueue},
		{202, "GET " + taskPath + "/input", leased, 0},
		{203, "POST " + taskPath + "/output/{path=**}", leased, 0},
		{204, "POST " + taskPath + "/output:finalize", leased, 0},
		{205, "POST /v1/events:createTicket", anyUser, 0},
		{206, "GET /v1/events:subscribe", socket, 0},

		// Operations.
		{207, "GET /v1/operations/{operation}", anyUser, 0},
		{208, "GET /v1/operations", anyUser, 0},
		{209, "POST /v1/operations/{operation}:cancel", anyUser, 0},
		{210, "DELETE /v1/operations/{operation}", anyUser, 0},
	}
	all = append(all, crud(28, "/v1/libraries", "library", needs, mayRead, mayManage)...)
	all = append(all, crud(34, "/v1/storageLocations", "storageLocation", needs, mayManage, mayManage)...)
	all = append(all, crud(39, "/v1/transcodeProfiles", "transcodeProfile", needs, mayQueue, mayManage)...)
	all = append(all, crud(164, "/v1/workerPools", "workerPool", needs, mayManage, mayManage)...)
	all = append(all, crud(170, "/v1/workers", "worker", needs, mayManage, mayManage)...)

	// Derived media and delivery are the same for a film and an episode.
	for _, kind := range []struct {
		prefix             string
		derived, delivered int
	}{{moviePath, 106, 185}, {episodePath, 127, 192}} {
		p, track, marker := kind.prefix, kind.prefix+"/subtitles/{subtitle}", kind.prefix+"/markers/{marker}"
		for i, m := range []apiMethod{
			{route: "POST " + p + "/subtitles", access: needs, perm: mayEdit},
			{route: "GET " + track, access: needs, perm: mayRead},
			{route: "GET " + p + "/subtitles", access: needs, perm: mayRead},
			{route: "PATCH " + track, access: needs, perm: mayEdit},
			{route: "DELETE " + track, access: needs, perm: mayEdit},
			{route: "POST " + track + ":autoAlign", access: needs, perm: mayEdit},
			{route: "POST " + track + ":resetTiming", access: needs, perm: mayEdit},
			{route: "POST " + p + ":extractEmbeddedSubtitles", access: needs, perm: mayEdit},
			{route: "POST " + p + ":generateSubtitles", access: needs, perm: mayEdit},
			{route: "POST " + p + ":alignSubtitles", access: needs, perm: mayEdit},
			{route: "GET " + p + "/transcript", access: needs, perm: mayRead},
			{route: "DELETE " + p + "/transcript", access: needs, perm: mayDelete},
			{route: "POST " + p + "/markers", access: needs, perm: mayEdit},
			{route: "GET " + marker, access: needs, perm: mayRead},
			{route: "GET " + p + "/markers", access: needs, perm: mayRead},
			{route: "PATCH " + marker, access: needs, perm: mayEdit},
			{route: "DELETE " + marker, access: needs, perm: mayEdit},
			{route: "POST " + p + ":detectMarkers", access: needs, perm: mayQueue},
			{route: "GET " + p + "/trickplay", access: needs, perm: mayRead},
			{route: "POST " + p + ":generateTrickplay", access: needs, perm: mayQueue},
			{route: "DELETE " + p + "/trickplay", access: needs, perm: mayDelete},
		} {
			m.n = kind.derived + i
			all = append(all, m)
		}
		for i, route := range []string{
			p + "/dash/manifest.mpd",
			p + "/dash/{path=**}",
			p + "/dash/subtitles/{subtitle}.vtt",
			track + "/content",
			p + "/transcript/content",
			p + "/trickplay/{width}/index.json",
			p + "/trickplay/{width}/sheet-{index}.jpg",
		} {
			all = append(all, apiMethod{n: kind.delivered + i, route: "GET " + route, access: delivered})
		}
	}
	return all
}

// aliases are routes beside those of the index, and the method each is a form
// of.
var aliases = map[string]int{
	"POST " + longEpisode + ":createPlaybackSession":               101,
	"POST " + longEpisode + ":deleteRenditions":                    85,
	"POST " + longEpisode + ":transcode":                           163,
	"POST " + longEpisode + ":transcribe":                          163,
	"GET " + moviePath + "/trickplay/{width}/sheet-{index}.webp":   191,
	"GET " + episodePath + "/trickplay/{width}/sheet-{index}.webp": 198,
}

// indexEnv is a server with something of everything a credential can be.
type indexEnv struct {
	*jobEnv
	movie, other, episode, show string
	target                      string // a user nobody signs in as here
	workerID, workerToken       string
	otherWorkerToken            string
	delivery                    map[string]string // item to its delivery token
	users                       map[string]signedIn
}

type signedIn struct{ id, access, refresh string }

func newIndexEnv(t *testing.T) *indexEnv {
	t.Helper()
	e := &indexEnv{jobEnv: newJobEnv(t), delivery: map[string]string{}, users: map[string]signedIn{}}
	films := e.library("films", "MOVIES", "Arrival (2016).mkv", "Heat (1995).mkv")
	e.movie, e.other = films["Arrival (2016).mkv"], films["Heat (1995).mkv"]
	e.episode = e.library("shows", "TV_SHOWS", "Severance/Season 01/Severance S01E01.mkv")["Severance S01E01.mkv"]
	e.show = decode(e.authEnv, e.get("/v1/episodes/"+e.episode, e.token), &fractalv1.Episode{}).TvShowId

	for _, item := range []struct{ collection, id string }{{"movies", e.movie}, {"episodes", e.episode}, {"movies", e.other}} {
		s := decode(e.authEnv, e.post("/v1/"+item.collection+"/"+item.id+":createPlaybackSession", e.token,
			fmt.Sprintf(`{"deviceName":"tv","deviceId":%q}`, item.id)), &fractalv1.CreatePlaybackSessionResponse{})
		_, token, ok := strings.Cut(s.ManifestUrl, "token=")
		if !ok {
			t.Fatalf("no token in %q", s.ManifestUrl)
		}
		e.delivery[item.id] = token
	}

	var ids []string
	for _, id := range []string{"one", "two"} {
		body := fmt.Sprintf(`{"token":%q,"maxConcurrentTasks":1}`, e.persistent(e.token, id))
		r := decode(e.authEnv, e.post("/v1/workers:register", "", body), &fractalv1.RegisterWorkerResponse{})
		ids = append(ids, r.Worker.Id, r.WorkerToken)
	}
	e.workerID, e.workerToken, e.otherWorkerToken = ids[0], ids[1], ids[3]

	e.target = e.createUser(e.token, "target", "GUEST").Id
	return e
}

// with signs in a user who has exactly perms.
func (e *indexEnv) with(perms ...fractalv1.Permission) signedIn {
	e.t.Helper()
	name := "u"
	var overrides []string
	for _, p := range []fractalv1.Permission{mayRead, mayQueue, mayDelete, mayEdit, mayManage} {
		sign := "-"
		if slices.Contains(perms, p) {
			sign, name = "+", name+fmt.Sprint(int(p))
		}
		overrides = append(overrides, sign+p.String())
	}
	if u, ok := e.users[name]; ok {
		return u
	}
	list, err := json.Marshal(overrides)
	if err != nil {
		e.t.Fatal(err)
	}
	body := fmt.Sprintf(`{"username":%q,"password":%q,"role":"MEMBER","permissionOverrides":%s}`, name, password, list)
	created := decode(e.authEnv, e.post("/v1/users", e.token, body), &fractalv1.User{})
	got := slices.Clone(created.Permissions)
	slices.Sort(got)
	want := slices.Clone(perms)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Fatalf("user %s has %v, want %v", name, got, want)
	}
	s := e.signInAs(name)
	u := signedIn{id: created.Id, access: s.AccessToken, refresh: s.RefreshToken}
	e.users[name] = u
	return u
}

func allBut(p fractalv1.Permission) []fractalv1.Permission {
	return slices.DeleteFunc([]fractalv1.Permission{mayRead, mayQueue, mayDelete, mayEdit, mayManage},
		func(q fractalv1.Permission) bool { return q == p })
}

// path fills in a pattern. A path naming an episode or a film names one there is.
func (e *indexEnv) path(pattern, user string) string {
	values := strings.NewReplacer(
		"{movie}", e.movie, "{episode}", e.episode, "{tvShow}", e.show, "{season}", "1", "{user}", user,
		"{worker}", e.workerID, "{path=**}", "video/seg-00001.m4s", "{width}", "320", "{index}", "0",
	)
	p := values.Replace(pattern)
	for {
		open := strings.IndexByte(p, '{')
		if open < 0 {
			return p
		}
		end := strings.IndexByte(p, '}')
		p = p[:open] + "x1" + p[end+1:]
	}
}

// call makes a request of a method. A handler refuses a parameter it does not
// define before doing anything, so that probe stops an accepted caller there.
func (e *indexEnv) call(m apiMethod, user, token string, probe bool) int {
	e.t.Helper()
	verb, pattern, _ := strings.Cut(m.route, " ")
	path := e.path(pattern, user)
	// The event socket reads its parameters before it knows its caller, and
	// does nothing for one that does not ask to upgrade.
	probe = probe && m.access != socket
	body, query := "", ""
	switch {
	case probe:
		query = "?bogus=1"
	case verb == "PATCH" && pattern == userPath:
		body, query = `{"displayName":"x"}`, "?updateMask=displayName"
	case verb != "GET" && verb != "DELETE":
		body = "{}"
	}
	return e.do(verb, path+query, token, body, "").Code
}

func refusedStatus(code int) bool { return code == 401 || code == 403 || code == 405 }

func TestEveryMethodIsServed(t *testing.T) {
	e := newIndexEnv(t)
	index := methodIndex()

	numbers := map[int]bool{26: true, 27: true}
	listed := map[string]bool{}
	for _, m := range index {
		numbers[m.n] = true
		if listed[m.route] && m.n != 9 {
			t.Errorf("%s is listed twice", m.route)
		}
		listed[m.route] = true
		verb, pattern, _ := strings.Cut(m.route, " ")
		found, _, _, _ := e.rt.find(verb, e.path(pattern, "me"))
		switch {
		case found == nil:
			t.Errorf("#%d %s is not served", m.n, m.route)
		// GET /v1/users/me is GetUser's route.
		case m.n != 9 && found.method+" "+found.pattern != m.route:
			t.Errorf("#%d %s is served by %s %s", m.n, m.route, found.method, found.pattern)
		}
	}
	for n := 1; n <= 213; n++ {
		if !numbers[n] {
			t.Errorf("method #%d is missing from the table", n)
		}
	}
	for _, r := range e.rt.routes {
		route := r.method + " " + r.pattern
		if _, alias := aliases[route]; !alias && !listed[route] {
			t.Errorf("%s is served but is not in the index", route)
		}
	}
	for route := range aliases {
		verb, pattern, _ := strings.Cut(route, " ")
		if found, _, _, _ := e.rt.find(verb, e.path(pattern, "me")); found == nil || found.pattern != pattern {
			t.Errorf("alias %s is not served", route)
		}
	}
	for _, probe := range []string{"/healthz", "/readyz"} {
		if w := e.get(probe, ""); w.Code != 200 {
			t.Errorf("%s: %d", probe, w.Code)
		}
	}
}

// TestEveryMethodChecksItsCaller calls every method with every kind of
// credential.
func TestEveryMethodChecksItsCaller(t *testing.T) {
	e := newIndexEnv(t)
	owner := e.signInOK()
	bare := e.with()

	enrollment := decode(e.authEnv, e.post("/v1/workerPools?id=pool", e.token, `{"displayName":"Pool","maxWorkers":1}`),
		&fractalv1.WorkerPool{}).EnrollmentToken
	registration := e.persistent(e.token, "three")
	if enrollment == "" || registration == "" {
		t.Fatal("no enrollment or registration token")
	}
	// None of these is a credential for any method that needs one.
	unusable := map[string]string{
		"no credential": "", "junk": "junk", "a refresh token": bare.refresh,
		"an enrollment token": enrollment, "a registration token": registration,
	}

	methods := methodIndex()
	for route, n := range aliases {
		i := slices.IndexFunc(methods, func(m apiMethod) bool { return m.n == n })
		methods = append(methods, apiMethod{n: n, route: route, access: methods[i].access, perm: methods[i].perm})
	}
	for _, m := range methods {
		t.Run(fmt.Sprintf("%d %s", m.n, m.route), func(t *testing.T) {
			e.t = t
			refuse := func(who string, got, want int) {
				t.Helper()
				if got != want {
					t.Errorf("%s: %d, want %d", who, got, want)
				}
			}
			admit := func(who string, got int) {
				t.Helper()
				if refusedStatus(got) || got >= 500 && got != 503 {
					t.Errorf("%s: %d, want to be let in", who, got)
				}
			}
			if m.access == public {
				admit("no credential", e.call(m, "me", "", true))
				return
			}
			// {user} is someone else, unless a case says otherwise.
			if m.access != picture {
				for who, token := range unusable {
					refuse(who, e.call(m, e.target, token, true), 401)
				}
			}
			item := e.movie
			if strings.Contains(m.route, "{episode}") {
				item = e.episode
			}
			own := e.delivery[item]
			workerRefused := func() { refuse("a worker token", e.call(m, e.target, e.workerToken, true), 403) }
			deliveryRefused := func() { refuse("a delivery token", e.call(m, e.target, own, true), 403) }

			switch m.access {
			case anyUser, socket:
				workerRefused()
				deliveryRefused()
				admit("a user with no permissions", e.call(m, "me", bare.access, true))
			case needs:
				workerRefused()
				deliveryRefused()
				refuse("a user with no permissions", e.call(m, e.target, bare.access, true), 403)
				refuse("every other permission", e.call(m, e.target, e.with(allBut(m.perm)...).access, true), 403)
				admit("only "+m.perm.String(), e.call(m, e.target, e.with(m.perm).access, true))
			case selfOr:
				workerRefused()
				deliveryRefused()
				refuse("another user", e.call(m, e.target, bare.access, false), 403)
				refuse("every other permission", e.call(m, e.target, e.with(allBut(mayManage)...).access, false), 403)
				admit("oneself", e.call(m, "me", bare.access, false))
				admit("oneself by ID", e.call(m, bare.id, bare.access, false))
				admit("SERVER_MANAGE", e.call(m, e.target, e.with(mayManage).access, false))
			case selfOnly:
				workerRefused()
				deliveryRefused()
				refuse("the owner for another", e.call(m, e.target, owner.AccessToken, false), 403)
				admit("oneself", e.call(m, "me", bare.access, false))
			case watch:
				workerRefused()
				deliveryRefused()
				refuse("oneself without LIBRARY_READ", e.call(m, "me", e.with(allBut(mayRead)...).access, false), 403)
				admit("oneself", e.call(m, "me", e.with(mayRead).access, false))
				refuse("another user", e.call(m, e.target, e.with(allBut(mayManage)...).access, false), 403)
				refuse("another user without LIBRARY_READ", e.call(m, e.target, e.with(mayManage).access, false), 403)
				admit("another with SERVER_MANAGE", e.call(m, e.target, e.with(mayRead, mayManage).access, false))
			case workerOnly:
				refuse("the owner", e.call(m, "me", owner.AccessToken, true), 403)
				refuse("a delivery token", e.call(m, "me", own, true), 403)
				refuse("another worker", e.call(m, "me", e.otherWorkerToken, false), 403)
				admit("the worker", e.call(m, "me", e.workerToken, true))
			case leased:
				refuse("the owner", e.call(m, "me", owner.AccessToken, true), 403)
				refuse("a delivery token", e.call(m, "me", own, true), 403)
				admit("a worker", e.call(m, "me", e.workerToken, false))
			case drain:
				deliveryRefused()
				refuse("a user with no permissions", e.call(m, "me", bare.access, true), 403)
				refuse("every other permission", e.call(m, "me", e.with(allBut(mayManage)...).access, true), 403)
				refuse("another worker", e.call(m, "me", e.otherWorkerToken, true), 403)
				admit("the worker", e.call(m, "me", e.workerToken, true))
				admit("SERVER_MANAGE", e.call(m, "me", e.with(mayManage).access, true))
			case delivered:
				workerRefused()
				refuse("a user with no permissions", e.call(m, "me", bare.access, false), 403)
				refuse("every other permission", e.call(m, "me", e.with(allBut(mayRead)...).access, false), 403)
				admit("only LIBRARY_READ", e.call(m, "me", e.with(mayRead).access, false))
				admit("the item's delivery token", e.call(m, "me", own, false))
				_, pattern, _ := strings.Cut(m.route, " ")
				path := e.path(pattern, "me")
				admit("the token in the URL", e.get(path+"?token="+own, "").Code)
				refuse("another item's token", e.get(path+"?token="+e.delivery[e.other], "").Code, 403)
			case picture:
				admit("no credential", e.call(m, "me", "", false))
				e.anonymousImages(false)
				defer e.anonymousImages(true)
				for who, token := range unusable {
					refuse(who, e.call(m, "me", token, false), 401)
				}
				refuse("a worker token", e.call(m, "me", e.workerToken, false), 403)
				admit("a user with no permissions", e.call(m, "me", bare.access, false))
				admit("a delivery token", e.call(m, "me", own, false))
			case ownExport:
				workerRefused()
				deliveryRefused()
				their := e.with(mayRead)
				op := decode(e.authEnv, e.post("/v1/users/me:exportData", their.access, "{}"), &fractalv1.Operation{})
				e.wait(op.Id)
				done := e.operation(their.access, op.Id)
				var export fractalv1.Export
				if err := done.GetResponse().UnmarshalTo(&export); err != nil {
					t.Fatal(err, done)
				}
				path := strings.Replace(strings.TrimPrefix(m.route, "GET "), "{export}", export.Id, 1)
				refuse("another user", e.get(path, bare.access).Code, 403)
				refuse("every other permission", e.get(path, e.with(allBut(mayManage)...).access).Code, 403)
				admit("the user whose data it is", e.get(path, their.access).Code)
				admit("SERVER_MANAGE", e.get(path, e.with(mayManage).access).Code)
			}
		})
	}
}

func (e *indexEnv) anonymousImages(on bool) {
	e.t.Helper()
	w := e.do("PATCH", "/v1/settings?updateMask=imageCache.allowAnonymousImages", e.token,
		fmt.Sprintf(`{"imageCache":{"allowAnonymousImages":%t}}`, on), "")
	e.status(w, 200)
}

// The methods that answer in JSON hold to the conventions of spec §2.
func TestEveryMethodHoldsToTheConventions(t *testing.T) {
	e := newIndexEnv(t)
	owner := e.signInOK()
	ownerID := owner.User.Id

	// What is not JSON, or takes no parameters of its own.
	raw := map[int]bool{199: true, 200: true, 201: true, 202: true, 203: true, 206: true}
	lists := []int{10, 15, 19, 30, 36, 41, 53, 58, 62, 70, 76, 81, 87, 89, 91, 99, 103, 108, 129, 120, 141, 152, 159, 166, 172, 178, 208}
	found := 0
	for _, m := range methodIndex() {
		if m.access == delivered || raw[m.n] {
			continue
		}
		verb, pattern, _ := strings.Cut(m.route, " ")
		path := e.path(pattern, ownerID)
		token := owner.AccessToken
		if m.access == workerOnly || m.access == leased {
			token = e.workerToken
		}
		// §2.1: a parameter the method does not define is refused.
		if w := e.do(verb, path+"?bogus=1", token, "", ""); w.Code != 400 {
			t.Errorf("#%d %s?bogus=1: %d %s", m.n, m.route, w.Code, w.body())
		}
		// §2.1: so is a field the body does not define.
		if verb == "POST" || verb == "PATCH" {
			if w := e.do(verb, path, token, `{"bogus":1}`, ""); w.Code != 400 && m.n != 106 && m.n != 127 {
				t.Errorf("#%d %s with an unknown field: %d %s", m.n, m.route, w.Code, w.body())
			}
		}
		if !slices.Contains(lists, m.n) {
			continue
		}
		found++
		// The tasks of every job and the leases of every worker (§2.8).
		if m.n == 159 {
			path = strings.Replace(path, "x1", "-", 1)
		}
		if m.n == 178 {
			path = strings.Replace(path, e.workerID, "-", 1)
		}
		// Nobody is here to have credits without a metadata lookup.
		want := 200
		if m.n == 89 {
			want = 404
		}
		// §2.5 to §2.7.
		for _, query := range []string{"?pageSize=-1", "?pageToken=junk"} {
			if w := e.do(verb, path+query, token, "", ""); w.Code != 400 {
				t.Errorf("#%d %s%s: %d %s", m.n, m.route, query, w.Code, w.body())
			}
		}
		if w := e.do(verb, path+"?pageSize=100000", token, "", ""); w.Code != want {
			t.Errorf("#%d %s?pageSize=100000: %d %s", m.n, m.route, w.Code, w.body())
		}
		for _, query := range []string{"?filter=bogus%3D1", "?orderBy=bogus"} {
			if w := e.do(verb, path+query, token, "", ""); w.Code != 400 {
				t.Errorf("#%d %s%s: %d %s", m.n, m.route, query, w.Code, w.body())
			}
		}
	}
	if found != len(lists) {
		t.Errorf("checked %d lists of %d", found, len(lists))
	}
}
