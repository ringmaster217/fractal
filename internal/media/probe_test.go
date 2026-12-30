package media_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

func TestProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a:b clip.mkv")
	mediatest.Clip(t, path, mediatest.Options{
		HDR10:    true,
		Audio:    []mediatest.Audio{{Language: "eng"}, {Language: "jpn", Channels: 6}},
		Subtitle: "1\n00:00:00,000 --> 00:00:01,000\nHello\n",
		Chapters: []string{"Intro", "Rest"},
	})
	got, err := media.Probe(t.Context(), "ffprobe", path)
	if err != nil {
		t.Fatal(err)
	}
	s := got.Source
	if s.Container != "matroska" || s.Duration.AsDuration() < 1900*time.Millisecond {
		t.Errorf("container %q, duration %v", s.Container, s.Duration.AsDuration())
	}
	if v := s.Video; v.Codec != "h264" || v.Width != 320 || v.Height != 180 || v.FrameRate != 24 ||
		v.DynamicRange != fractalv1.VideoStream_HDR10 || v.PixelFormat != "yuv420p10le" {
		t.Errorf("video %v", v)
	}
	if len(s.Audio) != 2 || s.Audio[0].LanguageCode != "en" || s.Audio[1].LanguageCode != "ja" ||
		s.Audio[1].Channels != 6 || s.Audio[1].StreamIndex != 2 {
		t.Errorf("audio %v", s.Audio)
	}
	if len(s.Subtitles) != 1 || s.Subtitles[0].ExtractionState != fractalv1.SubtitleStream_EXTRACTABLE || s.Subtitles[0].LanguageCode != "en" {
		t.Errorf("subtitles %v", s.Subtitles)
	}
	if len(s.Chapters) != 2 || s.Chapters[0].Title != "Intro" || s.Chapters[0].EndTime.AsDuration() != s.Chapters[1].StartTime.AsDuration() {
		t.Errorf("chapters %v", s.Chapters)
	}
}

func TestProbeNotMedia(t *testing.T) {
	mediatest.Require(t, "ffprobe")
	path := filepath.Join(t.TempDir(), "broken.mkv")
	if err := os.WriteFile(path, []byte("not a video"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := media.Probe(t.Context(), "ffprobe", path); !errors.Is(err, media.ErrNotMedia) {
		t.Errorf("got %v", err)
	}
}

func TestLanguage(t *testing.T) {
	for in, want := range map[string]string{"eng": "en", "ger": "de", "fre": "fr", "und": "", "": "", "xyz": "", "pt-BR": "pt-BR"} {
		if got := media.Language(in); got != want {
			t.Errorf("Language(%q) = %q, want %q", in, got, want)
		}
	}
}
