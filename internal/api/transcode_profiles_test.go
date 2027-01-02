package api

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const videoBody = `{"kind":"VIDEO","displayName":"HD","video":{"codec":"H264","encoder":"libx264","width":1280,"height":720,"bitrateBps":"3000000","maxBitrateBps":"4500000"}}`

func (e *authEnv) createProfile(token, id, body string) response {
	return e.post("/v1/transcodeProfiles?id="+url.QueryEscape(id), token, body)
}

func (e *authEnv) profile(token, id string) *fractalv1.TranscodeProfile {
	e.t.Helper()
	return decode(e, e.get("/v1/transcodeProfiles/"+id, token), &fractalv1.TranscodeProfile{})
}

func TestCreateTranscodeProfile(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken

	got := decode(e, e.createProfile(tok, "hd", videoBody), &fractalv1.TranscodeProfile{})
	if got.Id != "hd" || got.Kind != fractalv1.TranscodeProfile_VIDEO || got.Etag == "" || got.CreateTime == nil ||
		got.Video.Width != 1280 || got.DisplayName != "HD" || got.RenditionCount != 0 ||
		got.DynamicRangeHandling != fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP {
		t.Errorf("profile %v", got)
	}
	if again := e.profile(tok, "hd"); !proto.Equal(again, got) {
		t.Errorf("GET\n%v\nPOST\n%v", again, got)
	}

	// A client cannot set what is the server's.
	got = decode(e, e.createProfile(tok, "withid", `{"id":"other","etag":"x","renditionCount":9,"kind":"AUDIO","audio":{"codec":"AAC","bitrateBps":"96000"}}`), &fractalv1.TranscodeProfile{})
	if got.Id != "withid" || got.RenditionCount != 0 || got.Etag == "x" || got.DisplayName != "withid" ||
		got.AudioTracks.GetMode() != fractalv1.AudioTrackSelection_ALL {
		t.Errorf("profile %v", got)
	}

	// Permissions: creating takes SERVER_MANAGE.
	e.errStatus(e.createProfile(w.member.AccessToken, "m1", videoBody), 403, "PERMISSION_DENIED")
	e.errStatus(e.createProfile("", "m1", videoBody), 401, "UNAUTHENTICATED")
	e.status(e.createProfile(w.admin.AccessToken, "by-admin", videoBody), 200)

	// IDs.
	for _, id := range []string{"", "bad id!", "-x", "trickplay", "Subtitles", "TRANSCRIPT", "foo-a1", "foo-A1"} {
		r := e.createProfile(tok, id, videoBody)
		e.errField(r, "id")
	}
	e.errStatus(e.createProfile(tok, "hd", videoBody), 409, "ALREADY_EXISTS")
	e.errStatus(e.createProfile(tok, "HD", videoBody), 409, "ALREADY_EXISTS")
	e.errStatus(e.createProfile(tok, "1080P-H264", videoBody), 409, "ALREADY_EXISTS")
	e.createProfile(tok, "Mixed", videoBody)
	e.errStatus(e.createProfile(tok, "mixed", videoBody), 409, "ALREADY_EXISTS")
	// Lookups are exact.
	e.errStatus(e.get("/v1/transcodeProfiles/MIXED", tok), 404, "NOT_FOUND")
	e.status(e.get("/v1/transcodeProfiles/Mixed", tok), 200)

	// Bodies.
	e.errField(e.createProfile(tok, "b1", `{"video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"3000000"}}`), "transcodeProfile.kind")
	e.errField(e.createProfile(tok, "b1", `{"kind":"VIDEO"}`), "transcodeProfile.video")
	e.errField(e.createProfile(tok, "b1", `{"kind":"AUDIO"}`), "transcodeProfile.audio")
	e.errField(e.createProfile(tok, "b1", `{"kind":"VIDEO","video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"3000000"},"audio":{"codec":"AAC","bitrateBps":"96000"}}`), "transcodeProfile.audio")
	e.errField(e.createProfile(tok, "b1", `{"kind":"AUDIO","audio":{"codec":"AAC","bitrateBps":"96000"},"video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"3000000"}}`), "transcodeProfile.video")
	e.errField(e.createProfile(tok, "b1", `{"kind":"AUDIO","audio":{"codec":"AAC","bitrateBps":"96000"},"dynamicRangeHandling":"TONEMAP"}`), "transcodeProfile.dynamicRangeHandling")
	e.errField(e.createProfile(tok, "b1", `{"kind":"VIDEO","video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"3000000"},"audioTracks":{"mode":"ALL"}}`), "transcodeProfile.audioTracks")
	e.errField(e.createProfile(tok, "b1", `{"kind":"VIDEO","video":{"codec":"H264","encoder":"-vf","width":1280,"height":720,"bitrateBps":"3000000"}}`), "transcodeProfile.video.encoder")
	e.errField(e.createProfile(tok, "b1", `{"kind":"VIDEO","video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"3000000"},"hardwareAccelerationOverride":{"mode":"PREFERRED"}}`),
		"transcodeProfile.hardwareAccelerationOverride.hardwareEncode")
	if n := e.count("SELECT count(*) FROM transcode_profiles WHERE id = 'b1'"); n != 0 {
		t.Errorf("a refused profile was stored")
	}

	// validateOnly.
	r := e.post("/v1/transcodeProfiles?validateOnly=true&id=dry", tok, videoBody)
	if got := decode(e, r, &fractalv1.TranscodeProfile{}); got.Id != "dry" {
		t.Errorf("dry run %v", got)
	}
	e.errStatus(e.get("/v1/transcodeProfiles/dry", tok), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/transcodeProfiles?validateOnly=true&id=hd", tok, videoBody), 409, "ALREADY_EXISTS")
}

func TestGetTranscodeProfile(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	guest := e.createUser(w.owner.AccessToken, "gus", "GUEST")
	_ = guest
	gtok := e.signInAs("gus").AccessToken

	p := e.profile(w.member.AccessToken, "720p-h264")
	if p.Id != "720p-h264" || p.Video.Height != 720 || p.Etag == "" {
		t.Errorf("profile %v", p)
	}
	e.errStatus(e.get("/v1/transcodeProfiles/nope", w.member.AccessToken), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/transcodeProfiles/720p-h264", gtok), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/transcodeProfiles/720p-h264", ""), 401, "UNAUTHENTICATED")
	// Field masks work as everywhere.
	var narrow fractalv1.TranscodeProfile
	decode(e, e.get("/v1/transcodeProfiles/720p-h264?fields=id,video.width", w.owner.AccessToken), &narrow)
	if narrow.Id != "720p-h264" || narrow.Video.Width != 1280 || narrow.Video.Height != 0 {
		t.Errorf("narrow %v", &narrow)
	}
}

