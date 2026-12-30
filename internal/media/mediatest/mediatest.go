// Package mediatest makes short media files for tests with ffmpeg. No media is
// committed: a test that needs a tool that is missing is skipped.
package mediatest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Require skips the test unless every program is installed.
func Require(t testing.TB, programs ...string) {
	t.Helper()
	for _, p := range programs {
		if _, err := exec.LookPath(p); err != nil {
			t.Skipf("%s is not installed", p)
		}
	}
}

// Run runs ffmpeg with args, failing the test if it fails.
func Run(t testing.TB, args ...string) {
	t.Helper()
	Require(t, "ffmpeg", "ffprobe")
	cmd := exec.CommandContext(context.Background(), "ffmpeg", append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// Audio is one audio stream of a clip.
type Audio struct {
	Language string // ISO 639-2, such as "eng"
	Channels int    // 0 = 2
}

// Options describes a clip. The zero value is a two-second 320x180 H.264 clip
// with one stereo AAC stream.
type Options struct {
	Seconds       float64
	Width, Height int
	Rate          int     // frames per second; 0 = 24
	Audio         []Audio // nil = one, without a language
	NoAudio       bool
	HDR10         bool
	Subtitle      string   // the text of an SRT track to embed
	Chapters      []string // titles of chapters spread over the clip
}

// Clip writes a clip to path, creating its directory. The container follows
// the extension, which should be .mkv or .mp4.
func Clip(t testing.TB, path string, o Options) {
	t.Helper()
	if o.Seconds == 0 {
		o.Seconds = 2
	}
	if o.Width == 0 {
		o.Width, o.Height = 320, 180
	}
	if o.Rate == 0 {
		o.Rate = 24
	}
	if o.Audio == nil && !o.NoAudio {
		o.Audio = []Audio{{}}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	scratch := t.TempDir()
	args := []string{"-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=%dx%d:rate=%d:duration=%g", o.Width, o.Height, o.Rate, o.Seconds)}
	for i, a := range o.Audio {
		channels := a.Channels
		if channels == 0 {
			channels = 2
		}
		layout := map[int]string{1: "mono", 2: "stereo", 6: "5.1"}[channels]
		args = append(args, "-f", "lavfi", "-i",
			fmt.Sprintf("sine=frequency=%d:duration=%g,aformat=channel_layouts=%s", 300+100*i, o.Seconds, layout))
	}
	input := 1 + len(o.Audio)
	maps := []string{"-map", "0:v"}
	for i := range o.Audio {
		maps = append(maps, "-map", fmt.Sprintf("%d:a", i+1))
	}
	if o.Subtitle != "" {
		srt := filepath.Join(scratch, "sub.srt")
		if err := os.WriteFile(srt, []byte(o.Subtitle), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-i", srt)
		maps = append(maps, "-map", fmt.Sprintf("%d:s", input))
		input++
	}
	if len(o.Chapters) > 0 {
		var meta strings.Builder
		meta.WriteString(";FFMETADATA1\n")
		step := o.Seconds / float64(len(o.Chapters))
		for i, title := range o.Chapters {
			fmt.Fprintf(&meta, "[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\ntitle=%s\n",
				int(float64(i)*step*1000), int(float64(i+1)*step*1000), title)
		}
		file := filepath.Join(scratch, "chapters.txt")
		if err := os.WriteFile(file, []byte(meta.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "-f", "ffmetadata", "-i", file)
		maps = append(maps, "-map_chapters", fmt.Sprint(input))
	}
	args = append(args, maps...)
	args = append(args, "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", fmt.Sprint(o.Rate))
	if o.HDR10 {
		args = append(args, "-pix_fmt", "yuv420p10le",
			"-color_primaries", "bt2020", "-color_trc", "smpte2084", "-colorspace", "bt2020nc",
			"-x264-params", "colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc")
	}
	args = append(args, "-c:a", "aac", "-b:a", "96k")
	for i, a := range o.Audio {
		if a.Language != "" {
			args = append(args, fmt.Sprintf("-metadata:s:a:%d", i), "language="+a.Language)
		}
	}
	if o.Subtitle != "" {
		codec := "srt"
		if strings.EqualFold(filepath.Ext(path), ".mp4") {
			codec = "mov_text"
		}
		args = append(args, "-c:s", codec, "-metadata:s:s:0", "language=eng")
	}
	args = append(args, "-t", fmt.Sprint(o.Seconds), path)
	Run(t, args...)
}

// Copy copies a clip, which is much faster than making another.
func Copy(t testing.TB, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(err)
	}
}
