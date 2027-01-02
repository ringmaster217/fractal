package api

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
)

func (e *authEnv) settings(token string) *fractalv1.Settings {
	e.t.Helper()
	return decode(e, e.get("/v1/settings", token), &fractalv1.Settings{})
}

func (e *authEnv) patchSettings(token, mask, body string) response {
	return e.patch("/v1/settings?updateMask="+url.QueryEscape(mask), token, body)
}

// seededVideoProfiles are the default video profiles of a new server, most of
// them disabled.
var seededVideoProfiles = []string{
	"2160p-h264", "1080p-h264", "720p-h264", "480p-h264",
	"2160p-hevc", "1080p-hevc", "720p-hevc", "480p-hevc",
	"2160p-hevc-hdr", "1080p-hevc-hdr", "720p-hevc-hdr", "480p-hevc-hdr",
	"2160p-av1-hdr", "1080p-av1-hdr", "720p-av1-hdr", "480p-av1-hdr",
}

func TestGetSettingsDefaults(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	got := e.settings(w.owner.AccessToken)

	want := settings.Defaults()
	want.ServerName = "Home"
	want.Transcoding.DefaultProfileIds = slices.Clone(seededVideoProfiles)
	want.Transcoding.DefaultAudioProfileIds = []string{"aac-stereo", "aac-surround"}
	if got.Etag == "" || got.UpdateTime == nil || got.TmdbApiKeySet || got.TmdbApiKeyHint != "" {
		t.Errorf("etag %q, update time %v, key set %v", got.Etag, got.UpdateTime, got.TmdbApiKeySet)
	}
	want.Etag, want.UpdateTime = got.Etag, got.UpdateTime
	if !proto.Equal(got, want) {
		t.Errorf("settings\n%v\nwant\n%v", got, want)
	}

	// The wire form has every sub-message and the documented values.
	var raw map[string]any
	if err := json.Unmarshal(e.get("/v1/settings", w.owner.AccessToken).Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"transcoding", "transcription", "subtitles", "scanning", "imageCache", "auth", "workers", "playback", "trickplay", "markers", "search"} {
		if _, ok := raw[k].(map[string]any); !ok {
			t.Errorf("%s is missing", k)
		}
	}
	if raw["tmdbApiKeySet"] != nil && raw["tmdbApiKeySet"] != false {
		t.Errorf("tmdbApiKeySet %v", raw["tmdbApiKeySet"])
	}
	if raw["playback"].(map[string]any)["sessionIdleTimeout"] != "60s" {
		t.Errorf("playback %v", raw["playback"])
	}

	// Permissions.
	e.errStatus(e.get("/v1/settings", w.member.AccessToken), 403, "PERMISSION_DENIED")
	e.errStatus(e.get("/v1/settings", ""), 401, "UNAUTHENTICATED")
	e.status(e.get("/v1/settings", w.admin.AccessToken), 200)
}

func TestUpdateSettingsNestedMask(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	var told [][]string
	e.cfg.OnChange(func(c settings.Change) { told = append(told, c.Paths) })
	before := e.settings(w.owner.AccessToken)

	// The body also sets fields that the mask does not name.
	r := e.patchSettings(w.owner.AccessToken, "transcoding.hardwareAcceleration.mode", `{
		"serverName": "Ignored",
		"transcoding": {"maxConcurrentJobs": 7, "hardwareAcceleration": {"mode": "PREFERRED", "device": "/dev/dri/renderD128"}}}`)
	got := decode(e, r, &fractalv1.Settings{})
	if got.Transcoding.HardwareAcceleration.Mode != fractalv1.HardwareAccelerationSettings_PREFERRED {
		t.Errorf("mode %v", got.Transcoding.HardwareAcceleration.Mode)
	}
	want := proto.CloneOf(before)
	want.Transcoding.HardwareAcceleration.Mode = fractalv1.HardwareAccelerationSettings_PREFERRED
	want.Etag, want.UpdateTime = got.Etag, got.UpdateTime
	if !proto.Equal(got, want) {
		t.Errorf("more than the mode changed:\n%v\nwant\n%v", got, want)
	}
	if got.Etag == before.Etag {
		t.Error("etag did not change")
	}
	after := e.settings(w.owner.AccessToken)
	if !proto.Equal(after, got) {
		t.Errorf("GET differs from the PATCH response")
	}
	if len(told) != 1 || len(told[0]) != 1 || told[0][0] != "transcoding.hardware_acceleration.mode" {
		t.Errorf("told %v", told)
	}
}

