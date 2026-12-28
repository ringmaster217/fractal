package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func (e *authEnv) patch(path, token, body string) response {
	return e.do("PATCH", path, token, body, "")
}

func (e *authEnv) del(path, token string) response { return e.do("DELETE", path, token, "", "") }

// errField checks an INVALID_ARGUMENT error that names field.
func (e *authEnv) errField(r response, field string) {
	e.t.Helper()
	e.errStatus(r, 400, "INVALID_ARGUMENT")
	var body struct {
		Error struct {
			Details []struct {
				FieldViolations []struct{ Field string }
			}
		}
	}
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		e.t.Fatal(err)
	}
	for _, d := range body.Error.Details {
		for _, v := range d.FieldViolations {
			if v.Field == field {
				return
			}
		}
	}
	e.t.Fatalf("error does not name field %q: %s", field, r.body())
}

func decode[T proto.Message](e *authEnv, r response, msg T) T {
	e.t.Helper()
	e.status(r, 200)
	if err := protojson.Unmarshal(r.Body.Bytes(), msg); err != nil {
		e.t.Fatalf("decoding %s: %v", r.body(), err)
	}
	return msg
}

// createUser makes a user as the caller and returns them.
func (e *authEnv) createUser(token, username, role string) *fractalv1.User {
	e.t.Helper()
	body := fmt.Sprintf(`{"username":%q,"password":%q,"role":%q}`, username, password, role)
	return decode(e, e.post("/v1/users", token, body), &fractalv1.User{})
}

// signInAs signs a user made by createUser in.
func (e *authEnv) signInAs(username string) *fractalv1.SignInResponse {
	e.t.Helper()
	return e.signInResponse(e.signIn(username, password))
}

func (e *authEnv) getUser(path, token string) *fractalv1.User {
	e.t.Helper()
	return decode(e, e.get(path, token), &fractalv1.User{})
}

func (e *authEnv) createKey(token, body string) *fractalv1.ApiKey {
	e.t.Helper()
	return decode(e, e.post("/v1/users/me/apiKeys", token, body), &fractalv1.ApiKey{})
}

// world is an owner, an administrator and a member, each signed in.
type world struct {
	owner, admin, member  *fractalv1.SignInResponse
	adminUser, memberUser *fractalv1.User
}

func (e *authEnv) world() world {
	e.t.Helper()
	var w world
	w.owner = e.setup()
	w.adminUser = e.createUser(w.owner.AccessToken, "ada", "ADMIN")
	w.memberUser = e.createUser(w.owner.AccessToken, "max", "MEMBER")
	w.admin, w.member = e.signInAs("ada"), e.signInAs("max")
	return w
}

func TestAPIKeyNarrowsOnDemotion(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	keyA := e.createKey(w.admin.AccessToken, `{"displayName":"A","permissions":["LIBRARY_READ","SERVER_MANAGE"]}`)
	keyB := e.createKey(w.admin.AccessToken, `{"displayName":"B"}`)
	keyC := e.createKey(w.admin.AccessToken, `{"displayName":"C","permissions":["LIBRARY_READ"]}`)

	for _, k := range []*fractalv1.ApiKey{keyA, keyB} {
		e.status(e.get("/v1/users", k.Secret), 200)
	}
	// A stored list is a limit: C is an administrator's key that cannot manage.
	e.errStatus(e.get("/v1/users", keyC.Secret), 403, "PERMISSION_DENIED")

	// Demote. The very next request is refused: no new key, no restart.
	demoted := decode(e, e.patch("/v1/users/"+w.adminUser.Id+"?updateMask=role", w.owner.AccessToken, `{"role":"MEMBER"}`), &fractalv1.User{})
	if demoted.Role != fractalv1.Role_MEMBER {
		t.Fatalf("role %v", demoted.Role)
	}
	for _, k := range []*fractalv1.ApiKey{keyA, keyB} {
		e.errStatus(e.get("/v1/users", k.Secret), 403, "PERMISSION_DENIED")
		e.status(e.get("/v1/users/me", k.Secret), 200)
	}
	// And promoting restores it: nothing was stored in the key.
	e.status(e.patch("/v1/users/"+w.adminUser.Id+"?updateMask=role", w.owner.AccessToken, `{"role":"ADMIN"}`), 200)
	for _, k := range []*fractalv1.ApiKey{keyA, keyB} {
		e.status(e.get("/v1/users", k.Secret), 200)
	}
}

