package transcode

import (
	"context"
	"database/sql"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// rungs are the sizes every seeded ladder has, the largest first.
var rungs = []struct {
	name          string
	width, height int32
}{{"2160p", 3840, 2160}, {"1080p", 1920, 1080}, {"720p", 1280, 720}, {"480p", 854, 480}}

// ladders are the seeded video profiles: one for each rung of each.
var ladders = []struct {
	suffix, name         string // of the profile ID and of its display name
	codec                fractalv1.VideoEncodeSpec_Codec
	hdr                  bool
	pixelFormat, profile string
	bitrates             [4][2]int64 // target and maximum of each rung
	enabled              [4]bool
}{
	{
		suffix: "h264", name: "H.264", codec: fractalv1.VideoEncodeSpec_H264, pixelFormat: "yuv420p", profile: "high",
		bitrates: [4][2]int64{{16_000_000, 24_000_000}, {6_000_000, 9_000_000}, {3_000_000, 4_500_000}, {1_200_000, 1_800_000}},
		enabled:  [4]bool{false, true, true, true},
	},
	{
		suffix: "hevc", name: "HEVC", codec: fractalv1.VideoEncodeSpec_HEVC, pixelFormat: "yuv420p", profile: "main",
		bitrates: [4][2]int64{{10_000_000, 15_000_000}, {4_000_000, 6_000_000}, {2_000_000, 3_000_000}, {800_000, 1_200_000}},
	},
	// No pixel format or codec profile is named for HDR, so that it has the 10
	// bits of the source.
	{
		suffix: "hevc-hdr", name: "HEVC HDR", codec: fractalv1.VideoEncodeSpec_HEVC, hdr: true,
		bitrates: [4][2]int64{{12_000_000, 18_000_000}, {5_000_000, 7_500_000}, {2_500_000, 3_750_000}, {1_000_000, 1_500_000}},
	},
	{
		suffix: "av1-hdr", name: "AV1 HDR", codec: fractalv1.VideoEncodeSpec_AV1, hdr: true,
		bitrates: [4][2]int64{{9_000_000, 13_500_000}, {3_500_000, 5_250_000}, {1_800_000, 2_700_000}, {700_000, 1_050_000}},
	},
}

// seededProfiles are the profiles a new server starts with (spec section 7.8).
func seededProfiles() []*fractalv1.TranscodeProfile {
	var out []*fractalv1.TranscodeProfile
	for _, l := range ladders {
		// Not PRESERVE for HDR, which fails where a Dolby Vision signal cannot be
		// kept although the HDR10 beneath it can.
		handling := fractalv1.TranscodeProfile_TONEMAP
		if l.hdr {
			handling = fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP
		}
		for i, r := range rungs {
			out = append(out, &fractalv1.TranscodeProfile{
				Id: r.name + "-" + l.suffix, DisplayName: r.name + " " + l.name, Enabled: l.enabled[i],
				Kind: fractalv1.TranscodeProfile_VIDEO,
				Video: &fractalv1.VideoEncodeSpec{
					// No encoder is named, so that hardware acceleration applies to them.
					Codec: l.codec, Width: r.width, Height: r.height,
					BitrateBps: l.bitrates[i][0], MaxBitrateBps: l.bitrates[i][1],
					Preset: "medium", PixelFormat: l.pixelFormat, Profile: l.profile,
				},
				Packaging: &fractalv1.PackagingSpec{},
				// Every source gets the lowest rung of a ladder.
				SkipIfSourceSmaller:  i < len(rungs)-1,
				SkipIfSourceSdr:      l.hdr,
				DynamicRangeHandling: handling,
			})
		}
	}
	audio := func(id, name string, bitrate int64, channels int32, skip bool) *fractalv1.TranscodeProfile {
		return &fractalv1.TranscodeProfile{
			Id: id, DisplayName: name, Enabled: true,
			Kind: fractalv1.TranscodeProfile_AUDIO,
			Audio: &fractalv1.AudioEncodeSpec{
				Codec: fractalv1.AudioEncodeSpec_AAC, Encoder: "aac",
				BitrateBps: bitrate, Channels: channels, SampleRateHz: 48000,
			},
			AudioTracks:         &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ALL},
			Packaging:           &fractalv1.PackagingSpec{},
			SkipIfSourceSmaller: skip,
		}
	}
	return append(out,
		audio("aac-stereo", "AAC stereo", 160_000, 2, false),
		audio("aac-surround", "AAC 5.1 surround", 384_000, 6, true))
}

// SeedProfiles is settings.Options.Seed: it inserts the profiles of a new server
// and makes them the default profiles. A disabled one is left out of jobs, so
// enabling it is all it takes to use it.
func SeedProfiles(ctx context.Context, tx *sql.Tx, s *fractalv1.Settings) error {
	now := time.Now().Truncate(time.Microsecond)
	t := s.Transcoding
	t.DefaultProfileIds, t.DefaultAudioProfileIds = nil, nil
	for _, p := range seededProfiles() {
		normaliseProfile(p)
		if err := validateProfile(p); err != nil {
			return err
		}
		if err := insertProfile(ctx, tx, p, now); err != nil {
			return err
		}
		if p.Kind == fractalv1.TranscodeProfile_AUDIO {
			t.DefaultAudioProfileIds = append(t.DefaultAudioProfileIds, p.Id)
		} else {
			t.DefaultProfileIds = append(t.DefaultProfileIds, p.Id)
		}
	}
	return nil
}
