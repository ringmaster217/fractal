package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/jpeg" // sheets
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	_ "golang.org/x/image/webp" // sheets

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

// brightening writes a clip of so many seconds that goes from black to nearly
// white, seven levels of luma a second, so that a picture says when it is from.
func brightening(t *testing.T, file string, seconds int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(context.Background(), "ffmpeg", "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", fmt.Sprintf("color=black:s=320x180:r=24:d=%d,format=yuv420p,geq=lum='16+7*T':cb=128:cr=128", seconds),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=duration=%d", seconds),
		"-c:v", "libx264", "-preset", "ultrafast", "-qp", "10", "-c:a", "aac", file).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v\n%s", err, out)
	}
}

func (s *workerServer) thumbnails(movie string) *fractalv1.TrickplayInfo {
	s.t.Helper()
	job := &fractalv1.TranscodeJob{}
	s.call("POST", "/v1/movies/"+movie+":generateTrickplay", `{}`, job)
	eventually(s.t, 2*time.Minute, "the job", func() bool {
		s.call("GET", "/v1/transcodeJobs/"+job.Id, "", job)
		return job.State != fractalv1.TranscodeJob_QUEUED && job.State != fractalv1.TranscodeJob_RUNNING
	})
	if job.State != fractalv1.TranscodeJob_SUCCEEDED {
		s.t.Fatalf("job: %v\n%s", job, s.call("GET", "/v1/transcodeJobs/"+job.Id+"/tasks", "", nil))
	}
	out := &fractalv1.TrickplayInfo{}
	s.call("GET", "/v1/movies/"+movie+"/trickplay", "", out)
	return out
}

// thumbnailAt follows the index to the thumbnail of a time, as a player does,
// and returns its brightness from 0 to 255.
func (s *workerServer) thumbnailAt(set *fractalv1.TrickplaySet, at time.Duration) float64 {
	s.t.Helper()
	index := &fractalv1.TrickplayIndex{}
	s.call("GET", set.IndexPath, "", index)
	n := min(int32(at/index.Interval.AsDuration()), index.ThumbnailCount-1)
	per := index.Columns * index.Rows
	address := strings.TrimSuffix(set.IndexPath, "index.json") + index.Sheets[n/per]
	res, body := s.get(address, "Authorization", "Bearer "+s.token)
	if res.StatusCode != 200 {
		s.t.Fatalf("%s: %d %s", address, res.StatusCode, body)
	}
	sheet, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	if got, want := sheet.Bounds().Size(), image.Pt(int(index.Width*index.Columns), int(index.Height*index.Rows)); got != want {
		s.t.Fatalf("%s is %v, want %v", address, got, want)
	}
	corner := image.Pt(int(n%index.Columns*index.Width), int(n%per/index.Columns*index.Height))
	// The middle of the tile, clear of its neighbours.
	var sum, count float64
	for y := int(index.Height / 4); y < int(index.Height*3/4); y++ {
		for x := int(index.Width / 4); x < int(index.Width*3/4); x++ {
			r, g, b, _ := sheet.At(corner.X+x, corner.Y+y).RGBA()
			sum += float64(r+g+b) / 3 / 257
			count++
		}
	}
	return sum / count
}

func TestTrickplayGeneration(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	s := startWorkerServer(t, 2, func(dir string) {
		brightening(t, filepath.Join(dir, "Dawn (2000).mkv"), 29)
		mediatest.Clip(t, filepath.Join(dir, "Range (2001).mkv"), mediatest.Options{Seconds: 3, HDR10: true})
	})
	movie, hdr := s.movies[0], s.movies[1]
	s.call("PATCH", "/v1/settings?updateMask=trickplay.interval,trickplay.widths,trickplay.tileColumns,trickplay.tileRows",
		`{"trickplay":{"interval":"2s","widths":[160],"tileColumns":2,"tileRows":2}}`, nil)

	got := s.thumbnails(movie)
	if len(got.Sets) != 1 {
		t.Fatalf("trickplay: %v", got)
	}
	set := got.Sets[0]
	if set.Width != 160 || set.Height != 90 || set.ThumbnailCount != 15 || set.SheetCount != 4 || set.SizeBytes == 0 {
		t.Fatalf("set: %v", set)
	}
	// The thumbnail of a time shows the picture at the start of its interval.
	for _, at := range []time.Duration{0, 1500 * time.Millisecond, 14900 * time.Millisecond, 28900 * time.Millisecond} {
		start := at.Truncate(2 * time.Second).Seconds()
		want := 7 * start * 255 / 219
		if level := s.thumbnailAt(set, at); math.Abs(level-want) > 5 {
			t.Errorf("at %s: a brightness of %.0f, want %.0f", at, level, want)
		}
	}

	// A clip that is a fraction longer than a whole number of intervals has a
	// last thumbnail all the same.
	s.call("PATCH", "/v1/settings?updateMask=trickplay.interval", `{"trickplay":{"interval":"29s"}}`, nil)
	got = s.thumbnails(movie)
	last := got.Sets[0].ThumbnailCount - 1
	if level := s.thumbnailAt(got.Sets[0], time.Hour); last != 1 || math.Abs(level-7*29*255/219) > 8 {
		t.Errorf("thumbnail %d of %v: a brightness of %.0f", last, got.Sets[0], level)
	}
	s.call("PATCH", "/v1/settings?updateMask=trickplay.interval", `{"trickplay":{"interval":"2s"}}`, nil)
	s.thumbnails(movie)

	// The manifest has it as a set of images, which ffmpeg passes over.
	s.encode(movie, "aac-stereo")
	session := s.stream(movie)
	outline, body := s.manifest(session)
	for _, want := range []string{
		`contentType="image" mimeType="image/jpeg"`, `id="trickplay-160" bandwidth=`, `width="320" height="180"`,
		`<EssentialProperty schemeIdUri="http://dashif.org/guidelines/thumbnail_tile" value="2x2">`,
		`duration="8000000" media="../trickplay/160/sheet-$Number$.jpg?`, `startNumber="0"`,
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("manifest lacks %q: %v\n%s", want, outline.outline(), body)
		}
	}
	if codecs := s.play(session, 29); !slices.Equal(codecs, []string{"aac"}) {
		t.Errorf("played %v", codecs)
	}
	// The sheets' address is relative to the manifest's.
	base, err := url.Parse(session.ManifestUrl)
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(body), `media="../trickplay/`)
	relative, _, _ := strings.Cut(after, `"`)
	sheet, err := url.Parse("../trickplay/" + strings.ReplaceAll(strings.ReplaceAll(relative, "&amp;", "&"), "$Number$", "0"))
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := s.get(base.ResolveReference(sheet).String()); res.StatusCode != 200 {
		t.Errorf("%s: %d", base.ResolveReference(sheet), res.StatusCode)
	}

	// HDR, and the other format.
	s.call("PATCH", "/v1/settings?updateMask=trickplay.imageFormat", `{"trickplay":{"imageFormat":"webp"}}`, nil)
	got = s.thumbnails(hdr)
	if len(got.Sets) != 1 || got.Sets[0].ImageFormat != "webp" || got.Sets[0].ThumbnailCount != 2 {
		t.Fatalf("trickplay: %v", got)
	}
	s.thumbnailAt(got.Sets[0], 2*time.Second)
}