// The walkthrough of spec section 13 masks the leaf fields, so hardware decode
// and encode stay on.
func TestUpdateSettingsHardwareWalkthrough(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	body := `{ "transcoding": { "hardwareAcceleration": { "mode": "PREFERRED",
        "allowedBackends": ["NVENC"], "hardwareCodecs": ["H264"], "allowSoftwareFallback": true } } }`
	mask := "transcoding.hardwareAcceleration.mode,transcoding.hardwareAcceleration.allowedBackends," +
		"transcoding.hardwareAcceleration.hardwareCodecs,transcoding.hardwareAcceleration.allowSoftwareFallback"
	got := decode(e, e.patchSettings(w.owner.AccessToken, mask, body), &fractalv1.Settings{})
	hw := got.Transcoding.HardwareAcceleration
	if hw.Mode != fractalv1.HardwareAccelerationSettings_PREFERRED || !hw.HardwareDecode || !hw.HardwareEncode ||
		len(hw.AllowedBackends) != 1 || len(hw.HardwareCodecs) != 1 || !hw.AllowSoftwareFallback {
		t.Errorf("hardware acceleration %v", hw)
	}
	// The whole sub-message in the mask would turn decode and encode off, which
	// would leave the hardware unused: refused.
	e.errField(e.patchSettings(w.owner.AccessToken, "transcoding.hardwareAcceleration", body), "settings.transcoding.hardwareAcceleration.hardwareEncode")
}

func TestUpdateSettingsReplacesMessage(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	got := decode(e, e.patchSettings(w.owner.AccessToken, "playback", `{"playback":{"maxConcurrentStreamsTotal":3}}`), &fractalv1.Settings{})
	p := got.Playback
	if p.MaxConcurrentStreamsTotal != 3 || p.SessionIdleTimeout.AsDuration() != time.Minute ||
		p.SessionEndTimeout.AsDuration() != 5*time.Minute || p.SessionRetention.AsDuration() != 24*time.Hour {
		t.Errorf("playback %v", p)
	}
	// A message left out of the body altogether is its defaults.
	got = decode(e, e.patchSettings(w.owner.AccessToken, "trickplay", `{}`), &fractalv1.Settings{})
	if !proto.Equal(got.Trickplay, settings.Defaults().Trickplay) {
		t.Errorf("trickplay %v", got.Trickplay)
	}
}

