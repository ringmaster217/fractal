package api

import (
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestSessions(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	e.clock.Advance(time.Minute)
	second := e.signInAs("max")
	base := "/v1/users/me/sessions"

	list := decode(e, e.get(base, w.member.AccessToken), &fractalv1.ListSessionsResponse{})
	if len(list.Sessions) != 2 || list.GetTotalSize() != 2 {
		t.Fatalf("%v", list)
	}
	// Newest first, and only the caller's own is current.
	if list.Sessions[0].Id != second.SessionId || list.Sessions[1].Id != w.member.SessionId ||
		list.Sessions[0].IsCurrent || !list.Sessions[1].IsCurrent {
		t.Errorf("sessions %v", list.Sessions)
	}
	if s := list.Sessions[1]; s.UserId != w.memberUser.Id || s.DeviceName != "Phone" || s.DeviceId != "phone-1" ||
		s.IpAddress != "192.0.2.1" || s.UserAgent != "test-agent/1" || s.ExpireTime == nil || s.CreateTime == nil || s.LastActiveTime == nil {
		t.Errorf("session %v", s)
	}
	one := decode(e, e.get(base+"/"+second.SessionId, w.member.AccessToken), &fractalv1.Session{})
	if one.Id != second.SessionId || one.IsCurrent {
		t.Errorf("%v", one)
	}
	if one := decode(e, e.get(base+"/"+w.member.SessionId, w.member.AccessToken), &fractalv1.Session{}); !one.IsCurrent {
		t.Errorf("%v", one)
	}

	// Paging.
	page := decode(e, e.get(base+"?pageSize=1", w.member.AccessToken), &fractalv1.ListSessionsResponse{})
	if len(page.Sessions) != 1 || page.NextPageToken == "" || page.GetTotalSize() != 2 {
		t.Fatalf("page %v", page)
	}
	last := decode(e, e.get(base+"?pageSize=1&pageToken="+page.NextPageToken, w.member.AccessToken), &fractalv1.ListSessionsResponse{})
	if len(last.Sessions) != 1 || last.NextPageToken != "" || last.Sessions[0].Id == page.Sessions[0].Id {
		t.Errorf("last %v", last)
	}

	// Another user's session is not found under your path, and not under theirs.
	adminSession := w.admin.SessionId
	e.errStatus(e.get(base+"/"+adminSession, w.member.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.del(base+"/"+adminSession, w.member.AccessToken), 404, "NOT_FOUND")
	// Without SERVER_MANAGE, another user's session is refused whether or not it exists.
	e.errStatus(e.get("/v1/users/"+w.adminUser.Id+"/sessions/"+adminSession, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.del("/v1/users/"+w.adminUser.Id+"/sessions/"+adminSession, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/"+w.adminUser.Id+"/sessions/s_nobody", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody/sessions/"+adminSession, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.del("/v1/users/u_nobody/sessions/"+adminSession, w.member.AccessToken), 403, "PERMISSION_DENIED")
	if n := e.count("SELECT COUNT(*) FROM sessions WHERE id = ?", adminSession); n != 1 {
		t.Errorf("the administrator's session was deleted by a member")
	}
	e.errStatus(e.get("/v1/users/"+w.adminUser.Id+"/sessions", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody/sessions", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/users/u_nobody/sessions", w.admin.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/users/u_nobody/sessions/"+second.SessionId, w.admin.AccessToken), 404, "NOT_FOUND")
	adminView := decode(e, e.get("/v1/users/"+w.memberUser.Id+"/sessions", w.admin.AccessToken), &fractalv1.ListSessionsResponse{})
	if len(adminView.Sessions) != 2 || adminView.Sessions[0].IsCurrent || adminView.Sessions[1].IsCurrent {
		t.Errorf("admin's view %v", adminView)
	}
	// A session of a user under another user's path.
	e.errStatus(e.get("/v1/users/"+w.adminUser.Id+"/sessions/"+second.SessionId, w.admin.AccessToken), 404, "NOT_FOUND")

	// Invalid input.
	e.errField(e.get(base+"?pageSize=-1", w.member.AccessToken), "pageSize")
	e.errField(e.get(base+"?pageToken=garbage", w.member.AccessToken), "pageToken")
	e.errField(e.get("/v1/users/"+w.memberUser.Id+"/sessions?pageToken="+page.NextPageToken, w.member.AccessToken), "pageToken")
	e.errStatus(e.get(base+"?foo=1", w.member.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get(base+"/"+second.SessionId+"?foo=1", w.member.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.del(base+"/"+second.SessionId+"?foo=1", w.member.AccessToken), 400, "INVALID_ARGUMENT")
	e.errStatus(e.get(base, ""), 401, "UNAUTHENTICATED")
	token := page.NextPageToken
	e.errField(e.get("/v1/users/me/apiKeys?pageToken="+token, w.member.AccessToken), "pageToken")

	// An expired session is not listed and not found.
	e.exec("UPDATE sessions SET expire_time = ? WHERE id = ?", e.clock.Now().Add(-time.Second).UnixMicro(), second.SessionId)
	e.errStatus(e.get(base+"/"+second.SessionId, w.member.AccessToken), 404, "NOT_FOUND")
	if got := decode(e, e.get(base, w.member.AccessToken), &fractalv1.ListSessionsResponse{}); len(got.Sessions) != 1 || got.GetTotalSize() != 1 {
		t.Errorf("listed %v", got)
	}
}

func TestDeleteSession(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	second := e.signInAs("max")
	path := "/v1/users/me/sessions/" + second.SessionId

	e.status(e.get("/v1/users/me", second.AccessToken), 200)
	e.status(e.del(path, w.member.AccessToken), 200)
	// Revoked at once: the access token and the refresh token both stop.
	e.errStatus(e.get("/v1/users/me", second.AccessToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.refresh(second.RefreshToken), 401, "UNAUTHENTICATED")
	e.errStatus(e.del(path, w.member.AccessToken), 404, "NOT_FOUND")
	if n := e.count("SELECT COUNT(*) FROM refresh_tokens WHERE session_id = ?", second.SessionId); n != 0 {
		t.Errorf("%d refresh tokens left", n)
	}
	e.status(e.get("/v1/users/me", w.member.AccessToken), 200)

	// An administrator ends someone's session; it is allowed on the owner too.
	e.status(e.del("/v1/users/"+w.memberUser.Id+"/sessions/"+w.member.SessionId, w.admin.AccessToken), 200)
	e.errStatus(e.get("/v1/users/me", w.member.AccessToken), 401, "UNAUTHENTICATED")
	// A member with a live session still cannot end the owner's.
	live := e.signInAs("max")
	e.errStatus(e.del("/v1/users/"+w.owner.User.Id+"/sessions/"+w.owner.SessionId, live.AccessToken), 403, "PERMISSION_DENIED")
	e.status(e.del("/v1/users/"+w.owner.User.Id+"/sessions/"+w.owner.SessionId, w.admin.AccessToken), 200)

	// Ending your own current session is a sign-out.
	again := e.signInAs("ada")
	e.status(e.del("/v1/users/me/sessions/"+again.SessionId, again.AccessToken), 200)
	e.errStatus(e.get("/v1/users/me", again.AccessToken), 401, "UNAUTHENTICATED")
}
