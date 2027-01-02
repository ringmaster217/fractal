package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

type manifest struct {
	Profiles string `xml:"profiles,attr"`
	Duration string `xml:"mediaPresentationDuration,attr"`
	Sets     []struct {
		Type      string `xml:"contentType,attr"`
		Lang      string `xml:"lang,attr"`
		Label     string `xml:"Label"`
		Essential []struct {
			Scheme string `xml:"schemeIdUri,attr"`
			Value  string `xml:"value,attr"`
		} `xml:"EssentialProperty"`
		Role struct {
			Value string `xml:"value,attr"`
		} `xml:"Role"`
		Representations []struct {
			ID     string `xml:"id,attr"`
			Codecs string `xml:"codecs,attr"`
		} `xml:"Representation"`
	} `xml:"Period>AdaptationSet"`
}

// outline is a set as "type lang role: id=codecs, ...".
func (m manifest) outline() []string {
	var out []string
	for _, s := range m.Sets {
		var reps []string
		for _, r := range s.Representations {
			codec, _, _ := strings.Cut(r.Codecs, ".")
			reps = append(reps, r.ID+"="+codec)
		}
		head := s.Type
		if s.Lang != "" {
			head += " " + s.Lang + " " + s.Role.Value
		}
		out = append(out, head+": "+strings.Join(reps, ", "))
	}
	return out
}

// reply is a response whose body has been read.
type reply struct {
	StatusCode int
	Header     http.Header
}

// get fetches a path without the user's token.
func (s *workerServer) get(path string, header ...string) (reply, []byte) {
	s.t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.url+path, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		s.t.Fatal(err)
	}
	return reply{res.StatusCode, res.Header}, body
}

// stream starts a playback session for a movie.
func (s *workerServer) stream(movie string) *fractalv1.CreatePlaybackSessionResponse {
	s.t.Helper()
	out := &fractalv1.CreatePlaybackSessionResponse{}
	s.call("POST", "/v1/movies/"+movie+":createPlaybackSession", `{"deviceName":"Test"}`, out)
	return out
}

