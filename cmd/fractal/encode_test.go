package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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

type probed struct {
	Streams []struct {
		Codec    string `json:"codec_name"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Channels int    `json:"channels"`
		Transfer string `json:"color_transfer"`
		PixFmt   string `json:"pix_fmt"`
		Packets  string `json:"nb_read_packets"`
	} `json:"streams"`
	Packets []struct {
		Time  string `json:"pts_time"`
		Flags string `json:"flags"`
	} `json:"packets"`
}

func probe(t *testing.T, args ...string) probed {
	t.Helper()
	out, err := exec.CommandContext(context.Background(), "ffprobe",
		append([]string{"-v", "error", "-of", "json"}, args...)...).Output()
	if err != nil {
		t.Fatalf("ffprobe %v: %v", args, err)
	}
	var p probed
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// keyFrames are the times of the key frames of a file.
func keyFrames(t *testing.T, file string) []float64 {
	t.Helper()
	var out []float64
	for _, p := range probe(t, "-select_streams", "v", "-show_entries", "packet=pts_time,flags", file).Packets {
		if !strings.Contains(p.Flags, "K") {
			continue
		}
		at, err := strconv.ParseFloat(p.Time, 64)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, at)
	}
	return out
}

// join puts a segment after init.mp4, which makes a file that can be read.
func join(t *testing.T, segment string) string {
	t.Helper()
	var data []byte
	for _, name := range []string{filepath.Join(filepath.Dir(segment), "init.mp4"), segment} {
		part, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		data = append(data, part...)
	}
	joined := filepath.Join(t.TempDir(), "joined.mp4")
	if err := os.WriteFile(joined, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return joined
}

// segmentStarts joins each segment to init.mp4 and returns where it starts,
// which is at a key frame.
func segmentStarts(t *testing.T, dir string) []float64 {
	t.Helper()
	segments, err := filepath.Glob(filepath.Join(dir, "seg-*.m4s"))
	if err != nil || len(segments) == 0 {
		t.Fatalf("segments of %s: %v", dir, err)
	}
	var out []float64
	for _, seg := range segments {
		keys := keyFrames(t, join(t, seg))
		if len(keys) == 0 {
			t.Fatalf("%s does not start with a key frame", seg)
		}
		out = append(out, keys[0])
	}
	return out
}

// profile creates a small, quick profile.
func (s *workerServer) profile(id, kind, spec string) {
	s.t.Helper()
	s.call("POST", "/v1/transcodeProfiles?id="+id,
		fmt.Sprintf(`{"displayName":%q,"kind":%q,"enabled":true,%s}`, id, kind, spec), nil)
}

// encode queues a job of the profiles for a movie, waits for it, and returns
// the movie.
func (s *workerServer) encode(movie string, profiles ...string) *fractalv1.Movie {
	s.t.Helper()
	job := &fractalv1.TranscodeJob{}
	s.call("POST", "/v1/transcodeJobs", fmt.Sprintf(`{"movieId":%q,"profileIds":["%s"],
		"includeTranscription":false,"includeTrickplay":false,"includeMarkerDetection":false}`,
		movie, strings.Join(profiles, `","`)), job)
	eventually(s.t, 2*time.Minute, "the job", func() bool {
		s.call("GET", "/v1/transcodeJobs/"+job.Id, "", job)
		return job.State != fractalv1.TranscodeJob_QUEUED && job.State != fractalv1.TranscodeJob_RUNNING
	})
	if job.State != fractalv1.TranscodeJob_SUCCEEDED {
		tasks := s.call("GET", "/v1/transcodeJobs/"+job.Id+"/tasks", "", nil)
		s.t.Fatalf("job: %v\n%s", job, tasks)
	}
	out := &fractalv1.Movie{}
	s.call("GET", "/v1/movies/"+movie, "", out)
	return out
}

func TestEncoding(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	s := startWorkerServer(t, 2, func(dir string) {
		mediatest.Clip(t, filepath.Join(dir, "Plain (2000).mkv"), mediatest.Options{
			Seconds: 5, Width: 640, Height: 360,
			Audio: []mediatest.Audio{{Language: "eng"}, {Language: "jpn", Channels: 6}},
		})
		mediatest.Clip(t, filepath.Join(dir, "Range (2001).mkv"), mediatest.Options{Seconds: 3, HDR10: true})
	})
	s.call("PATCH", "/v1/settings?updateMask=transcoding.segmentDuration", `{"transcoding":{"segmentDuration":"2s"}}`, nil)
	const fast = `"preset":"ultrafast","bitrateBps":"300000"`
	s.profile("h264", "VIDEO", `"video":{"codec":"H264","width":640,"height":360,`+fast+`},"dynamicRangeHandling":"TONEMAP"`)
	s.profile("hevc", "VIDEO", `"video":{"codec":"HEVC","width":320,"height":180,`+fast+`},
		"packaging":{"singleFileSegments":true},"dynamicRangeHandling":"PRESERVE"`)
	s.profile("av1", "VIDEO", `"video":{"codec":"AV1","width":160,"height":160,`+fast+`}`)
	s.profile("aac", "AUDIO", `"audio":{"codec":"AAC","bitrateBps":"96000"}`)
	s.profile("opus", "AUDIO", `"audio":{"codec":"OPUS","bitrateBps":"64000"},"packaging":{"singleFileSegments":true}`)

	// Nothing made yet: there is a session and no manifest.
	session := s.stream(s.movies[0])
	if res, body := s.get(session.ManifestUrl); res.StatusCode != http.StatusConflict || len(body) != 0 {
		t.Fatalf("manifest of nothing: %d %s", res.StatusCode, body)
	}
	// Part of the way: what there is plays.
	s.encode(s.movies[0], "h264")
	got, body := s.manifest(session)
	if want := []string{"video: h264=avc1"}; !slices.Equal(got.outline(), want) {
		t.Fatalf("manifest: %q\n%s", got.outline(), body)
	}
	if codecs := s.play(session, 5); !slices.Equal(codecs, []string{"h264"}) {
		t.Errorf("played %v", codecs)
	}

	// Two languages and three rungs.
	movie := s.encode(s.movies[0], "hevc", "av1", "aac")
	p := movie.Playback
	if p.State != fractalv1.PlaybackInfo_READY || p.ManifestPath != "/v1/movies/"+movie.Id+"/dash/manifest.mpd" ||
		len(p.VideoRenditions) != 3 || len(p.AudioRenditions) != 2 || strings.Join(p.AudioLanguageCodes, ",") != "en,ja" {
		t.Fatalf("playback: %v", p)
	}
	dir := func(name string) string { return filepath.Join(s.output, movie.Id, name) }
	var total int64
	for i, want := range []struct {
		profile, codec string
		width, height  int
	}{{"h264", "h264", 640, 360}, {"hevc", "hevc", 320, 180}, {"av1", "av1", 160, 90}} {
		v := p.VideoRenditions[i]
		if v.ProfileId != want.profile || v.VideoCodec != want.codec || int(v.Width) != want.width || int(v.Height) != want.height ||
			v.SizeBytes <= 0 || v.BitrateBps <= 0 || v.FrameRate != 24 || v.DynamicRange != fractalv1.VideoStream_SDR || v.Tonemapped {
			t.Errorf("video %d: %v", i, v)
		}
		total += v.SizeBytes
		file := filepath.Join(dir(want.profile), "init.mp4")
		if want.profile == "hevc" {
			file = filepath.Join(dir(want.profile), "media.mp4")
		}
		got := probe(t, "-show_streams", file).Streams[0]
		if got.Codec != want.codec || got.Width != want.width || got.Height != want.height {
			t.Errorf("%s on disk: %+v", want.profile, got)
		}
	}
	// The same boundaries in every rung.
	boundaries := []float64{0, 2, 4}
	for name, got := range map[string][]float64{
		"h264": segmentStarts(t, dir("h264")),
		"av1":  segmentStarts(t, dir("av1")),
		"hevc": keyFrames(t, filepath.Join(dir("hevc"), "media.mp4")),
	} {
		if len(got) != len(boundaries) {
			t.Errorf("%s: segments start at %v", name, got)
			continue
		}
		for i := range got {
			if diff := got[i] - got[0] - boundaries[i]; diff > 0.001 || diff < -0.001 {
				t.Errorf("%s: segments start at %v", name, got)
				break
			}
		}
	}
	for i, a := range p.AudioRenditions {
		label, channels := "English", 2
		if i == 1 {
			label, channels = "Japanese 5.1", 6
		}
		if a.Codec != "aac" || a.DisplayLabel != label || int(a.Channels) != channels || a.IsDownmix {
			t.Errorf("audio %d: %v", i, a)
		}
		total += a.SizeBytes
		got := probe(t, "-show_streams", filepath.Join(dir(fmt.Sprintf("aac-a%d", a.SourceStreamIndex)), "init.mp4")).Streams[0]
		if got.Codec != "aac" || got.Channels != channels {
			t.Errorf("audio %d on disk: %+v", i, got)
		}
	}
	if p.TotalSizeBytes != total {
		t.Errorf("total size %d, want %d", p.TotalSizeBytes, total)
	}

	got, body = s.manifest(session)
	want := []string{"video: av1=av01", "video: hevc=hvc1", "video: h264=avc1", "audio en main: aac-a1=mp4a", "audio ja main: aac-a2=mp4a"}
	if !slices.Equal(got.outline(), want) || got.Sets[3].Label != "English" || got.Sets[4].Label != "Japanese 5.1" {
		t.Errorf("manifest: %q\n%s", got.outline(), body)
	}
	if codecs := s.play(session, 5); !slices.Equal(codecs, []string{"aac", "aac", "av1", "h264", "hevc"}) {
		t.Errorf("played %v", codecs)
	}
	s.checkSegments(movie.Id, session, body)

	// HDR10: tonemapped to BT.709 for one rung, kept by the other.
	movie = s.encode(s.movies[1], "h264", "hevc", "opus")
	p = movie.Playback
	if len(p.VideoRenditions) != 2 || len(p.AudioRenditions) != 1 || len(p.DynamicRanges) != 2 {
		t.Fatalf("playback: %v", p)
	}
	sdr, hdr := p.VideoRenditions[0], p.VideoRenditions[1]
	// The source is smaller than the box, and is not enlarged.
	if sdr.Width != 320 || !sdr.Tonemapped || sdr.DynamicRange != fractalv1.VideoStream_SDR ||
		sdr.SourceDynamicRange != fractalv1.VideoStream_HDR10 || sdr.TransferCharacteristics != "bt709" || sdr.ColorPrimaries != "bt709" {
		t.Errorf("tonemapped: %v", sdr)
	}
	if hdr.Tonemapped || hdr.DynamicRange != fractalv1.VideoStream_HDR10 || hdr.TransferCharacteristics != "smpte2084" {
		t.Errorf("preserved: %v", hdr)
	}
	first := join(t, filepath.Join(dir("h264"), "seg-00001.m4s"))
	if got := probe(t, "-show_streams", first).Streams[0]; got.Transfer != "bt709" || got.PixFmt != "yuv420p" {
		t.Errorf("tonemapped on disk: %+v", got)
	}
	if got := probe(t, "-show_streams", filepath.Join(dir("hevc"), "media.mp4")).Streams[0]; got.Transfer != "smpte2084" ||
		got.PixFmt != "yuv420p10le" {
		t.Errorf("preserved on disk: %+v", got)
	}
	if got := probe(t, "-show_streams", filepath.Join(dir(fmt.Sprintf("opus-a%d", p.AudioRenditions[0].SourceStreamIndex)), "media.mp4")).
		Streams[0]; got.Codec != "opus" || got.Channels != 2 {
		t.Errorf("opus on disk: %+v", got)
	}

	session = s.stream(movie.Id)
	got, body = s.manifest(session)
	want = []string{"video: hevc=hvc1", "video: h264=avc1", "audio und main: opus-a1=opus"}
	if p.AudioRenditions[0].LanguageCode == "" {
		want[2] = "audio: opus-a1=opus"
	}
	if outline := got.outline(); !slices.Equal(outline[:2], want[:2]) || len(outline) != 3 || !strings.HasSuffix(outline[2], "opus-a1=opus") {
		t.Errorf("manifest: %q\n%s", outline, body)
	}
	if e := got.Sets[0].Essential; len(e) != 1 || e[0].Value != "16" || len(got.Sets[1].Essential) != 0 {
		t.Errorf("HDR signalling:\n%s", body)
	}
	if codecs := s.play(session, 3); !slices.Equal(codecs, []string{"h264", "hevc", "opus"}) {
		t.Errorf("played %v", codecs)
	}

	// A subtitle is a set of its own, and its address changes with its timing.
	track := &fractalv1.SubtitleTrack{}
	tracks := "/v1/movies/" + movie.Id + "/subtitles"
	s.call("POST", tracks, `{"languageCode":"en","content":"1\n00:00:01,000 --> 00:00:02,000\nHello.\n"}`, track)
	got, body = s.manifest(session)
	if outline := got.outline(); len(outline) != 4 || outline[3] != "text en subtitle: "+track.Id+"=" || got.Sets[3].Label != "English" {
		t.Fatalf("manifest with subtitles: %q\n%s", outline, body)
	}
	address := func(body []byte) string {
		_, after, _ := strings.Cut(string(body), "<BaseURL>")
		address, _, _ := strings.Cut(after, "</BaseURL>")
		return strings.ReplaceAll(address, "&amp;", "&")
	}
	base := "/v1/movies/" + movie.Id + "/dash/"
	before := address(body)
	res, text := s.get(base + before)
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/vtt; charset=utf-8" ||
		!strings.Contains(string(text), "00:00:01.000 --> 00:00:02.000\nHello.") {
		t.Fatalf("%s: %d %q", before, res.StatusCode, text)
	}
	s.call("PATCH", tracks+"/"+track.Id+"?updateMask=timing.offset", `{"timing":{"offset":"0.500s"}}`, nil)
	_, body = s.manifest(session)
	if _, text := s.get(base + address(body)); address(body) == before || !strings.Contains(string(text), "00:00:01.500 --> 00:00:02.500") {
		t.Errorf("after moving: %s %q", address(body), text)
	}
}
