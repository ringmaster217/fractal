package transcode

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestBitrateLimit(t *testing.T) {
	const (
		h264 = fractalv1.VideoEncodeSpec_H264
		hevc = fractalv1.VideoEncodeSpec_HEVC
		av1  = fractalv1.VideoEncodeSpec_AV1
	)
	for name, c := range map[string]struct {
		codec         string
		width, height int32
		// The bit rates of the video stream, the audio stream and the whole file.
		video, audio, file int64
		target             fractalv1.VideoEncodeSpec_Codec
		boxW, boxH         int32
		want               int64
	}{
		"same codec":            {"h264", 1920, 1080, 3_000_000, 0, 0, h264, 1920, 1080, 3_750_000},
		"720p rung":             {"h264", 1920, 1080, 3_000_000, 0, 0, h264, 1280, 720, 2_041_241},
		"480p rung":             {"h264", 1920, 1080, 3_000_000, 0, 0, h264, 854, 480, 1_111_111},
		"never enlarged":        {"h264", 1280, 720, 3_000_000, 0, 0, h264, 1920, 1080, 3_750_000},
		"wide picture":          {"h264", 1920, 800, 3_000_000, 0, 0, h264, 1920, 1080, 3_750_000},
		"no box":                {"h264", 1920, 1080, 3_000_000, 0, 0, h264, 0, 0, 3_750_000},
		"hevc to h264":          {"hevc", 1920, 1080, 3_000_000, 0, 0, h264, 1920, 1080, 5_597_015},
		"av1 to h264":           {"av1", 1920, 1080, 2_000_000, 0, 0, h264, 1920, 1080, 5_000_000},
		"h264 to hevc":          {"h264", 1920, 1080, 3_000_000, 0, 0, hevc, 1920, 1080, 2_512_500},
		"h264 to av1":           {"h264", 1920, 1080, 4_000_000, 0, 0, av1, 1920, 1080, 2_500_000},
		"mpeg2":                 {"mpeg2video", 720, 480, 6_000_000, 0, 0, h264, 854, 480, 3_750_000},
		"unknown codec":         {"prores", 1920, 1080, 3_000_000, 0, 0, h264, 1920, 1080, 3_750_000},
		"stream within file":    {"h264", 1920, 1080, 3_000_000, 500_000, 4_000_000, h264, 1920, 1080, 3_750_000},
		"stale tag":             {"h264", 1920, 1080, 20_000_000, 400_000, 3_400_000, h264, 1920, 1080, 3_750_000},
		"no stream rate":        {"h264", 1920, 1080, 0, 400_000, 3_400_000, h264, 1920, 1080, 3_750_000},
		"audio tags past whole": {"h264", 1920, 1080, 0, 5_000_000, 3_000_000, h264, 1920, 1080, 3_750_000},
		"floor":                 {"h264", 1920, 1080, 60_000, 0, 0, h264, 854, 480, 100_000},
		"implausible":           {"h264", 1920, 1080, 0, 0, 10_000, h264, 1920, 1080, 0},
		"nothing known":         {"h264", 1920, 1080, 0, 0, 0, h264, 1920, 1080, 0},
	} {
		const seconds = 1000
		source := &fractalv1.MediaSource{
			Duration: durationpb.New(seconds * time.Second), SizeBytes: c.file * seconds / 8,
			Video: &fractalv1.VideoStream{Codec: c.codec, Width: c.width, Height: c.height, BitrateBps: c.video},
			Audio: []*fractalv1.AudioStream{{BitrateBps: c.audio}},
		}
		got := bitrateLimit(source, &fractalv1.VideoEncodeSpec{Codec: c.target, Width: c.boxW, Height: c.boxH})
		if got != c.want {
			t.Errorf("%s: %d, want %d", name, got, c.want)
		}
	}
}
