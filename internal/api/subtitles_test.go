package api

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

const arrivalSRT = "1\n00:00:12,340 --> 00:00:15,120\nLouise?\n\n2\n00:00:20,000 --> 00:00:22,000\nÀ côté.\n"

// upload sends a multipart upload.
func (e *authEnv) upload(path, token, metadata string, file []byte) response {
	e.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="metadata"`}, "Content-Type": {"application/json"},
	})
	if err == nil {
		_, err = io.WriteString(part, metadata)
	}
	if err == nil && file != nil {
		part, err = w.CreateFormFile("file", "a.srt")
		if err == nil {
			_, err = part.Write(file)
		}
	}
	if err != nil || w.Close() != nil {
		e.t.Fatal(err)
	}
	return e.send("POST", path, token, body.String(), map[string]string{"Content-Type": w.FormDataContentType()})
}

func (e *authEnv) track(r response) *fractalv1.SubtitleTrack {
	e.t.Helper()
	return decode(e, r, &fractalv1.SubtitleTrack{})
}

func (e *authEnv) tracks(token, path string) []*fractalv1.SubtitleTrack {
	e.t.Helper()
	return decode(e, e.get(path+"/subtitles", token), &fractalv1.ListSubtitleTracksResponse{}).Subtitles
}

// describeTracks is each track as "lang origin format label flags".
func describeTracks(tracks []*fractalv1.SubtitleTrack) []string {
	var out []string
	for _, t := range tracks {
		s := t.LanguageCode + " " + t.Origin.String() + " " + t.Format.String() + " " + t.DisplayLabel
		if t.IsDefault {
			s += " default"
		}
		if t.IsForced {
			s += " forced"
		}
		if t.IsHearingImpaired {
			s += " sdh"
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

// violation is the reason of the first field violation of an error.
func violation(t *testing.T, r response) (field, reason, message string) {
	t.Helper()
	var body struct {
		Error struct {
			Message string
			Details []struct {
				FieldViolations []struct{ Field, Reason string }
			}
		}
	}
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, d := range body.Error.Details {
		for _, v := range d.FieldViolations {
			return v.Field, v.Reason, body.Error.Message
		}
	}
	return "", "", body.Error.Message
}

func TestSubtitleTracks(t *testing.T) {
	// The fake sources: one that answers, and redirects to a refused address.
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good.srt":
			_, _ = io.WriteString(w, arrivalSRT)
		case "/redirect":
			http.Redirect(w, r, "/good.srt", http.StatusFound)
		case "/inward":
			http.Redirect(w, r, "http://127.0.0.2:1/good.srt", http.StatusFound)
		case "/file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/huge":
			_, _ = w.Write(bytes.Repeat([]byte("a"), 2<<20+1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer source.Close()
	e := newCatalogEnvWith(t, envOptions{allowFetch: func(a netip.Addr) bool { return a == netip.MustParseAddr("127.0.0.1") }})
	e.file("films/Arrival (2016).mkv", "a")
	e.file("other/Heat (1995).mkv", "h")
	e.file("shows/Severance/Season 01/Severance S01E01.mkv", "s")
	e.library("films", "MOVIES", "films")
	e.library("other", "MOVIES", "other")
	e.library("shows", "TV_SHOWS", "shows")
	for _, id := range []string{"films", "other", "shows"} {
		e.scan(id)
	}
	movie := e.items("films")["Arrival (2016).mkv"]
	heat := e.items("other")["Heat (1995).mkv"]
	episode := e.items("shows")["Severance S01E01.mkv"]
	path := "/v1/movies/" + movie
	tracks := path + "/subtitles"

	// Encodings come out as UTF-8.
	encode := func(enc encoding.Encoding, text string) []byte {
		t.Helper()
		b, err := enc.NewEncoder().Bytes([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	chinese := "1\n00:00:01,000 --> 00:00:02,000\n我们是在中国认识的。\n"
	for _, c := range []struct {
		lang, encoding, want string
		file                 []byte
	}{
		{"fr", "windows-1252", "À côté.", encode(charmap.Windows1252, arrivalSRT)},
		{"de", "UTF-16LE", "À côté.", encode(unicode.UTF16(unicode.LittleEndian, unicode.UseBOM), arrivalSRT)},
		{"zh", "GB18030", "我们是在中国认识的。", encode(simplifiedchinese.GB18030, chinese)},
	} {
		got := e.track(e.upload(tracks, e.token, `{"languageCode":"`+c.lang+`"}`, c.file))
		if got.CharacterEncoding != c.encoding || got.Format != fractalv1.SubtitleTrack_SRT ||
			got.Origin != fractalv1.SubtitleTrack_UPLOADED || got.SizeBytes != int64(len(c.file)) {
			t.Errorf("%s: %v", c.lang, got)
		}
		if text := e.get(got.ContentPath, e.token).body(); !strings.HasPrefix(text, "WEBVTT\n") || !strings.Contains(text, c.want) {
			t.Errorf("%s: %q", c.lang, text)
		}
		if raw := e.get(got.ContentPath+"?format=ORIGINAL", e.token); raw.Body.String() != string(c.file) ||
			raw.Header().Get("Content-Disposition") != "attachment" || raw.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: the file was changed: %v", c.lang, raw.Header())
		}
		e.status(e.del(tracks+"/"+got.Id, e.token), 200)
	}

	// Inline, by URL and as a file.
	got := e.track(e.post(tracks, e.token, `{"languageCode":"EN","isDefault":true,"content":`+quoted(arrivalSRT)+`}`))
	if got.LanguageCode != "en" || got.DisplayLabel != "English" || !got.IsDefault || !got.Enabled || got.GetMovieId() != movie ||
		got.CueCount != 2 || got.FirstCueTime.AsDuration().Milliseconds() != 12340 || got.LastCueTime.AsDuration().Seconds() != 22 ||
		got.ContentPath != tracks+"/"+got.Id+"/content" || got.UploadedByUserId == "" || got.Etag == "" ||
		got.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || got.Timing.RateFactor != 1 {
		t.Fatalf("uploaded: %v", got)
	}
	fetched := e.track(e.post(tracks, e.token, `{"languageCode":"en","isHearingImpaired":true,"isDefault":true,
		"sourceUri":"`+source.URL+`/redirect"}`))
	if fetched.DisplayLabel != "English (SDH)" || !fetched.IsDefault {
		t.Errorf("fetched: %v", fetched)
	}
	// One default per language.
	if now := e.track(e.get(tracks+"/"+got.Id, e.token)); now.IsDefault || now.Etag == got.Etag {
		t.Errorf("two defaults: %v", now)
	}
	got = e.track(e.get(tracks+"/"+got.Id, e.token))
	// An episode's tracks are its own.
	other := e.track(e.upload("/v1/episodes/"+episode+"/subtitles", e.token, `{"languageCode":"en"}`, []byte(arrivalSRT)))
	if other.GetEpisodeId() != episode || !strings.HasPrefix(other.ContentPath, "/v1/episodes/"+episode) {
		t.Errorf("episode: %v", other)
	}
	if p := decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{}).Playback; p.SubtitleTrackCount != 2 {
		t.Errorf("count: %d", p.SubtitleTrackCount)
	}

	page := decode(e.authEnv, e.get(tracks+"?pageSize=1", e.token), &fractalv1.ListSubtitleTracksResponse{})
	if len(page.Subtitles) != 1 || page.GetTotalSize() != 2 || page.NextPageToken == "" {
		t.Fatalf("page: %v", page)
	}
	rest := decode(e.authEnv, e.get(tracks+"?pageSize=1&pageToken="+page.NextPageToken, e.token), &fractalv1.ListSubtitleTracksResponse{})
	if len(rest.Subtitles) != 1 || rest.Subtitles[0].Id == page.Subtitles[0].Id || rest.NextPageToken != "" {
		t.Errorf("second page: %v", rest)
	}
	e.errStatus(e.get("/v1/episodes/"+episode+"/subtitles?pageSize=1&pageToken="+page.NextPageToken, e.token), 400, "INVALID_ARGUMENT")

	// Timing moves what is served and leaves the file alone.
	one := tracks + "/" + got.Id
	content := func(query string) string {
		t.Helper()
		r := e.get(one+"/content"+query, e.token)
		e.status(r, 200)
		return r.body()
	}
	file := func() string {
		t.Helper()
		r := e.get(one+"/content?format=ORIGINAL", e.token)
		e.status(r, 200)
		return r.Body.String()
	}
	stored := file()
	moved := e.track(e.patch(one+"?updateMask=timing.offset", e.token, `{"timing":{"offset":"-2.500s"}}`))
	if moved.SyncState != fractalv1.SubtitleTrack_MANUAL || moved.Timing.Offset.AsDuration().Milliseconds() != -2500 {
		t.Errorf("moved: %v", moved)
	}
	if text := content(""); !strings.Contains(text, "00:00:09.840 --> 00:00:12.620\nLouise?") {
		t.Errorf("moved: %q", text)
	}
	if text := content("?format=SRT"); !strings.Contains(text, "00:00:09,840 --> 00:00:12,620") {
		t.Errorf("SRT: %q", text)
	}
	if text := content("?applyTiming=false"); !strings.Contains(text, "00:00:12.340 -->") {
		t.Errorf("unmoved: %q", text)
	}
	if file() != stored || stored != arrivalSRT {
		t.Error("the stored file changed")
	}
	reset := e.track(e.post(one+":resetTiming", e.token, `{}`))
	if reset.SyncState != fractalv1.SubtitleTrack_UNADJUSTED || reset.Timing.Offset.AsDuration() != 0 {
		t.Errorf("reset: %v", reset)
	}

	// Updates.
	changed := e.track(e.patch(one+"?updateMask=displayLabel,languageCode,isForced,enabled", e.token,
		`{"displayLabel":"Signs","languageCode":"pt-br","isForced":true,"enabled":false,"etag":`+quoted(reset.Etag)+`}`))
	if changed.DisplayLabel != "Signs" || changed.LanguageCode != "pt-BR" || !changed.IsForced || changed.Enabled {
		t.Errorf("changed: %v", changed)
	}
	if p := decode(e.authEnv, e.get(path, e.token), &fractalv1.Movie{}).Playback; p.SubtitleTrackCount != 1 {
		t.Errorf("a disabled track counts: %d", p.SubtitleTrackCount)
	}
	if plain := e.track(e.patch(one+"?updateMask=displayLabel", e.token, `{}`)); plain.DisplayLabel != "Brazilian Portuguese (Forced)" {
		t.Errorf("label: %q", plain.DisplayLabel)
	}
	e.errStatus(e.patch(one+"?updateMask=enabled", e.token, `{"etag":`+quoted(reset.Etag)+`}`), 409, "ABORTED")
	for body, mask := range map[string]string{
		`{"languageCode":"not a tag"}`:     "languageCode",
		`{}`:                               "",
		`{"timing":{"offset":"90000s"}}`:   "timing",
		`{"timing":{"rateFactor":3}}`:      "timing.rateFactor",
		`{"timing":{"anchorTime":"-1s"}}`:  "timing.anchorTime",
		`{"displayLabel":"a\nb"}`:          "displayLabel",
		`{"sourceFilePath":"/etc/passwd"}`: "nothing",
	} {
		e.errStatus(e.patch(one+"?updateMask="+mask, e.token, body), 400, "INVALID_ARGUMENT")
	}

	// Refused files.
	bad := e.post(tracks, e.token, `{"languageCode":"en","content":"1\n00:00:01,000 --> 00:00:02,000\nok\n\n2\n00:00:xx --> 1\n"}`)
	e.errStatus(bad, 400, "INVALID_ARGUMENT")
	if field, _, message := violation(t, bad); field != "content" || !strings.Contains(message, "line 6") {
		t.Errorf("line: %s %s", field, message)
	}
	for _, file := range [][]byte{[]byte("PG\x00\x00\x00\x00\x00"), []byte("\x00\x00\x01\xba\x44\x00"), []byte("Just some words.")} {
		r := e.upload(tracks, e.token, `{"languageCode":"en"}`, file)
		e.errStatus(r, 400, "INVALID_ARGUMENT")
		if field, reason, _ := violation(t, r); field != "file" || reason != "UNSUPPORTED_FORMAT" {
			t.Errorf("%q: %s %s", file, field, reason)
		}
	}
	for name, body := range map[string]string{
		"no language": `{"content":` + quoted(arrivalSRT) + `}`,
		"bad tag":     `{"languageCode":"??","content":` + quoted(arrivalSRT) + `}`,
		"no source":   `{"languageCode":"en"}`,
		"too large":   `{"languageCode":"en","content":"` + strings.Repeat("a", 2<<20+1) + `"}`,
		"not found":   `{"languageCode":"en","sourceUri":"` + source.URL + `/absent"}`,
		"inward":      `{"languageCode":"en","sourceUri":"` + source.URL + `/inward"}`,
		"to a file":   `{"languageCode":"en","sourceUri":"` + source.URL + `/file"}`,
		"huge":        `{"languageCode":"en","sourceUri":"` + source.URL + `/huge"}`,
		"other host":  `{"languageCode":"en","sourceUri":"http://10.0.0.1/a.srt"}`,
		"a file":      `{"languageCode":"en","sourceUri":"file:///etc/passwd"}`,
		"ftp":         `{"languageCode":"en","sourceUri":"ftp://example.com/a.srt"}`,
		"unknown":     `{"languageCode":"en","contents":"x"}`,
	} {
		if r := e.post(tracks, e.token, body); r.Code != 400 {
			t.Errorf("%s: %d %s", name, r.Code, r.body())
		}
	}
	e.errStatus(e.upload(tracks, e.token, `{"languageCode":"en"}`, nil), 400, "INVALID_ARGUMENT")
	e.errStatus(e.upload(tracks, e.token, `{"languageCode":"en","content":"x"}`, []byte(arrivalSRT)), 400, "INVALID_ARGUMENT")
	e.errStatus(e.upload(tracks, e.token, `{"languageCode":`, []byte(arrivalSRT)), 400, "INVALID_ARGUMENT")
	if n := e.count("SELECT count(*) FROM subtitle_tracks WHERE item_id = ?", movie); n != 2 {
		t.Errorf("%d tracks after the refusals", n)
	}
	// A delivery path answers with a status and no body.
	e.status(e.get(one+"/content?format=XML", e.token), 400)
	e.status(e.get(one+"/content?applyTiming=perhaps", e.token), 400)

	// Who may do what.
	w := e.createUser(e.token, "max", "MEMBER")
	member := e.signInAs("max").AccessToken
	e.status(e.get(tracks, member), 200)
	e.status(e.get(one, member), 200)
	e.status(e.get(one+"/content", member), 200)
	e.errStatus(e.post(tracks, member, `{"languageCode":"en","content":"x"}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.patch(one+"?updateMask=enabled", member, `{"enabled":true}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.del(one, member), 403, "PERMISSION_DENIED")
	e.errStatus(e.post(one+":resetTiming", member, `{}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.post(path+":extractEmbeddedSubtitles", member, `{}`), 403, "PERMISSION_DENIED")
	e.errStatus(e.get(tracks, ""), 401, "UNAUTHENTICATED")
	e.status(e.get(one+"/content", ""), 401)
	// A library out of sight is not there.
	e.status(e.patch("/v1/users/"+w.Id+"?updateMask=libraryIds", e.token, `{"libraryIds":["other"]}`), 200)
	member = e.signInAs("max").AccessToken
	e.errStatus(e.get(tracks, member), 404, "NOT_FOUND")
	e.errStatus(e.get(one, member), 404, "NOT_FOUND")
	e.status(e.get(one+"/content", member), 404)
	e.status(e.get("/v1/movies/"+heat+"/subtitles", member), 200)

	// What is not there.
	e.errStatus(e.get(tracks+"/sub_none", e.token), 404, "NOT_FOUND")
	e.errStatus(e.del(tracks+"/sub_none", e.token), 404, "NOT_FOUND")
	e.errStatus(e.post(tracks+"/sub_none:resetTiming", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.patch(tracks+"/sub_none?updateMask=enabled", e.token, `{}`), 404, "NOT_FOUND")
	e.status(e.get(tracks+"/sub_none/content", e.token), 404)
	e.errStatus(e.get("/v1/movies/m_none/subtitles", e.token), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/movies/"+episode+"/subtitles", e.token), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/episodes/"+movie+"/subtitles", e.token, `{"languageCode":"en","content":"x"}`), 404, "NOT_FOUND")
	e.errStatus(e.get("/v1/movies/"+heat+"/subtitles/"+got.Id, e.token), 404, "NOT_FOUND")
	e.status(e.get("/v1/movies/"+heat+"/subtitles/"+got.Id+"/content", e.token), 404)

	// Subscribers hear of the item.
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	ws, status := subscribe(t, srv, "topics=movies/"+movie, e.token)
	if ws == nil {
		t.Fatalf("refused: %d", status)
	}
	ws.expect("ACK", "")
	e.status(e.del(one+"?etag="+e.track(e.get(one, e.token)).Etag, e.token), 200)
	ws.expect("RESOURCE_UPDATED", "movies/"+movie)
	e.errStatus(e.get(one, e.token), 404, "NOT_FOUND")

	// The files go with their items.
	stored2 := e.count("SELECT count(*) FROM subtitle_tracks")
	e.status(e.del(path, e.token), 200)
	if n := e.count("SELECT count(*) FROM subtitle_tracks"); n != stored2-1 {
		t.Errorf("tracks left: %d of %d", n, stored2)
	}

	// Without the test's allowance, the server's own network is out of reach.
	strict := newCatalogEnv(t)
	strict.file("films/Arrival (2016).mkv", "a")
	strict.library("films", "MOVIES", "films")
	strict.scan("films")
	to := "/v1/movies/" + strict.items("films")["Arrival (2016).mkv"] + "/subtitles"
	for _, uri := range []string{source.URL + "/good.srt", strings.Replace(source.URL, "127.0.0.1", "localhost", 1) + "/good.srt"} {
		r := strict.post(to, strict.token, `{"languageCode":"en","sourceUri":"`+uri+`"}`)
		strict.errStatus(r, 400, "INVALID_ARGUMENT")
		if field, _, message := violation(t, r); field != "sourceUri" || !strings.Contains(message, "private") {
			t.Errorf("%s: %s %s", uri, field, message)
		}
	}
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// Tracks come from what a scan finds in and beside the files.
func TestSubtitleIngest(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	root := t.TempDir()
	films := filepath.Join(root, "films")
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(films, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(films, 0o755); err != nil {
		t.Fatal(err)
	}
	srt := "1\n00:00:00,500 --> 00:00:01,500\nInside the file.\n"
	mediatest.Clip(t, filepath.Join(films, "Arrival (2016).mkv"), mediatest.Options{Seconds: 2, Subtitle: srt})
	mediatest.Clip(t, filepath.Join(films, "Arrival 2 (2020).mp4"), mediatest.Options{Seconds: 2, Subtitle: srt})
	write("Arrival (2016).fr.forced.srt", arrivalSRT)
	write("Arrival (2016).en.sdh.ass", "[Events]\nFormat: Start, End, Text\nDialogue: 0:00:01.00,0:00:02.00,Beside it.\n")
	write("Arrival (2016).de.srt", "nothing of the kind\n")
	write("Arrival 2 (2020).srt", arrivalSRT)
	write("Unrelated.srt", arrivalSRT)

	e := &catalogEnv{authEnv: newAuthEnv(t, envOptions{browseRoots: []string{root}}), root: root}
	e.token = e.setup().AccessToken
	e.library("films", "MOVIES", "films")
	_, meta := e.scan("films")
	if meta.SubtitlesImported != 3 || meta.SubtitlesExtracted != 2 ||
		meta.ExtractionVideosTotal != 2 || meta.ExtractionVideosProcessed != 2 {
		t.Fatalf("scanned: %v", meta)
	}
	items := e.items("films")
	first, second := "/v1/movies/"+items["Arrival (2016).mkv"], "/v1/movies/"+items["Arrival 2 (2020).mp4"]
	want := []string{
		"en EMBEDDED SRT English",
		"en SIDECAR ASS English (SDH) sdh",
		"fr SIDECAR SRT French (Forced) forced",
	}
	if got := describeTracks(e.tracks(e.token, first)); !slices.Equal(got, want) {
		t.Errorf("tracks: %q", got)
	}
	if got := describeTracks(e.tracks(e.token, second)); !slices.Equal(got, []string{"en EMBEDDED SRT English default", "und SIDECAR SRT Unknown language"}) {
		t.Errorf("tracks of the second: %q", got)
	}
	movie := decode(e.authEnv, e.get(first, e.token), &fractalv1.Movie{})
	if movie.Playback.SubtitleTrackCount != 3 || len(movie.Source.Subtitles) != 1 ||
		movie.Source.Subtitles[0].ExtractionState != fractalv1.SubtitleStream_EXTRACTED {
		t.Errorf("movie: %v %v", movie.Playback, movie.Source.Subtitles)
	}
	byOrigin := func(origin fractalv1.SubtitleTrack_Origin, lang string) *fractalv1.SubtitleTrack {
		t.Helper()
		for _, track := range e.tracks(e.token, first) {
			if track.Origin == origin && track.LanguageCode == lang {
				return track
			}
		}
		return nil
	}
	embedded := byOrigin(fractalv1.SubtitleTrack_EMBEDDED, "en")
	if text := e.get(embedded.ContentPath, e.token).body(); !strings.Contains(text, "00:00:00.500 --> 00:00:01.500\nInside the file.") {
		t.Errorf("extracted: %q", text)
	}
	french := byOrigin(fractalv1.SubtitleTrack_SIDECAR, "fr")
	if french.SourceFilePath != filepath.Join(films, "Arrival (2016).fr.forced.srt") {
		t.Errorf("sidecar: %v", french)
	}

	// Again, with nothing new.
	if _, meta := e.scan("films"); meta.SubtitlesImported != 0 || meta.SubtitlesExtracted != 0 || meta.ExtractionVideosTotal != 0 {
		t.Errorf("rescanned: %v", meta)
	}
	// A changed file is read again into the same track, which keeps its timing.
	e.status(e.patch(first+"/subtitles/"+french.Id+"?updateMask=timing.offset", e.token, `{"timing":{"offset":"1s"}}`), 200)
	write("Arrival (2016).fr.forced.srt", "1\n00:00:05,000 --> 00:00:06,000\nNouveau.\n")
	e.scan("films")
	if text := e.get(french.ContentPath, e.token).body(); !strings.Contains(text, "00:00:06.000 --> 00:00:07.000\nNouveau.") {
		t.Errorf("changed: %q", text)
	}
	// A renamed one keeps its track, and one that has gone keeps it too.
	if err := os.Rename(filepath.Join(films, "Arrival (2016).fr.forced.srt"), filepath.Join(films, "Arrival (2016).fr.srt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(films, "Arrival (2016).en.sdh.ass")); err != nil {
		t.Fatal(err)
	}
	e.scan("films")
	now := e.tracks(e.token, first)
	if len(now) != 3 || byOrigin(fractalv1.SubtitleTrack_SIDECAR, "fr").Id != french.Id ||
		!strings.HasSuffix(byOrigin(fractalv1.SubtitleTrack_SIDECAR, "fr").SourceFilePath, ".fr.srt") {
		t.Errorf("after renaming: %v", now)
	}

	// Deleted tracks do not come back, until asked for.
	e.status(e.del(first+"/subtitles/"+embedded.Id, e.token), 200)
	e.status(e.del(first+"/subtitles/"+french.Id, e.token), 200)
	e.scan("films")
	if got := e.tracks(e.token, first); len(got) != 1 {
		t.Errorf("came back: %q", describeTracks(got))
	}
	stream := movie.Source.Subtitles[0].StreamIndex
	extract := func(body string) *fractalv1.ExtractEmbeddedSubtitlesResponse {
		t.Helper()
		op := decode(e.authEnv, e.post(first+":extractEmbeddedSubtitles", e.token, body), &fractalv1.Operation{})
		e.wait(op.Id)
		op = e.operation(e.token, op.Id)
		out := &fractalv1.ExtractEmbeddedSubtitlesResponse{}
		if err := op.GetResponse().UnmarshalTo(out); err != nil {
			t.Fatalf("%v: %v", op, err)
		}
		return out
	}
	again := extract(`{"streamIndexes":[` + strconv.Itoa(int(stream)) + `]}`)
	if len(again.Subtitles) != 1 || again.Subtitles[0].Origin != fractalv1.SubtitleTrack_EMBEDDED || again.Subtitles[0].SourceStreamIndex != stream {
		t.Fatalf("extracted: %v", again)
	}
	// What there already is comes back as it is.
	if twice := extract(`{}`); len(twice.Subtitles) != 1 || twice.Subtitles[0].Id != again.Subtitles[0].Id {
		t.Errorf("twice: %v", twice)
	}
	e.errStatus(e.post(first+":extractEmbeddedSubtitles", e.token, `{"streamIndexes":[0]}`), 400, "INVALID_ARGUMENT")
	e.errStatus(e.post("/v1/movies/m_none:extractEmbeddedSubtitles", e.token, `{}`), 404, "NOT_FOUND")
	e.errStatus(e.post("/v1/episodes/"+items["Arrival (2016).mkv"]+":extractEmbeddedSubtitles", e.token, `{}`), 404, "NOT_FOUND")

	// The settings choose.
	e.status(e.patch("/v1/settings?updateMask=subtitles.preferredLanguageCodes,subtitles.importSidecarFiles", e.token,
		`{"subtitles":{"preferredLanguageCodes":["ja"],"importSidecarFiles":false}}`), 200)
	mediatest.Clip(t, filepath.Join(films, "Sicario (2015).mkv"), mediatest.Options{Seconds: 2, Subtitle: srt})
	write("Sicario (2015).srt", arrivalSRT)
	if _, meta := e.scan("films"); meta.ItemsAdded != 1 || meta.SubtitlesImported != 0 || meta.SubtitlesExtracted != 0 {
		t.Errorf("as set: %v", meta)
	}
}