// checkSchema validates a manifest against the DASH schema, which make
// downloads.
func checkSchema(t *testing.T, body []byte) {
	t.Helper()
	schemas, err := filepath.Glob("../../bin/tools/dash-*/DASH-MPD.xsd")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("xmllint"); err != nil || len(schemas) == 0 {
		t.Log("not checked against the schema: it needs xmllint and 'make dash-schema'")
		return
	}
	file := filepath.Join(t.TempDir(), "manifest.mpd")
	if err := os.WriteFile(file, body, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(context.Background(), "xmllint", "--nonet", "--noout", "--schema", schemas[0], file).CombinedOutput()
	if err != nil {
		t.Errorf("the manifest is not valid: %v\n%s\n%s", err, out, body)
	}
}

// manifest fetches, checks and reads the manifest of a session.
func (s *workerServer) manifest(session *fractalv1.CreatePlaybackSessionResponse) (manifest, []byte) {
	s.t.Helper()
	res, body := s.get(session.ManifestUrl)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/dash+xml" ||
		res.Header.Get("Cache-Control") != "private, max-age=60, must-revalidate" || res.Header.Get("ETag") == "" ||
		res.Header.Get("Last-Modified") == "" {
		s.t.Fatalf("manifest: %d %v %s", res.StatusCode, res.Header, body)
	}
	if again, _ := s.get(session.ManifestUrl, "If-None-Match", res.Header.Get("ETag")); again.StatusCode != http.StatusNotModified {
		s.t.Errorf("conditional manifest: %d", again.StatusCode)
	}
	var out manifest
	if err := xml.Unmarshal(body, &out); err != nil {
		s.t.Fatalf("%v: %s", err, body)
	}
	checkSchema(s.t, body)
	return out, body
}

// play decodes every stream of a manifest URL with ffmpeg and returns their
// codecs, and fails if any of it cannot be read.
func (s *workerServer) play(session *fractalv1.CreatePlaybackSessionResponse, seconds float64) []string {
	s.t.Helper()
	source := s.url + session.ManifestUrl
	var codecs []string
	// Every picture of every rung, and none twice: the clips have 24 a second.
	for _, stream := range probe(s.t, "-count_packets", "-show_streams", source).Streams {
		codecs = append(codecs, stream.Codec)
		if stream.Width > 0 && stream.Packets != strconv.Itoa(int(seconds*24)) {
			s.t.Errorf("%s: %s pictures in %v seconds", stream.Codec, stream.Packets, seconds)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	frames := filepath.Join(s.t.TempDir(), "progress")
	out, err := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-xerror", "-progress", frames, "-i", source,
		"-map", "0", "-f", "null", "-").CombinedOutput()
	if err != nil {
		s.t.Fatalf("playing: %v\n%s", err, out)
	}
	progress, err := os.ReadFile(frames)
	if err != nil {
		s.t.Fatal(err)
	}
	var played time.Duration
	for line := range strings.Lines(string(progress)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "out_time_us="); ok {
			if d, err := time.ParseDuration(v + "us"); err == nil {
				played = d
			}
		}
	}
	if d := played.Seconds() - seconds; d < -0.3 || d > 0.3 {
		s.t.Errorf("played %v of %v seconds", played, seconds)
	}
	slices.Sort(codecs)
	return codecs
}

// checkSegments fetches pieces of the media the way a player does.
func (s *workerServer) checkSegments(movie string, session *fractalv1.CreatePlaybackSessionResponse, body []byte) {
	s.t.Helper()
	token := url.QueryEscape(session.Token)
	base := "/v1/movies/" + movie + "/dash/"
	segment := base + "h264/seg-00001.m4s?token=" + token
	res, whole := s.get(segment)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "video/iso.segment" ||
		res.Header.Get("Cache-Control") != "private, max-age=31536000, immutable" || res.Header.Get("Accept-Ranges") != "bytes" ||
		res.Header.Get("ETag") == "" || res.Header.Get("Last-Modified") == "" || len(whole) == 0 {
		s.t.Fatalf("segment: %d %v", res.StatusCode, res.Header)
	}
	head, err := http.Head(s.url + segment) //nolint:noctx // A test against its own server.
	if err != nil {
		s.t.Fatal(err)
	}
	_ = head.Body.Close()
	if head.StatusCode != 200 || head.ContentLength != int64(len(whole)) {
		s.t.Errorf("HEAD: %d %d", head.StatusCode, head.ContentLength)
	}
	res, part := s.get(segment, "Range", "bytes=4-7")
	if res.StatusCode != http.StatusPartialContent || string(part) != "styp" && string(part) != string(whole[4:8]) ||
		!strings.HasPrefix(res.Header.Get("Content-Range"), "bytes 4-7/") {
		s.t.Errorf("range: %d %q %v", res.StatusCode, part, res.Header)
	}
	if res, _ := s.get(segment, "Range", "bytes=99999999-"); res.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		s.t.Errorf("unsatisfiable range: %d", res.StatusCode)
	}
	etag, modified := s.header(segment, "ETag"), s.header(segment, "Last-Modified")
	for _, condition := range [][]string{{"If-None-Match", etag}, {"If-Modified-Since", modified}} {
		if res, _ := s.get(segment, condition...); res.StatusCode != http.StatusNotModified {
			s.t.Errorf("%s: %d", condition[0], res.StatusCode)
		}
	}
	if res, b := s.get(base + "h264/init.mp4?token=" + token); res.StatusCode != 200 || res.Header.Get("Content-Type") != "video/mp4" ||
		len(b) == 0 {
		s.t.Errorf("init: %d %v", res.StatusCode, res.Header)
	}
	if !strings.Contains(string(body), "token="+token) {
		s.t.Errorf("the token is not passed on:\n%s", body)
	}
	// With the user's own token nothing is added to the addresses.
	res, plain := s.get(base+"manifest.mpd", "Authorization", "Bearer "+s.token)
	if res.StatusCode != 200 || strings.Contains(string(plain), "token=") {
		s.t.Errorf("manifest with a bearer token: %d %s", res.StatusCode, plain)
	}

	for path, want := range map[string]int{
		"h264/":                  404,
		"h264":                   404,
		"h264/seg-99999.m4s":     404,
		"h264/index.m3u8":        404,
		"nothing/init.mp4":       404,
		"../h264/init.mp4":       403,
		"h264/../../x.mp4":       403,
		"h264/%2e%2e/init.mp4":   403,
		"%2Fetc%2Fpasswd":        403,
		"..%2F..%2Fetc%2Fpasswd": 403,
		"h264//init.mp4":         403,
		"h264%5C..%5Cinit.mp4":   403,
	} {
		if res, b := s.get(base + path + "?token=" + token); res.StatusCode != want || len(b) != 0 {
			s.t.Errorf("%s: %d %q, want %d", path, res.StatusCode, b, want)
		}
	}
	if res, _ := s.get(base + "h264/init.mp4"); res.StatusCode != http.StatusUnauthorized {
		s.t.Errorf("no token: %d", res.StatusCode)
	}
	if res, _ := s.get("/v1/episodes/"+movie+"/dash/manifest.mpd", "Authorization", "Bearer "+s.token); res.StatusCode != 404 {
		s.t.Errorf("a film as an episode: %d", res.StatusCode)
	}
	if res, _ := s.get("/v1/movies/m_none/dash/manifest.mpd", "Authorization", "Bearer "+s.token); res.StatusCode != 404 {
		s.t.Errorf("an unknown film: %d", res.StatusCode)
	}

	// A link out of the item's directory is not followed.
	secret := filepath.Join(s.t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	link := filepath.Join(s.output, movie, "h264", "seg-90000.m4s")
	if err := os.Symlink(secret, link); err != nil {
		s.t.Fatal(err)
	}
	if res, b := s.get(base + "h264/seg-90000.m4s?token=" + token); res.StatusCode != http.StatusForbidden || len(b) != 0 {
		s.t.Errorf("a link out: %d %q", res.StatusCode, b)
	}
	if err := os.Remove(link); err != nil {
		s.t.Fatal(err)
	}
}

func (s *workerServer) header(path, name string) string {
	s.t.Helper()
	res, _ := s.get(path)
	return res.Header.Get(name)
}

// Both audio profiles of a new server, of a source with a stereo and a 5.1
// track. Surround is a set of its own, which a player does not switch to by
// bandwidth.
func TestSurroundSound(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	s := startWorkerServer(t, 1, func(dir string) {
		mediatest.Clip(t, filepath.Join(dir, "Loud (2002).mkv"), mediatest.Options{
			Seconds: 3, Audio: []mediatest.Audio{{Language: "eng"}, {Language: "jpn", Channels: 6}},
		})
	})
	p := s.encode(s.movies[0], "aac-stereo", "aac-surround").Playback
	var made []string
	for _, a := range p.AudioRenditions {
		made = append(made, fmt.Sprintf("%s %s %d %s", a.ProfileId, a.LanguageCode, a.Channels, a.DisplayLabel))
	}
	slices.Sort(made)
	if want := []string{
		"aac-stereo en 2 English", "aac-stereo ja 2 Japanese", "aac-surround ja 6 Japanese 5.1",
	}; !slices.Equal(made, want) {
		t.Errorf("made %q", made)
	}
	got, body := s.manifest(s.stream(s.movies[0]))
	if want := []string{
		"audio en main: aac-stereo-a1=mp4a", "audio ja main: aac-stereo-a2=mp4a", "audio ja main: aac-surround-a2=mp4a",
	}; !slices.Equal(got.outline(), want) {
		t.Errorf("manifest: %q\n%s", got.outline(), body)
	}
}
