package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestAPIKeyLifecycle(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	key := e.createKey(w.member.AccessToken, `{"displayName":"  laptop  ","permissions":["LIBRARY_READ","LIBRARY_READ"]}`)
	if len(key.Secret) != 47 || key.Secret[:4] != "frk_" || key.Prefix != key.Secret[:12] || key.DisplayName != "laptop" ||
		key.UserId != w.memberUser.Id || len(key.Permissions) != 1 || key.ExpireTime != nil || key.LastUsedTime != nil ||
		key.Id[:3] != "ak_" || key.CreateTime == nil {
		t.Errorf("created %v", key)
	}

	// The secret is shown once.
	got := decode(e, e.get("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), &fractalv1.ApiKey{})
	list := decode(e, e.get("/v1/users/me/apiKeys", w.member.AccessToken), &fractalv1.ListApiKeysResponse{})
	if got.Secret != "" || got.Prefix != key.Prefix || len(list.ApiKeys) != 1 || list.ApiKeys[0].Secret != "" ||
		list.ApiKeys[0].Prefix != key.Prefix || list.GetTotalSize() != 1 {
		t.Errorf("get %v, list %v", got, list)
	}

	// Stored hashed: the hash, and nothing that holds the secret.
	var hash string
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT secret_hash FROM api_keys WHERE id = ?", key.Id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(key.Secret))
	if hash != hex.EncodeToString(sum[:]) {
		t.Errorf("secret_hash %q", hash)
	}
	if n := e.count(`SELECT count(*) FROM api_keys
		WHERE instr(id || user_id || display_name || permissions || prefix || secret_hash, ?)`, key.Secret[12:]); n != 0 {
		t.Error("a column holds the secret")
	}
	if n := e.count("SELECT count(*) FROM api_keys WHERE instr(id || user_id || display_name || permissions || prefix || secret_hash, ?)", key.Prefix); n != 1 {
		t.Error("the check does not see the prefix, so it proves nothing")
	}

	// It authenticates, has no session and ends when deleted.
	me := e.getUser("/v1/users/me", key.Secret)
	if me.Id != w.memberUser.Id {
		t.Errorf("%v", me)
	}
	e.errStatus(e.post("/v1/auth:signOut", key.Secret, ""), 400, "FAILED_PRECONDITION")
	e.errStatus(e.get("/v1/users/me", key.Secret+"x"), 401, "UNAUTHENTICATED")
	e.errStatus(e.get("/v1/users/me", "frk_"), 401, "UNAUTHENTICATED")
	e.status(e.del("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), 200)
	e.errStatus(e.get("/v1/users/me", key.Secret), 401, "UNAUTHENTICATED")
	e.errStatus(e.del("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), 404, "NOT_FOUND")
}

func TestAPIKeyCreateRules(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	create := func(tok, body string) response { return e.post("/v1/users/me/apiKeys", tok, body) }

	// Only for yourself, and not even an administrator for someone else.
	e.errStatus(e.post("/v1/users/"+w.memberUser.Id+"/apiKeys", w.admin.AccessToken, `{"displayName":"x"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post("/v1/users/u_nobody/apiKeys", w.admin.AccessToken, `{"displayName":"x"}`), 403, "PERMISSION_DENIED")
	e.status(e.post("/v1/users/"+w.adminUser.Id+"/apiKeys", w.admin.AccessToken, `{"displayName":"x"}`), 200)
	// Never a permission you lack.
	e.errStatus(create(w.member.AccessToken, `{"displayName":"x","permissions":["SERVER_MANAGE"]}`), 403, "PERMISSION_DENIED")
	e.errField(create(w.member.AccessToken, `{"displayName":"x","permissions":["PERMISSION_UNSPECIFIED"]}`), "apiKey.permissions")
	e.errField(create(w.member.AccessToken, `{"permissions":["LIBRARY_READ"]}`), "apiKey.displayName")
	e.errField(create(w.member.AccessToken, `{"displayName":"   "}`), "apiKey.displayName")
	past := e.clock.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	e.errField(create(w.member.AccessToken, `{"displayName":"x","expireTime":"`+past+`"}`), "apiKey.expireTime")
	e.errStatus(create(w.member.AccessToken, `{"displayName":"x","extra":1}`), 400, "INVALID_ARGUMENT")
	e.errStatus(create("", `{"displayName":"x"}`), 401, "UNAUTHENTICATED")
	e.errStatus(e.post("/v1/users/me/apiKeys?foo=1", w.member.AccessToken, `{"displayName":"x"}`), 400, "INVALID_ARGUMENT")

	// A key cannot mint a key that reaches further than itself.
	limited := e.createKey(w.admin.AccessToken, `{"displayName":"ro","permissions":["LIBRARY_READ"]}`)
	inherited := e.createKey(limited.Secret, `{"displayName":"child"}`)
	if len(inherited.Permissions) != 1 || inherited.Permissions[0] != fractalv1.Permission_LIBRARY_READ {
		t.Errorf("a child of a limited key got %v", inherited.Permissions)
	}
	e.errStatus(create(limited.Secret, `{"displayName":"x","permissions":["TRANSCODE_MANAGE"]}`), 403, "PERMISSION_DENIED")
	e.errStatus(create(limited.Secret, `{"displayName":"x","permissions":["LIBRARY_READ","SERVER_MANAGE"]}`), 403, "PERMISSION_DENIED")
	e.status(create(limited.Secret, `{"displayName":"x","permissions":["LIBRARY_READ"]}`), 200)
	e.errStatus(e.get("/v1/users", inherited.Secret), 403, "PERMISSION_DENIED")

	// A key whose user has been demoted passes on its stored list, and the new
	// key narrows and widens with the user as its parent does.
	parent := e.createKey(w.admin.AccessToken, `{"displayName":"p","permissions":["LIBRARY_READ","SERVER_MANAGE"]}`)
	e.status(e.patch("/v1/users/"+w.adminUser.Id+"?updateMask=role", w.owner.AccessToken, `{"role":"MEMBER"}`), 200)
	child := e.createKey(parent.Secret, `{"displayName":"c"}`)
	if len(child.Permissions) != 2 || child.Permissions[1] != fractalv1.Permission_SERVER_MANAGE {
		t.Errorf("child %v", child.Permissions)
	}
	e.errStatus(e.get("/v1/users", child.Secret), 403, "PERMISSION_DENIED")
	e.errStatus(create(parent.Secret, `{"displayName":"x","permissions":["SERVER_MANAGE"]}`), 403, "PERMISSION_DENIED") // the user lacks it now
	e.status(e.patch("/v1/users/"+w.adminUser.Id+"?updateMask=role", w.owner.AccessToken, `{"role":"ADMIN"}`), 200)
	e.status(e.get("/v1/users", child.Secret), 200)
}

func TestAPIKeysDisabled(t *testing.T) {
	allow := true
	e := newAuthEnv(t, envOptions{settings: func(context.Context) (*fractalv1.AuthSettings, error) {
		st := auth.DefaultSettings()
		st.AllowApiKeys = allow
		return st, nil
	}})
	w := e.world()
	key := e.createKey(w.member.AccessToken, `{"displayName":"k"}`)
	e.status(e.get("/v1/users/me", key.Secret), 200)

	allow = false
	e.errStatus(e.post("/v1/users/me/apiKeys", w.member.AccessToken, `{"displayName":"x"}`), 400, "FAILED_PRECONDITION")
	e.errStatus(e.get("/v1/users/me", key.Secret), 401, "UNAUTHENTICATED")
	// Existing keys can still be listed and deleted.
	e.status(e.get("/v1/users/me/apiKeys", w.member.AccessToken), 200)
	e.status(e.del("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), 200)

	allow = true
	e.status(e.post("/v1/users/me/apiKeys", w.member.AccessToken, `{"displayName":"x"}`), 200)
}

func TestAPIKeyExpiryAndLastUsed(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	expires := e.clock.Now().Add(2 * time.Hour)
	key := e.createKey(w.member.AccessToken, `{"displayName":"k","expireTime":"`+expires.UTC().Format(time.RFC3339)+`"}`)
	if !key.ExpireTime.AsTime().Equal(expires) {
		t.Errorf("expireTime %v", key.ExpireTime)
	}
	lastUsed := func() *timestamppb.Timestamp {
		return decode(e, e.get("/v1/users/me/apiKeys/"+key.Id, w.member.AccessToken), &fractalv1.ApiKey{}).LastUsedTime
	}
	if lastUsed() != nil {
		t.Error("used before first use")
	}
	e.status(e.get("/v1/users/me", key.Secret), 200)
	first := lastUsed()
	if first == nil || !first.AsTime().Equal(e.clock.Now()) {
		t.Fatalf("lastUsedTime %v", first)
	}
	e.clock.Advance(30 * time.Second)
	e.status(e.get("/v1/users/me", key.Secret), 200)
	if got := lastUsed(); !got.AsTime().Equal(first.AsTime()) {
		t.Errorf("written within a minute: %v", got)
	}
	e.clock.Advance(time.Minute)
	e.status(e.get("/v1/users/me", key.Secret), 200)
	if got := lastUsed(); !got.AsTime().Equal(e.clock.Now()) {
		t.Errorf("not updated after a minute: %v", got)
	}

	// Expired keys are refused, and still listed so that they can be deleted.
	e.clock.Advance(2 * time.Hour)
	e.errStatus(e.get("/v1/users/me", key.Secret), 401, "UNAUTHENTICATED")
	member := e.signInAs("max")
	if list := decode(e, e.get("/v1/users/me/apiKeys", member.AccessToken), &fractalv1.ListApiKeysResponse{}); len(list.ApiKeys) != 1 {
		t.Errorf("listed %v", list)
	}
}

func TestAPIKeyAccess(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	e.clock.Advance(time.Minute)
	k1 := e.createKey(w.member.AccessToken, `{"displayName":"one"}`)
	e.clock.Advance(time.Minute)
	k2 := e.createKey(w.member.AccessToken, `{"displayName":"two"}`)
	adminKey := e.createKey(w.admin.AccessToken, `{"displayName":"admin's"}`)
	base := "/v1/users/" + w.memberUser.Id + "/apiKeys"

	e.errStatus(e.get(base, w.admin.AccessToken+"x"), 401, "UNAUTHENTICATED")
	other := e.signInAs("ada")
	e.createUser(w.owner.AccessToken, "gus", "GUEST")
	gus := e.signInAs("gus")
	e.errStatus(e.get(base, gus.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get(base+"/"+k1.Id, gus.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.del(base+"/"+k1.Id, gus.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody/apiKeys", gus.AccessToken), 403, "PERMISSION_DENIED")

	// An administrator lists and deletes someone's keys, but cannot make one.
	list := decode(e, e.get(base, other.AccessToken), &fractalv1.ListApiKeysResponse{})
	if len(list.ApiKeys) != 2 || list.ApiKeys[0].Id != k2.Id || list.ApiKeys[1].Id != k1.Id {
		t.Errorf("newest first: %v", list)
	}
	e.status(e.get(base+"/"+k1.Id, other.AccessToken), 200)
	e.errStatus(e.get("/v1/users/u_nobody/apiKeys", other.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get(base+"/ak_nothing", other.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.del(base+"/ak_nothing", other.AccessToken), 404, "NOT_FOUND")
	// A key of another user under this path is not found.
	e.errStatus(e.get(base+"/"+adminKey.Id, other.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.del(base+"/"+adminKey.Id, other.AccessToken), 404, "NOT_FOUND")
	e.status(e.get("/v1/users/me/apiKeys/"+adminKey.Id, other.AccessToken), 200)

	// Paging.
	page := decode(e, e.get(base+"?pageSize=1", other.AccessToken), &fractalv1.ListApiKeysResponse{})
	if len(page.ApiKeys) != 1 || page.NextPageToken == "" {
		t.Fatalf("page %v", page)
	}
	last := decode(e, e.get(base+"?pageSize=1&pageToken="+page.NextPageToken, other.AccessToken), &fractalv1.ListApiKeysResponse{})
	if len(last.ApiKeys) != 1 || last.NextPageToken != "" || last.ApiKeys[0].Id != k1.Id {
		t.Errorf("last %v", last)
	}

	// Invalid input.
	e.errField(e.get(base+"?pageSize=-1", other.AccessToken), "pageSize")
	e.errField(e.get("/v1/users/me/apiKeys?pageToken="+page.NextPageToken, w.member.AccessToken), "pageToken") // another path
	e.errField(e.get("/v1/users/me/sessions?pageToken="+page.NextPageToken, w.member.AccessToken), "pageToken")
	e.errStatus(e.get(base+"?foo=1", other.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get(base+"/"+k1.Id+"?foo=1", other.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.del(base+"/"+k1.Id+"?foo=1", other.AccessToken), 400, "INVALID_ARGUMENT")
	e.status(e.get(base+"/"+k1.Id, other.AccessToken), 200)

	e.status(e.del(base+"/"+k1.Id, other.AccessToken), 200)
	e.errStatus(e.get("/v1/users/me", k1.Secret), 401, "UNAUTHENTICATED")
	e.status(e.get("/v1/users/me", k2.Secret), 200)
}

func TestAPIKeyTooLong(t *testing.T) {
	// The token is rejected before any lookup when it cannot be a key.
	e := newAuthEnv(t, envOptions{})
	e.setup()
	long := "frk_" + fmt.Sprintf("%0300d", 1)
	e.errStatus(e.get("/v1/users/me", long), 401, "UNAUTHENTICATED")
}