func TestUpdateSettingsErrors(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken
	before := e.settings(tok)

	e.errField(e.patch("/v1/settings", tok, `{"serverName":"x"}`), "updateMask")
	e.errField(e.patchSettings(tok, "nope", `{}`), "updateMask")
	e.errField(e.patchSettings(tok, "transcoding.segmentDuration", `{"transcoding":{"segmentDuration":"0.1s"}}`), "settings.transcoding.segmentDuration")
	e.errField(e.patchSettings(tok, "serverName", `{"serverName":""}`), "settings.serverName")
	e.errField(e.patchSettings(tok, "serverName", `{"serverName":"`+strings.Repeat("x", 101)+`"}`), "settings.serverName")
	e.errField(e.patchSettings(tok, "metadataLanguage", `{"metadataLanguage":"not a tag"}`), "settings.metadataLanguage")
	e.errStatus(e.patchSettings(tok, "serverName", `{"serverName":"New","etag":"stale"}`), 409, "ABORTED")
	e.errStatus(e.patchSettings(tok, "serverName", `{"serverName":"New"}`+`x`), 400, "INVALID_ARGUMENT")
	if after := e.settings(tok); !proto.Equal(before, after) {
		t.Errorf("a refused update changed the settings:\n%v\n%v", before, after)
	}

	// The current etag is accepted.
	e.status(e.patchSettings(tok, "serverName", `{"serverName":"New","etag":"`+before.Etag+`"}`), 200)

	// validateOnly validates fully and writes nothing.
	cur := e.settings(tok)
	r := e.patch("/v1/settings?validateOnly=true&updateMask=search.suggestLimit", tok, `{"search":{"suggestLimit":25}}`)
	if got := decode(e, r, &fractalv1.Settings{}); got.Search.SuggestLimit != 25 {
		t.Errorf("validateOnly result %v", got.Search)
	}
	if after := e.settings(tok); !proto.Equal(cur, after) {
		t.Error("validateOnly wrote")
	}
	e.errField(e.patch("/v1/settings?validateOnly=true&updateMask=search.suggestLimit", tok, `{"search":{"suggestLimit":500}}`), "settings.search.suggestLimit")

	// Permissions.
	e.errStatus(e.patchSettings(w.member.AccessToken, "serverName", `{"serverName":"x"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.patchSettings("", "serverName", `{"serverName":"x"}`), 401, "UNAUTHENTICATED")
}

func TestUpdateSettingsServerName(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	got := decode(e, e.patchSettings(w.owner.AccessToken, "serverName", `{"serverName":"  Basement  "}`), &fractalv1.Settings{})
	if got.ServerName != "Basement" {
		t.Errorf("name %q", got.ServerName)
	}
	info := decode(e, e.get("/v1/serverInfo", ""), &fractalv1.ServerInfo{})
	if info.ServerName != "Basement" {
		t.Errorf("serverInfo name %q", info.ServerName)
	}
	// And the other way: the name that setup wrote is the settings' name, which
	// TestGetSettingsDefaults checks.
}

func TestUpdateSettingsAuth(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	key := e.createKey(w.admin.AccessToken, `{"displayName":"K"}`)
	e.status(e.get("/v1/users/me", key.Secret), 200)
	info := decode(e, e.get("/v1/serverInfo", ""), &fractalv1.ServerInfo{})
	if len(info.SupportedAuthMethods) != 2 {
		t.Fatalf("methods %v", info.SupportedAuthMethods)
	}

	e.status(e.patchSettings(w.owner.AccessToken, "auth.allowApiKeys", `{"auth":{"allowApiKeys":false}}`), 200)
	info = decode(e, e.get("/v1/serverInfo", ""), &fractalv1.ServerInfo{})
	if len(info.SupportedAuthMethods) != 1 || info.SupportedAuthMethods[0] != fractalv1.AuthMethod_PASSWORD {
		t.Errorf("methods %v", info.SupportedAuthMethods)
	}
	if r := e.get("/v1/users/me", key.Secret); r.Code != 401 && r.Code != 403 {
		t.Errorf("an API key still works: %d %s", r.Code, r.body())
	}
	// The password minimum is live too.
	e.status(e.patchSettings(w.owner.AccessToken, "auth.minPasswordLength,auth.allowApiKeys", `{"auth":{"minPasswordLength":20,"allowApiKeys":true}}`), 200)
	e.errStatus(e.post("/v1/users", w.owner.AccessToken, `{"username":"zed","password":"short-password","role":"MEMBER"}`), 400, "INVALID_ARGUMENT")
}

func TestUpdateSettingsDefaultProfiles(t *testing.T) {
	e := newAuthEnv(t, envOptions{})
	w := e.world()
	tok := w.owner.AccessToken
	e.errField(e.patchSettings(tok, "transcoding.defaultProfileIds", `{"transcoding":{"defaultProfileIds":["aac-stereo"]}}`), "settings.transcoding.defaultProfileIds")
	e.errField(e.patchSettings(tok, "transcoding.defaultProfileIds", `{"transcoding":{"defaultProfileIds":["nope"]}}`), "settings.transcoding.defaultProfileIds")
	e.errField(e.patchSettings(tok, "transcoding.defaultAudioProfileIds", `{"transcoding":{"defaultAudioProfileIds":["720p-h264"]}}`), "settings.transcoding.defaultAudioProfileIds")
	e.errField(e.patchSettings(tok, "transcoding.defaultProfileIds", `{"transcoding":{"defaultProfileIds":["720p-h264","720p-h264"]}}`), "settings.transcoding.defaultProfileIds")
	got := decode(e, e.patchSettings(tok, "transcoding.defaultProfileIds", `{"transcoding":{"defaultProfileIds":["480p-h264"]}}`), &fractalv1.Settings{})
	if strings.Join(got.Transcoding.DefaultProfileIds, ",") != "480p-h264" {
		t.Errorf("ids %v", got.Transcoding.DefaultProfileIds)
	}
}

// The TMDB key is accepted and counted, and never shown or logged.
func TestTMDBKeyNeverShown(t *testing.T) {
	var logs bytes.Buffer
	e := newAuthEnv(t, envOptions{log: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	w := e.world()
	tok := w.owner.AccessToken
	const key = "tmdb-SECRET-0123456789abcdef"

	var bodies []string
	note := func(r response) response {
		bodies = append(bodies, r.body())
		return r
	}
	set := note(e.patchSettings(tok, "tmdbApiKey", `{"tmdbApiKey":"`+key+`"}`))
	got := decode(e, set, &fractalv1.Settings{})
	if !got.TmdbApiKeySet || got.TmdbApiKeyHint != "…cdef" || got.TmdbApiKey != "" {
		t.Errorf("after setting: %v %q %q", got.TmdbApiKeySet, got.TmdbApiKeyHint, got.TmdbApiKey)
	}
	if e.cfg.TMDBAPIKey() != key {
		t.Errorf("TMDBAPIKey() = %q", e.cfg.TMDBAPIKey())
	}
	g := decode(e, note(e.get("/v1/settings", tok)), &fractalv1.Settings{})
	if !g.TmdbApiKeySet || g.TmdbApiKeyHint != "…cdef" {
		t.Errorf("GET: %v %q", g.TmdbApiKeySet, g.TmdbApiKeyHint)
	}
	note(e.patch("/v1/settings?validateOnly=true&updateMask=tmdbApiKey", tok, `{"tmdbApiKey":"`+key+`-other"}`))
	note(e.patchSettings(tok, "tmdbApiKey,transcoding.segmentDuration", `{"tmdbApiKey":"`+key+`","transcoding":{"segmentDuration":"0.1s"}}`))
	note(e.get("/v1/transcodeProfiles", tok))
	note(e.get("/v1/serverInfo", ""))
	for _, b := range bodies {
		if strings.Contains(b, "SECRET") || strings.Contains(b, "tmdbApiKey\":\"") && strings.Contains(b, key) {
			t.Errorf("the key is in a response: %s", b)
		}
	}
	// The log is connected: it holds the requests.
	if logs.Len() == 0 || !strings.Contains(logs.String(), "settings") {
		t.Fatalf("the log is empty or not connected: %q", logs.String())
	}
	if strings.Contains(logs.String(), "SECRET") || strings.Contains(logs.String(), key) {
		t.Errorf("the key is in the log:\n%s", logs.String())
	}
	var value string
	if err := e.db.Reader().QueryRowContext(t.Context(), "SELECT value FROM settings").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(value, "SECRET") {
		t.Errorf("the key is in the value column: %s", value)
	}
	if got := e.count("SELECT count(*) FROM settings WHERE tmdb_api_key = ?", key); got != 1 {
		t.Errorf("the key is not kept: %d", got)
	}

	// An empty value with the mask clears it.
	cleared := decode(e, e.patchSettings(tok, "tmdbApiKey", `{}`), &fractalv1.Settings{})
	if cleared.TmdbApiKeySet || cleared.TmdbApiKeyHint != "" || e.cfg.TMDBAPIKey() != "" {
		t.Errorf("after clearing: %v %q", cleared.TmdbApiKeySet, cleared.TmdbApiKeyHint)
	}
	// A key that is not text is refused without being quoted.
	r := e.patchSettings(tok, "tmdbApiKey", `{"tmdbApiKey":"has a space SECRET"}`)
	e.status(r, 400)
	if strings.Contains(r.body(), "SECRET") {
		t.Errorf("the error quotes the key: %s", r.body())
	}
}