func TestListTranscodeProfiles(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	guest := e.createUser(w.owner.AccessToken, "gus", "GUEST")
	_ = guest
	gtok := e.signInAs("gus").AccessToken
	list := func(query, token string) *fractalv1.ListTranscodeProfilesResponse {
		t.Helper()
		return decode(e, e.get("/v1/transcodeProfiles"+query, token), &fractalv1.ListTranscodeProfilesResponse{})
	}
	ids := func(r *fractalv1.ListTranscodeProfilesResponse) string {
		var s []string
		for _, p := range r.TranscodeProfiles {
			s = append(s, p.Id)
		}
		return strings.Join(s, ",")
	}

	all := list("", w.member.AccessToken)
	if ids(all) != "1080p-av1-hdr,1080p-h264,1080p-hevc,1080p-hevc-hdr,2160p-av1-hdr,2160p-h264,2160p-hevc,2160p-hevc-hdr,480p-av1-hdr,480p-h264,480p-hevc,480p-hevc-hdr,720p-av1-hdr,720p-h264,720p-hevc,720p-hevc-hdr,"+
		"aac-stereo,aac-surround" || all.TotalSize == nil || *all.TotalSize != 18 {
		t.Errorf("list %s, total %v", ids(all), all.TotalSize)
	}
	e.errStatus(e.get("/v1/transcodeProfiles", gtok), 403, "PERMISSION_DENIED")
	if got := ids(list("?filter="+url.QueryEscape("kind = AUDIO"), w.owner.AccessToken)); got != "aac-stereo,aac-surround" {
		t.Errorf("kind filter: %s", got)
	}
	e.createProfile(w.owner.AccessToken, "off", strings.Replace(videoBody, `"kind"`, `"enabled":false,"kind"`, 1))
	if got := ids(list("?filter="+url.QueryEscape("enabled = true"), w.owner.AccessToken)); got != "1080p-h264,480p-h264,720p-h264,aac-stereo,aac-surround" {
		t.Errorf("enabled filter: %s", got)
	}
	if got := ids(list("?filter="+url.QueryEscape(`displayName:"1080"`), w.owner.AccessToken)); got != "1080p-av1-hdr,1080p-h264,1080p-hevc,1080p-hevc-hdr" {
		t.Errorf("displayName filter: %s", got)
	}
	if got := ids(list("?orderBy="+url.QueryEscape("displayName desc")+"&filter="+url.QueryEscape("enabled = true OR id = off"), w.owner.AccessToken)); // "HD", "AAC …", then digits
	got != "off,aac-stereo,aac-surround,720p-h264,480p-h264,1080p-h264" {
		t.Errorf("order: %s", got)
	}

	// Paging.
	page := "?pageSize=2&filter=" + url.QueryEscape("enabled = true")
	first := list(page, w.owner.AccessToken)
	if len(first.TranscodeProfiles) != 2 || first.NextPageToken == "" || *first.TotalSize != 5 {
		t.Fatalf("first page %s %q", ids(first), first.NextPageToken)
	}
	second := list(page+"&pageToken="+url.QueryEscape(first.NextPageToken), w.owner.AccessToken)
	third := list(page+"&pageToken="+url.QueryEscape(second.NextPageToken), w.owner.AccessToken)
	if got := ids(first) + "," + ids(second) + "," + ids(third); got != "1080p-h264,480p-h264,720p-h264,aac-stereo,aac-surround" || third.NextPageToken != "" {
		t.Errorf("pages: %s", got)
	}
	e.errStatus(e.get("/v1/transcodeProfiles?filter="+url.QueryEscape("nope = 1"), w.owner.AccessToken), 400, "INVALID_ARGUMENT")
}

