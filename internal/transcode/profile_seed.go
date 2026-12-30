package transcode

import (
	"context"
	"database/sql"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// seededProfiles are the profiles a new server starts with (spec section 7.8).
func seededProfiles() []*fractalv1.TranscodeProfile {
	video := func(id, name string, w, h int32, bitrate, maxBitrate int64, skip bool) *fractalv1.TranscodeProfile {
		return &fractalv1.TranscodeProfile{
			Id: id, DisplayName: name, Enabled: true,
			Kind: fractalv1.TranscodeProfile_VIDEO,
			Video: &fractalv1.VideoEncodeSpec{
				// No encoder is named, so that hardware acceleration applies to them.
				Codec: fractalv1.VideoEncodeSpec_H264, Width: w, Height: h,
				BitrateBps: bitrate, MaxBitrateBps: maxBitrate,
				Preset: "medium", PixelFormat: "yuv420p", Profile: "high",
			},
			Packaging:            &fractalv1.PackagingSpec{},
			SkipIfSourceSmaller:  skip,
			DynamicRangeHandling: fractalv1.TranscodeProfile_TONEMAP,
		}
	}
	return []*fractalv1.TranscodeProfile{
		video("1080p-h264", "1080p H.264", 1920, 1080, 6_000_000, 9_000_000, true),
		video("720p-h264", "720p H.264", 1280, 720, 3_000_000, 4_500_000, true),
		video("480p-h264", "480p H.264", 854, 480, 1_200_000, 1_800_000, false),
		{
			Id: "aac-stereo", DisplayName: "AAC stereo", Enabled: true,
			Kind: fractalv1.TranscodeProfile_AUDIO,
			Audio: &fractalv1.AudioEncodeSpec{
				Codec: fractalv1.AudioEncodeSpec_AAC, Encoder: "aac",
				BitrateBps: 160_000, Channels: 2, SampleRateHz: 48000,
			},
			AudioTracks: &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ALL},
			Packaging:   &fractalv1.PackagingSpec{},
		},
	}
}

// SeedProfiles is settings.Options.Seed: it inserts the four profiles of a new
// server and makes them the default profiles.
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