// A key whose stored list names only permissions this version does not know
// stays restricted, to nothing; it does not fall back to its user's whole set.
func TestAPIKeyUnknownPermissionsGrantNothing(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	key := e.createKey(w.admin.AccessToken, `{"displayName":"old","permissions":["LIBRARY_READ"]}`)
	e.status(e.get("/v1/users", w.admin.AccessToken), 200)
	e.exec("UPDATE api_keys SET permissions = ? WHERE id = ?", `["SOME_RENAMED_PERMISSION"]`, key.Id)

	e.errStatus(e.get("/v1/users", key.Secret), 403, "PERMISSION_DENIED")
	e.status(e.get("/v1/users/me", key.Secret), 200)
	// It cannot mint a key that reaches further, with or without a list.
	e.errStatus(e.post("/v1/users/me/apiKeys", key.Secret, `{"displayName":"child"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/users/me/apiKeys", key.Secret, `{"displayName":"child","permissions":["SERVER_MANAGE"]}`), 403, "PERMISSION_DENIED")
	if n := e.count("SELECT COUNT(*) FROM api_keys WHERE display_name = 'child'"); n != 0 {
		t.Errorf("%d child keys", n)
	}
}

func TestSelfServiceLimit(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	key := e.createKey(w.member.AccessToken, `{"displayName":"phone"}`)
	before := e.getUser("/v1/users/"+w.memberUser.Id, w.owner.AccessToken)

	forbidden := map[string]string{
		"role":                 `{"role":"ADMIN"}`,
		"libraryIds":           `{"libraryIds":["lib1"]}`,
		"permissionOverrides":  `{"permissionOverrides":["+SERVER_MANAGE"]}`,
		"enabled":              `{"enabled":false}`,
		"username":             `{"username":"renamed"}`,
		"maxConcurrentStreams": `{"maxConcurrentStreams":-1}`,
		"displayName,role":     `{"displayName":"X","role":"ADMIN"}`,
	}
	for _, tok := range []string{w.member.AccessToken, key.Secret} {
		for mask, body := range forbidden {
			for _, who := range []string{"me", w.memberUser.Id} {
				r := e.patch("/v1/users/"+who+"?updateMask="+url.QueryEscape(mask), tok, body)
				e.errStatus(r, 403, "PERMISSION_DENIED")
			}
		}
		// Proto names are the same field.
		e.errStatus(e.patch("/v1/users/me?updateMask=max_concurrent_streams", tok, `{"maxConcurrentStreams":-1}`), 403, "PERMISSION_DENIED")
	}
	after := e.getUser("/v1/users/"+w.memberUser.Id, w.owner.AccessToken)
	if !proto.Equal(before, after) {
		t.Errorf("a refused update changed the user:\n%v\n%v", before, after)
	}

	got := decode(e, e.patch("/v1/users/me?updateMask=displayName,email,preferences.autoPlayNextEpisode", w.member.AccessToken,
		`{"displayName":"Max M","email":"max@example.com","preferences":{"autoPlayNextEpisode":true}}`), &fractalv1.User{})
	if got.DisplayName != "Max M" || got.Email != "max@example.com" || !got.Preferences.AutoPlayNextEpisode || got.Role != fractalv1.Role_MEMBER {
		t.Errorf("updated %v", got)
	}
	again := e.getUser("/v1/users/me", w.member.AccessToken)
	if again.DisplayName != "Max M" || again.Etag != got.Etag {
		t.Errorf("stored %v", again)
	}

	// Not self.
	e.errStatus(e.patch("/v1/users/"+w.adminUser.Id+"?updateMask=displayName", w.member.AccessToken, `{"displayName":"x"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.patch("/v1/users/u_nobody?updateMask=displayName", w.member.AccessToken, `{"displayName":"x"}`), 403, "PERMISSION_DENIED")

	// An administrator may.
	got = decode(e, e.patch("/v1/users/"+w.memberUser.Id+"?updateMask=role,libraryIds", w.admin.AccessToken,
		`{"role":"GUEST","libraryIds":["lib1","lib1","lib2"]}`), &fractalv1.User{})
	if got.Role != fractalv1.Role_GUEST || len(got.LibraryIds) != 2 {
		t.Errorf("updated %v", got)
	}
	// Their sessions and keys follow the new role at once.
	e.errStatus(e.get("/v1/users", w.member.AccessToken), 403, "PERMISSION_DENIED")
}

func TestOwnerProtections(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	ownerPath := "/v1/users/" + w.owner.User.Id
	before := e.getUser(ownerPath, w.owner.AccessToken)

	for _, tok := range []string{w.owner.AccessToken, w.admin.AccessToken} {
		for mask, body := range map[string]string{
			"role":                `{"role":"ADMIN"}`,
			"enabled":             `{"enabled":false}`,
			"libraryIds":          `{"libraryIds":["lib1"]}`,
			"permissionOverrides": `{"permissionOverrides":["-SERVER_MANAGE"]}`,
		} {
			e.errStatus(e.patch(ownerPath+"?updateMask="+mask, tok, body), 400, "FAILED_PRECONDITION")
		}
		e.errStatus(e.del(ownerPath, tok), 400, "FAILED_PRECONDITION")
	}
	e.errStatus(e.del("/v1/users/me", w.owner.AccessToken), 400, "FAILED_PRECONDITION")
	if after := e.getUser(ownerPath, w.owner.AccessToken); !proto.Equal(before, after) {
		t.Errorf("the owner changed:\n%v\n%v", before, after)
	}
	// The owner may change harmless fields, and keeps the role when it is sent back.
	e.status(e.patch(ownerPath+"?updateMask=displayName,role", w.owner.AccessToken, `{"displayName":"Boss","role":"OWNER"}`), 200)

	// OWNER cannot be given to anyone.
	e.errField(e.patch("/v1/users/"+w.memberUser.Id+"?updateMask=role", w.owner.AccessToken, `{"role":"OWNER"}`), "user.role")
	e.errField(e.post("/v1/users", w.owner.AccessToken, `{"username":"second","password":"correct horse","role":"OWNER"}`), "user.role")
	if n := e.count("SELECT COUNT(*) FROM users WHERE role = 1"); n != 1 {
		t.Errorf("%d owners", n)
	}

	// Only the owner changes the owner's password.
	e.errStatus(e.post(ownerPath+":changePassword", w.admin.AccessToken, `{"newPassword":"a new password"}`), 403, "PERMISSION_DENIED")
	e.signInOK() // still the old one
	e.status(e.post(ownerPath+":changePassword", w.owner.AccessToken,
		fmt.Sprintf(`{"currentPassword":%q,"newPassword":"a new password"}`, password)), 200)
	e.status(e.signIn("aaron", "a new password"), 200)
	// An administrator may still look at and end the owner's sessions.
	e.status(e.get(ownerPath+"/sessions", w.admin.AccessToken), 200)
}

func TestCreateUser(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	got := decode(e, e.post("/v1/users", w.admin.AccessToken, fmt.Sprintf(
		`{"username":"  Eve  ","password":%q,"displayName":"Eve E","email":"eve@example.com","enabled":false,"permissionOverrides":["+SERVER_MANAGE","+SERVER_MANAGE"]}`, password)), &fractalv1.User{})
	if got.Username != "Eve" || got.Role != fractalv1.Role_MEMBER || !got.Enabled || got.ActiveSessionCount != 0 ||
		got.Preferences.PlayedThresholdPercent != 90 || got.Preferences.ResumeThresholdPercent != 2 ||
		len(got.PermissionOverrides) != 1 || !strings.HasPrefix(got.Id, "u_") || got.Etag == "" {
		t.Errorf("created %v", got)
	}
	if strings.Contains(e.get("/v1/users/"+got.Id, w.admin.AccessToken).body(), "password\":") {
		t.Error("the response holds a password")
	}
	if n := e.count("SELECT COUNT(*) FROM users WHERE id = ? AND password_hash LIKE '$argon2id$%'", got.Id); n != 1 {
		t.Errorf("password not hashed")
	}
	// The new user signs in with what was chosen and holds the override.
	eve := e.signInAs("eve")
	e.status(e.get("/v1/users", eve.AccessToken), 200)

	e.errStatus(e.post("/v1/users", w.member.AccessToken, `{"username":"x","password":"correct horse"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/users", "", `{"username":"x","password":"correct horse"}`), 401, "UNAUTHENTICATED")
	for name, c := range map[string]struct{ body, field string }{
		"no username":    {`{"password":"correct horse"}`, "user.username"},
		"short password": {`{"username":"x","password":"short"}`, "user.password"},
		"no password":    {`{"username":"x"}`, "user.password"},
		"bad email":      {`{"username":"x","password":"correct horse","email":"nope"}`, "user.email"},
		"bad override":   {`{"username":"x","password":"correct horse","permissionOverrides":["SERVER_MANAGE"]}`, "user.permissionOverrides"},
		"bad library":    {`{"username":"x","password":"correct horse","libraryIds":["a b"]}`, "user.libraryIds"},
		"bad streams":    {`{"username":"x","password":"correct horse","maxConcurrentStreams":-2}`, "user.maxConcurrentStreams"},
		"bad preference": {`{"username":"x","password":"correct horse","preferences":{"playedThresholdPercent":101}}`, "user.preferences.playedThresholdPercent"},
		"long name":      {`{"username":"x","password":"correct horse","displayName":"` + strings.Repeat("n", 129) + `"}`, "user.displayName"},
	} {
		t.Run(name, func(t *testing.T) { e.errField(e.post("/v1/users", w.admin.AccessToken, c.body), c.field) })
	}
	e.errStatus(e.post("/v1/users", w.admin.AccessToken, `{"username":"x","password":"correct horse","extra":1}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post("/v1/users?foo=1", w.admin.AccessToken, `{"username":"x","password":"correct horse"}`), 400, "INVALID_ARGUMENT")
	if n := e.count("SELECT COUNT(*) FROM users WHERE username = 'x'"); n != 0 {
		t.Errorf("%d users made by failed requests", n)
	}
	// Usernames are unique whatever the case.
	e.errStatus(e.post("/v1/users", w.admin.AccessToken, `{"username":"EVE","password":"correct horse"}`), 409, "ALREADY_EXISTS")

	// A repeated requestId makes one user.
	const id = "6f1b7c3e-2f1a-4c55-9a43-0d6a3d1f7b10"
	body := `{"username":"frank","password":"correct horse"}`
	one := decode(e, e.post("/v1/users?requestId="+id, w.admin.AccessToken, body), &fractalv1.User{})
	two := decode(e, e.post("/v1/users?requestId="+id, w.admin.AccessToken, body), &fractalv1.User{})
	if one.Id != two.Id || e.count("SELECT COUNT(*) FROM users WHERE username = 'frank'") != 1 {
		t.Errorf("replay made another user: %v %v", one.Id, two.Id)
	}
	e.errField(e.post("/v1/users?requestId="+id, w.admin.AccessToken, `{"username":"gina","password":"correct horse"}`), "requestId")
}

func TestGetUser(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	byID := e.getUser("/v1/users/"+w.memberUser.Id, w.member.AccessToken)
	byMe := e.getUser("/v1/users/me", w.member.AccessToken)
	if !proto.Equal(byID, byMe) || byID.Username != "max" || byID.ActiveSessionCount != 1 {
		t.Errorf("%v %v", byID, byMe)
	}
	if got := e.getUser("/v1/users/"+w.memberUser.Id, w.admin.AccessToken); got.Id != w.memberUser.Id {
		t.Errorf("admin read %v", got)
	}
	// Whether the user exists is not revealed to someone who may not look.
	e.errStatus(e.get("/v1/users/"+w.adminUser.Id, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody", w.admin.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/users/u_nobody", ""), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/users/me?foo=1", w.member.AccessToken), 400, "INVALID_ARGUMENT")
}

func TestListUsers(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	e.clock.Advance(time.Minute)
	e.signInAs("max") // a second session
	list := func(query string) *fractalv1.ListUsersResponse {
		t.Helper()
		return decode(e, e.get("/v1/users"+query, w.admin.AccessToken), &fractalv1.ListUsersResponse{})
	}
	all := list("")
	if len(all.Users) != 3 || all.GetTotalSize() != 3 || all.NextPageToken != "" {
		t.Fatalf("%v", all)
	}
	names := []string{all.Users[0].Username, all.Users[1].Username, all.Users[2].Username}
	if strings.Join(names, ",") != "aaron,ada,max" || all.Users[2].ActiveSessionCount != 2 || all.Users[1].ActiveSessionCount != 1 {
		t.Errorf("%v", all)
	}
	if got := list("?filter=" + url.QueryEscape("role = ADMIN")); len(got.Users) != 1 || got.Users[0].Username != "ada" || got.GetTotalSize() != 1 {
		t.Errorf("filtered %v", got)
	}
	if got := list("?orderBy=" + url.QueryEscape("username desc")); got.Users[0].Username != "max" || got.Users[2].Username != "aaron" {
		t.Errorf("ordered %v", got)
	}
	// Paging visits everyone once.
	var seen []string
	token := ""
	for range 5 {
		page := list("?pageSize=1&pageToken=" + token)
		if len(page.Users) != 1 || page.GetTotalSize() != 3 {
			t.Fatalf("page %v", page)
		}
		seen = append(seen, page.Users[0].Username)
		if token = page.NextPageToken; token == "" {
			break
		}
	}
	if strings.Join(seen, ",") != "aaron,ada,max" {
		t.Errorf("paged %v", seen)
	}
	e.errField(e.get("/v1/users?filter=nonsense%20%3D%201", w.admin.AccessToken), "filter")
	e.errStatus(e.get("/v1/users?orderBy=passwordHash", w.admin.AccessToken), 400, "INVALID_ARGUMENT")
	e.errField(e.get("/v1/users?pageSize=-1", w.admin.AccessToken), "pageSize")
	e.errField(e.get("/v1/users?pageToken=garbage", w.admin.AccessToken), "pageToken")
	e.errStatus(e.get("/v1/users?foo=1", w.admin.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get("/v1/users", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users", ""), 401, "UNAUTHENTICATED")
}

func TestUpdateUser(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	path := "/v1/users/" + w.memberUser.Id
	admin := w.admin.AccessToken

	e.errField(e.patch(path, admin, `{"displayName":"x"}`), "updateMask")
	e.errField(e.patch(path+"?updateMask=*", admin, `{"displayName":"x"}`), "updateMask")
	e.errField(e.patch(path+"?updateMask=nonsense", admin, `{"displayName":"x"}`), "updateMask")
	e.errField(e.patch(path+"?updateMask=password", admin, `{"password":"another password"}`), "updateMask")
	e.errField(e.patch(path+"?updateMask=email", admin, `{"email":"nope"}`), "user.email")
	e.errField(e.patch(path+"?updateMask=role", admin, `{}`), "user.role")
	e.errField(e.patch(path+"?updateMask=username", admin, `{"username":"a b"}`), "user.username")
	e.errStatus(e.patch(path+"?updateMask=displayName", admin, `{"displayName":"x","extra":1}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.patch("/v1/users/u_nobody?updateMask=displayName", admin, `{"displayName":"x"}`), 404, "NOT_FOUND")
	e.errStatus(e.patch(path+"?updateMask=displayName", "", `{"displayName":"x"}`), 401, "UNAUTHENTICATED")
	if got := e.getUser(path, admin); got.DisplayName != "" {
		t.Errorf("refused updates stored %v", got)
	}

	// A whole-preferences update takes the same body as create does.
	got := decode(e, e.patch(path+"?updateMask=preferences", admin, `{"preferences":{"autoPlayNextEpisode":true}}`), &fractalv1.User{})
	if p := got.Preferences; !p.AutoPlayNextEpisode || p.PlayedThresholdPercent != 90 || p.ResumeThresholdPercent != 0 {
		t.Errorf("preferences %v", p)
	}
	e.errField(e.patch(path+"?updateMask=preferences.playedThresholdPercent", admin, `{"preferences":{"playedThresholdPercent":101}}`),
		"user.preferences.playedThresholdPercent")
	e.errField(e.patch(path+"?updateMask=preferences", admin, `{"preferences":{"resumeThresholdPercent":95,"playedThresholdPercent":90}}`),
		"user.preferences.playedThresholdPercent")

	// Etags.
	first := e.getUser(path, admin)
	updated := decode(e, e.patch(path+"?updateMask=displayName", admin, `{"displayName":"One","etag":"`+first.Etag+`"}`), &fractalv1.User{})
	if updated.Etag == first.Etag || updated.DisplayName != "One" {
		t.Errorf("etag unchanged: %v", updated)
	}
	e.errStatus(e.patch(path+"?updateMask=displayName", admin, `{"displayName":"Two","etag":"`+first.Etag+`"}`), 409, "ABORTED")
	// Two updates in the same microsecond still change the etag.
	again := decode(e, e.patch(path+"?updateMask=displayName", admin, `{"displayName":"Three"}`), &fractalv1.User{})
	if again.Etag == updated.Etag {
		t.Error("the etag did not change")
	}

	// Usernames stay unique.
	e.errStatus(e.patch(path+"?updateMask=username", admin, `{"username":"ADA"}`), 409, "ALREADY_EXISTS")
	if r := decode(e, e.patch(path+"?updateMask=username", admin, `{"username":"Maximilian"}`), &fractalv1.User{}); r.Username != "Maximilian" {
		t.Errorf("renamed %v", r)
	}
	e.status(e.signIn("maximilian", password), 200)

	// Disabling refuses every credential of the user, and enabling restores them.
	key := e.createKey(w.member.AccessToken, `{"displayName":"k"}`)
	e.status(e.patch(path+"?updateMask=enabled", admin, `{"enabled":false}`), 200)
	e.errStatus(e.get("/v1/users/me", w.member.AccessToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/users/me", key.Secret), 401, "UNAUTHENTICATED")
	e.status(e.patch(path+"?updateMask=enabled", admin, `{"enabled":true}`), 200)
	e.status(e.get("/v1/users/me", w.member.AccessToken), 200)
	e.status(e.get("/v1/users/me", key.Secret), 200)
}

func TestDeleteUser(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	path := "/v1/users/" + w.memberUser.Id
	key := e.createKey(w.member.AccessToken, `{"displayName":"k"}`)

	e.errStatus(e.del(path, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.del(path+"?foo=1", w.admin.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.del(path+"?etag=stale", w.admin.AccessToken), 409, "ABORTED")
	e.errStatus(e.del("/v1/users/u_nobody", w.admin.AccessToken), 404, "NOT_FOUND")
	e.status(e.get(path, w.admin.AccessToken), 200)

	current := e.getUser(path, w.admin.AccessToken)
	e.status(e.del(path+"?etag="+url.QueryEscape(current.Etag), w.admin.AccessToken), 200)
	e.errStatus(e.get(path, w.admin.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/users/me", w.member.AccessToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/users/me", key.Secret), 401, "UNAUTHENTICATED")
	for _, table := range []string{"sessions", "api_keys"} {
		if n := e.count("SELECT COUNT(*) FROM "+table+" WHERE user_id = ?", w.memberUser.Id); n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	// An administrator may delete themselves.
	e.status(e.del("/v1/users/me", w.admin.AccessToken), 200)
	e.errStatus(e.get("/v1/users/me", w.admin.AccessToken), 401, "UNAUTHENTICATED")
}

func TestChangePassword(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	second := e.signInAs("max")
	key := e.createKey(w.member.AccessToken, `{"displayName":"k"}`)
	path := "/v1/users/me:changePassword"
	const next = "another password"
	body := func(cur, pw string) string { return fmt.Sprintf(`{"currentPassword":%q,"newPassword":%q}`, cur, pw) }

	e.errField(e.post(path, w.member.AccessToken, `{"newPassword":"`+next+`"}`), "currentPassword")
	e.errField(e.post(path, w.member.AccessToken, body("wrong", next)), "currentPassword")
	e.errField(e.post(path, w.member.AccessToken, body(password, "short")), "newPassword")
	e.errStatus(e.post(path, w.member.AccessToken, `{"newPassword":"x","extra":1}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post(path, "", body(password, next)), 401, "UNAUTHENTICATED")
	e.signInOK()

	u := decode(e, e.post(path, w.member.AccessToken, body(password, next)), &fractalv1.User{})
	if u.Username != "max" || u.PasswordUpdateTime.AsTime().Before(w.memberUser.PasswordUpdateTime.AsTime()) {
		t.Errorf("%v", u)
	}
	// The caller's session lives on (it can refresh), the others are revoked,
	// and the key is not touched.
	e.errStatus(e.get("/v1/users/me", second.AccessToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.refresh(second.RefreshToken), 401, "UNAUTHENTICATED")
	renewed := e.signInResponse(e.refresh(w.member.RefreshToken))
	e.status(e.get("/v1/users/me", renewed.AccessToken), 200)
	e.status(e.get("/v1/users/me", key.Secret), 200)
	e.errStatus(e.signIn("max", password), 401, "UNAUTHENTICATED")
	e.status(e.signIn("max", next), 200)

	// An administrator resets another's without the current password, and
	// every session of that user ends.
	e.status(e.post("/v1/users/"+w.memberUser.Id+":changePassword", w.admin.AccessToken, `{"newPassword":"reset by admin"}`), 200)
	e.errStatus(e.get("/v1/users/me", renewed.AccessToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.refresh(renewed.RefreshToken), 401, "UNAUTHENTICATED")
	member := e.signInResponse(e.signIn("max", "reset by admin"))
	e.errStatus(e.post("/v1/users/"+w.adminUser.Id+":changePassword", member.AccessToken, `{"newPassword":"reset by max"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/users/u_nobody:changePassword", member.AccessToken, `{"newPassword":"reset by max"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/users/u_nobody:changePassword", w.admin.AccessToken, `{"newPassword":"reset by admin"}`), 404, "NOT_FOUND")

	// With an API key there is no session to keep.
	e.status(e.post(path, key.Secret, body("reset by admin", "key changed it")), 200)
	e.status(e.signIn("max", "key changed it"), 200)
}

func TestChangePasswordLimiter(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	path := "/v1/users/me:changePassword"
	for range 5 {
		e.errField(e.post(path, w.member.AccessToken, `{"currentPassword":"wrong","newPassword":"another password"}`), "currentPassword")
	}
	// Locked: the right password is refused as well, and sign-in is locked too.
	e.errField(e.post(path, w.member.AccessToken, fmt.Sprintf(`{"currentPassword":%q,"newPassword":"another password"}`, password)), "currentPassword")
	e.errStatus(e.signIn("max", password), 401, "UNAUTHENTICATED")
	e.clock.Advance(time.Hour)
	e.status(e.signIn("max", password), 200)
}

func TestUsersMeRoute(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	for _, suffix := range []string{"", "/sessions", "/apiKeys"} {
		a := e.get("/v1/users/me"+suffix, w.member.AccessToken)
		b := e.get("/v1/users/"+w.memberUser.Id+suffix, w.member.AccessToken)
		e.status(a, 200)
		if a.body() != b.body() {
			t.Errorf("%q: me %s, by id %s", suffix, a.body(), b.body())
		}
	}
}