func TestUpdateTranscodeProfile(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken
	patch := func(id, mask, body, token string) response {
		return e.patch("/v1/transcodeProfiles/"+id+"?updateMask="+url.QueryEscape(mask), token, body)
	}
	before := e.profile(tok, "720p-h264")

	// A nested field changes alone.
	e.clock.Advance(time.Minute)
	got := decode(e, patch("720p-h264", "video.bitrateBps", `{"displayName":"ignored","video":{"bitrateBps":"3500000","width":2}}`, tok), &fractalv1.TranscodeProfile{})
	want := proto.CloneOf(before)
	want.Video.BitrateBps = 3_500_000
	want.Etag, want.UpdateTime = got.Etag, got.UpdateTime
	if !proto.Equal(got, want) || got.Etag == before.Etag {
		t.Errorf("update\n%v\nwant\n%v", got, want)
	}
	if again := e.profile(tok, "720p-h264"); !proto.Equal(again, got) {
		t.Errorf("GET differs")
	}

	// The kind cannot change; naming it with its own value is fine.
	e.errField(patch("720p-h264", "kind", `{"kind":"AUDIO"}`, tok), "kind")
	e.status(patch("720p-h264", "kind", `{"kind":"VIDEO"}`, tok), 200)
	// A mask that gives a VIDEO profile audio is refused.
	e.errField(patch("720p-h264", "audio", `{"audio":{"codec":"AAC","bitrateBps":"96000"}}`, tok), "transcodeProfile.audio")
	e.errField(patch("720p-h264", "video", `{}`, tok), "transcodeProfile.video")
	e.errField(patch("720p-h264", "video.width", `{"video":{"width":13}}`, tok), "transcodeProfile.video.width")
	e.errField(e.patch("/v1/transcodeProfiles/720p-h264", tok, `{}`), "updateMask")
	// Stale etag.
	e.errStatus(patch("720p-h264", "enabled", `{"enabled":false,"etag":"`+before.Etag+`"}`, tok), 409, "ABORTED")
	e.status(patch("720p-h264", "enabled", `{"enabled":false,"etag":"`+got.Etag+`"}`, tok), 200)
	if e.profile(tok, "720p-h264").Enabled {
		t.Error("not disabled")
	}
	// Not found, permissions.
	e.errStatus(patch("nope", "enabled", `{}`, tok), 404, "NOT_FOUND")
	e.errStatus(patch("720p-h264", "enabled", `{}`, w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(patch("720p-h264", "enabled", `{}`, ""), 401, "UNAUTHENTICATED")

	// validateOnly.
	cur := e.profile(tok, "720p-h264")
	r := e.patch("/v1/transcodeProfiles/720p-h264?validateOnly=true&updateMask=description", tok, `{"description":"dry"}`)
	if d := decode(e, r, &fractalv1.TranscodeProfile{}); d.Description != "dry" {
		t.Errorf("dry run %v", d)
	}
	if after := e.profile(tok, "720p-h264"); !proto.Equal(cur, after) {
		t.Error("validateOnly wrote")
	}

	// Hardware override: the rule applies to a profile too.
	e.errField(patch("720p-h264", "hardwareAccelerationOverride", `{"hardwareAccelerationOverride":{"mode":"PREFERRED"}}`, tok),
		"transcodeProfile.hardwareAccelerationOverride.hardwareEncode")
	e.status(patch("720p-h264", "hardwareAccelerationOverride", `{"hardwareAccelerationOverride":{"mode":"PREFERRED","hardwareEncode":true}}`, tok), 200)
}

func TestTranscodeProfileEtagAfterRecreate(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken
	old := e.profile(tok, "720p-h264")
	e.status(e.del("/v1/transcodeProfiles/720p-h264?etag="+url.QueryEscape(old.Etag), tok), 200)
	e.clock.Advance(time.Second)
	body := fmt.Sprintf(`{"kind":"VIDEO","video":{"codec":"H264","width":1280,"height":720,"bitrateBps":"%d"}}`, old.Video.BitrateBps)
	e.status(e.createProfile(tok, "720p-h264", body), 200)
	fresh := e.profile(tok, "720p-h264")
	if fresh.Etag == old.Etag {
		t.Fatal("same etag after recreation")
	}
	e.errStatus(e.patch("/v1/transcodeProfiles/720p-h264?updateMask=enabled", tok, `{"enabled":true,"etag":"`+old.Etag+`"}`), 409, "ABORTED")
	e.errStatus(e.del("/v1/transcodeProfiles/720p-h264?etag="+url.QueryEscape(old.Etag), tok), 409, "ABORTED")
	e.status(e.del("/v1/transcodeProfiles/720p-h264?etag="+url.QueryEscape(fresh.Etag), tok), 200)
}

func TestDeleteTranscodeProfile(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken
	p := e.profile(tok, "720p-h264")

	e.errStatus(e.del("/v1/transcodeProfiles/720p-h264", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.del("/v1/transcodeProfiles/720p-h264?etag=stale", tok), 409, "ABORTED")
	e.errStatus(e.del("/v1/transcodeProfiles/nope", tok), 404, "NOT_FOUND")

	// validateOnly keeps it, and the defaults.
	e.status(e.del("/v1/transcodeProfiles/720p-h264?validateOnly=true&etag="+url.QueryEscape(p.Etag), tok), 200)
	e.status(e.get("/v1/transcodeProfiles/720p-h264", tok), 200)
	if got := e.settings(tok).Transcoding.DefaultProfileIds; !slices.Equal(got, seededVideoProfiles) {
		t.Errorf("defaults after a dry run: %v", got)
	}

	before := e.settings(tok)
	e.status(e.del("/v1/transcodeProfiles/720p-h264?etag="+url.QueryEscape(p.Etag), tok), 200)
	e.errStatus(e.get("/v1/transcodeProfiles/720p-h264", tok), 404, "NOT_FOUND")
	after := e.settings(tok)
	without := slices.DeleteFunc(slices.Clone(seededVideoProfiles), func(id string) bool { return id == "720p-h264" })
	if got := after.Transcoding.DefaultProfileIds; !slices.Equal(got, without) {
		t.Errorf("defaults %v", got)
	}
	if after.Etag == before.Etag {
		t.Error("the settings etag did not change with the default lists")
	}
	// A profile that is no default leaves the settings alone.
	e.status(e.createProfile(tok, "extra", videoBody), 200)
	e.status(e.del("/v1/transcodeProfiles/extra", tok), 200)
	if again := e.settings(tok); again.Etag != after.Etag {
		t.Error("the settings changed")
	}
	e.errStatus(e.get("/v1/transcodeProfiles/extra", tok), 404, "NOT_FOUND")
	// The audio default goes too.
	e.status(e.del("/v1/transcodeProfiles/aac-stereo", tok), 200)
	if got := e.settings(tok).Transcoding.DefaultAudioProfileIds; !slices.Equal(got, []string{"aac-surround"}) {
		t.Errorf("audio defaults %v", got)
	}
}
