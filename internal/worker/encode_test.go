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
