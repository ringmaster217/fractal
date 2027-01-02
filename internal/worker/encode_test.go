package worker

import (
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

func TestPlanVideo(t *testing.T) {
	const (
		h264   = fractalv1.VideoEncodeSpec_H264
		hevc   = fractalv1.VideoEncodeSpec_HEVC
		keep   = fractalv1.TranscodeProfile_PRESERVE
		tone   = fractalv1.TranscodeProfile_TONEMAP
		either = fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP
		sdr    = fractalv1.VideoStream_SDR
		hdr10  = fractalv1.VideoStream_HDR10
		hlg    = fractalv1.VideoStream_HLG
		dv     = fractalv1.VideoStream_DOLBY_VISION
	)
	for name, c := range map[string]struct {
		codec         fractalv1.VideoEncodeSpec_Codec
		handling      fractalv1.TranscodeProfile_DynamicRangeHandling
		source        fractalv1.VideoStream_DynamicRange
		profile       string
		dolby, compat int
		capable       bool
		out           fractalv1.VideoStream_DynamicRange // 0: fails for good
		tonemapped    bool
		pixels        string
	}{
		"sdr":                 {codec: h264, handling: keep, source: sdr, out: sdr, pixels: "yuv420p"},
		"hlg kept":            {codec: hevc, handling: keep, source: hlg, out: hlg, pixels: "yuv420p10le"},
		"hdr in 8 bits":       {codec: h264, handling: keep, source: hdr10, profile: "high"},
		"hdr in h264":         {codec: h264, handling: either, source: hdr10, out: sdr, tonemapped: true, pixels: "yuv420p"},
		"hdr either":          {codec: hevc, handling: either, source: hdr10, out: hdr10, pixels: "yuv420p10le"},
		"hdr tonemapped":      {codec: hevc, handling: tone, source: hdr10, out: sdr, tonemapped: true, pixels: "yuv420p"},
		"dolby kept":          {codec: hevc, handling: keep, source: dv, dolby: 8, compat: 1, capable: true, out: dv, pixels: "yuv420p10le"},
		"dolby unsupported":   {codec: hevc, handling: keep, source: dv, dolby: 8, compat: 1},
		"dolby to its base":   {codec: hevc, handling: either, source: dv, dolby: 8, compat: 1, out: hdr10, pixels: "yuv420p10le"},
		"dolby with no base":  {codec: hevc, handling: tone, source: dv, dolby: 5},
		"dolby with sdr base": {codec: h264, handling: tone, source: dv, dolby: 8, compat: 2, out: sdr, pixels: "yuv420p"},
	} {
		spec := &fractalv1.ProfileSpec{
			Video: &fractalv1.VideoEncodeSpec{Codec: c.codec, Width: 1280, Height: 720, Profile: c.profile}, DynamicRangeHandling: c.handling,
		}
		got, err := planVideo(spec, &fractalv1.VideoStream{DynamicRange: c.source},
			&media.Picture{FrameRate: 24, DolbyProfile: c.dolby, DolbyCompatibility: c.compat}, "libx265", c.capable)
		switch {
		case c.out == 0:
			if err == nil || !isPermanent(err) {
				t.Errorf("%s: %v %v", name, got, err)
			}
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case got.outputRange != c.out || got.tonemapped != c.tonemapped || got.pixelFormat != c.pixels:
			t.Errorf("%s: %+v", name, got)
		}
	}

	spec := &fractalv1.ProfileSpec{Video: &fractalv1.VideoEncodeSpec{Codec: h264, MaxFrameRate: 30}}
	got, err := planVideo(spec, &fractalv1.VideoStream{}, &media.Picture{FrameRate: 59.94}, "libx264", false)
	if err != nil || got.frameRate != 29.97 || !strings.Contains(strings.Join(got.filters, ","), "framestep=2") {
		t.Errorf("frame rate: %+v %v", got, err)
	}
}

func TestOutputChannels(t *testing.T) {
	for _, c := range []struct{ has, want, most, got int32 }{
		{2, 0, 0, 2}, {6, 0, 0, 6}, {6, 2, 0, 2}, {1, 6, 0, 1}, {8, 0, 6, 2}, {4, 0, 0, 2}, {7, 0, 0, 6}, {0, 0, 0, 2},
	} {
		n, _ := outputChannels(&fractalv1.ProfileSpec{
			Audio: &fractalv1.AudioEncodeSpec{Channels: c.want}, AudioTracks: &fractalv1.AudioTrackSelection{MaxChannels: c.most},
		}, c.has)
		if n != c.got {
			t.Errorf("%+v: %d", c, n)
		}
	}
}

func TestLimitBitrate(t *testing.T) {
	crf := int32(23)
	for name, c := range map[string]struct {
		limit, target, most int64
		crf                 *int32
		// What is encoded with.
		wantTarget, wantMost int64
		args                 string
	}{
		"no limit":            {0, 6_000_000, 9_000_000, nil, 6_000_000, 9_000_000, "-b:v 6000000 -maxrate 9000000"},
		"a good source":       {8_000_000, 6_000_000, 9_000_000, nil, 6_000_000, 9_000_000, "-b:v 6000000 -maxrate 9000000"},
		"a thin source":       {3_750_000, 6_000_000, 9_000_000, nil, 3_750_000, 5_625_000, "-b:v 3750000 -maxrate 5625000"},
		"no cap":              {3_000_000, 6_000_000, 0, nil, 3_000_000, 0, "-b:v 3000000"},
		"crf with a cap":      {3_000_000, 0, 9_000_000, &crf, 0, 4_500_000, "-crf 23 -maxrate 4500000"},
		"crf with both":       {3_000_000, 6_000_000, 9_000_000, &crf, 3_000_000, 4_500_000, "-crf 23 -maxrate 4500000"},
		"crf with none":       {2_000_000, 0, 0, &crf, 0, 3_000_000, "-crf 23 -maxrate 3000000"},
		"crf, a good source":  {20_000_000, 0, 0, &crf, 0, 0, "-crf 23"},
		"crf under a big cap": {7_000_000, 0, 9_000_000, &crf, 0, 9_000_000, "-crf 23 -maxrate 9000000"},
	} {
		spec := &fractalv1.ProfileSpec{
			Video: &fractalv1.VideoEncodeSpec{
				Codec: fractalv1.VideoEncodeSpec_H264, Width: 1920, Height: 1080, BitrateBps: c.target, MaxBitrateBps: c.most, Crf: c.crf,
			},
			SourceBitrateLimitBps: c.limit,
		}
		got := limitBitrate(spec)
		if got.Video.BitrateBps != c.wantTarget || got.Video.MaxBitrateBps != c.wantMost {
			t.Errorf("%s: %d, at most %d", name, got.Video.BitrateBps, got.Video.MaxBitrateBps)
		}
		if spec.Video.BitrateBps != c.target || spec.Video.MaxBitrateBps != c.most {
			t.Errorf("%s: the task's spec was changed", name)
		}
		args := strings.Join(videoArgs(got, "libx264", &videoPlan{}), " ")
		// What rate control there is, without the buffer it implies.
		var rate []string
		fields := strings.Fields(args)
		for i, f := range fields {
			if f == "-b:v" || f == "-crf" || f == "-maxrate" {
				rate = append(rate, f, fields[i+1])
			}
		}
		if strings.Join(rate, " ") != c.args {
			t.Errorf("%s: %s", name, args)
		}
	}
}
