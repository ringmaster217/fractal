package transcode

// The bitrate a source justifies (spec section 8.5): a rung is not given more
// bits than it takes to keep what the source has.

import (
	"math"
	"strings"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	// bitrateHeadroom makes up for some of what encoding again loses.
	bitrateHeadroom = 1.25
	// A limit is never below leastLimit, and a source said to have less than
	// leastSource is one whose bitrate is not known.
	leastLimit  = 100_000
	leastSource = 50_000
)

var targetCosts = map[fractalv1.VideoEncodeSpec_Codec]float64{
	fractalv1.VideoEncodeSpec_H264: 1,
	fractalv1.VideoEncodeSpec_HEVC: 0.67,
	fractalv1.VideoEncodeSpec_AV1:  0.5,
}

// sourceCost is the bits a codec takes for the quality H.264 has with one. A
// codec not known is taken to be as good as H.264.
func sourceCost(codec string) float64 {
	switch codec := strings.ToLower(codec); {
	case codec == "mpeg2video":
		return 2
	case codec == "mpeg4", strings.HasPrefix(codec, "msmpeg4"), codec == "wmv1", codec == "wmv2":
		return 1.4
	case codec == "vc1", codec == "wmv3":
		return 1.2
	case codec == "hevc", codec == "vp9":
		return 0.67
	case codec == "av1":
		return 0.5
	}
	return 1
}

// sourceBitrate is the video bitrate of a source, or 0 if it cannot be told.
// Where the file does not say, it is what the audio leaves of the whole, which
// errs high as not every audio track says either.
func sourceBitrate(source *fractalv1.MediaSource) int64 {
	var whole int64
	if seconds := source.GetDuration().AsDuration().Seconds(); seconds > 0 {
		whole = int64(float64(source.GetSizeBytes()) * 8 / seconds)
	}
	rate := source.GetVideo().GetBitrateBps()
	// More than the whole file has is a tag left over from another encode.
	if rate <= 0 || whole > 0 && rate > whole {
		rate = whole
		for _, a := range source.GetAudio() {
			rate -= a.GetBitrateBps()
		}
		if rate <= 0 {
			rate = whole
		}
	}
	if rate < leastSource {
		return 0
	}
	return rate
}

// bitrateLimit is the most a rendition of the source is to average, or 0 for no
// limit. Fewer pixels than the source's need less than their share of its bits.
func bitrateLimit(source *fractalv1.MediaSource, v *fractalv1.VideoEncodeSpec) int64 {
	rate, cost := sourceBitrate(source), targetCosts[v.GetCodec()]
	if rate == 0 || cost == 0 {
		return 0
	}
	picture := source.GetVideo()
	scale := 1.0
	if v.GetWidth() > 0 && picture.GetWidth() > 0 {
		scale = min(scale, float64(v.GetWidth())/float64(picture.GetWidth()))
	}
	if v.GetHeight() > 0 && picture.GetHeight() > 0 {
		scale = min(scale, float64(v.GetHeight())/float64(picture.GetHeight()))
	}
	// The pixels to the power of 0.75.
	limit := float64(rate) * cost / sourceCost(picture.GetCodec()) * bitrateHeadroom * math.Pow(scale, 1.5)
	return max(int64(math.Round(limit)), leastLimit)
}
