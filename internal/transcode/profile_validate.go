package transcode

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
)

// fieldPrefix starts the field paths that profile errors name.
const fieldPrefix = "transcodeProfile."

var (
	// A directory holds audio as {profile}-a{streamIndex} (spec B5), so a profile
	// ID of that form could share a directory with another profile's stream.
	audioDirSuffix = regexp.MustCompile(`(?i)-a[0-9]+$`)
	encoderArg     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.]{0,63}$`)
	selectorKey    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,62}$`)
)

// ValidateProfileID checks the ID of a profile to be created: the form of an ID
// (store.ValidID) that is not reserved in any case. A directory named by the ID
// would collide on a case-insensitive filesystem.
func ValidateProfileID(id string) error {
	switch {
	case id == "":
		return apierr.InvalidField("id", "is required: name the profile with ?id=")
	case !store.ValidID(id):
		return apierr.InvalidField("id", "must be 1 to 63 letters, digits, '_' or '-', starting with a letter or digit")
	}
	switch strings.ToLower(id) {
	case "trickplay", "transcript", "subtitles":
		return apierr.InvalidField("id", "%q is reserved", id)
	}
	if audioDirSuffix.MatchString(id) {
		return apierr.InvalidField("id", "must not end in -a followed by digits, which names an audio stream's directory")
	}
	return nil
}

// normaliseProfile fills what a client may leave out. id must be set.
func normaliseProfile(p *fractalv1.TranscodeProfile) {
	p.DisplayName = strings.TrimSpace(p.DisplayName)
	if p.DisplayName == "" {
		p.DisplayName = p.Id
	}
	if p.Packaging == nil {
		p.Packaging = &fractalv1.PackagingSpec{}
	}
	switch p.Kind {
	case fractalv1.TranscodeProfile_VIDEO:
		if p.DynamicRangeHandling == fractalv1.TranscodeProfile_DYNAMIC_RANGE_HANDLING_UNSPECIFIED {
			p.DynamicRangeHandling = fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP
		}
	case fractalv1.TranscodeProfile_AUDIO:
		if p.AudioTracks == nil {
			p.AudioTracks = &fractalv1.AudioTrackSelection{}
		}
		if p.AudioTracks.Mode == fractalv1.AudioTrackSelection_MODE_UNSPECIFIED {
			p.AudioTracks.Mode = fractalv1.AudioTrackSelection_ALL
		}
	}
}

// validateProfile checks a normalised profile. The error names the field.
func validateProfile(p *fractalv1.TranscodeProfile) error {
	c := &checker{}
	n := utf8.RuneCountInString(p.DisplayName)
	c.ok(n >= 1 && n <= 100 && !strings.ContainsFunc(p.DisplayName, unicode.IsControl), "displayName", "must be 1 to 100 characters, without control characters")
	c.ok(utf8.RuneCountInString(p.Description) <= 1000 && utf8.ValidString(p.Description), "description", "must be at most 1000 characters")

	switch p.Kind {
	case fractalv1.TranscodeProfile_VIDEO:
		c.ok(p.Video != nil, "video", "is required when kind is VIDEO")
		c.ok(p.Audio == nil, "audio", "must not be set when kind is VIDEO: a profile carries video or audio, not both")
		c.ok(p.AudioTracks == nil, "audioTracks", "applies to AUDIO profiles only")
		c.ok(p.DynamicRangeHandling != fractalv1.TranscodeProfile_DYNAMIC_RANGE_HANDLING_UNSPECIFIED &&
			fractalv1.TranscodeProfile_DynamicRangeHandling_name[int32(p.DynamicRangeHandling)] != "",
			"dynamicRangeHandling", "is not a known value")
	case fractalv1.TranscodeProfile_AUDIO:
		c.ok(p.Audio != nil, "audio", "is required when kind is AUDIO")
		c.ok(p.Video == nil, "video", "must not be set when kind is AUDIO: a profile carries video or audio, not both")
		c.ok(p.DynamicRangeHandling == fractalv1.TranscodeProfile_DYNAMIC_RANGE_HANDLING_UNSPECIFIED,
			"dynamicRangeHandling", "applies to VIDEO profiles only")
		c.ok(!p.SkipIfSourceSdr, "skipIfSourceSdr", "applies to VIDEO profiles only")
	default:
		c.fail("kind", "is required: VIDEO or AUDIO")
	}
	if c.err != nil {
		return c.err
	}
	if p.Video != nil {
		validateVideo(c, p.Video)
	}
	if p.Audio != nil {
		validateAudio(c, p.Audio)
		validateTracks(c, p.AudioTracks)
	}
	if c.err != nil {
		return c.err
	}
	if p.HardwareAccelerationOverride != nil {
		if err := settings.ValidateHardwareAcceleration(fieldPrefix+"hardwareAccelerationOverride", p.HardwareAccelerationOverride, true); err != nil {
			return err
		}
	}
	c.ok(len(p.WorkerSelector) <= 32, "workerSelector", "must have at most 32 entries")
	for k, v := range p.WorkerSelector {
		c.ok(selectorKey.MatchString(k), "workerSelector", "key %q is not a label name", k)
		c.ok(len(v) <= 255 && utf8.ValidString(v), "workerSelector", "the value of %q must be at most 255 bytes of text", k)
	}
	return c.err
}

type checker struct{ err error }

func (c *checker) fail(field, format string, args ...any) {
	if c.err == nil {
		c.err = apierr.InvalidField(fieldPrefix+field, format, args...)
	}
}

func (c *checker) ok(cond bool, field, format string, args ...any) {
	if !cond {
		c.fail(field, format, args...)
	}
}

func (c *checker) intIn(field string, v, lo, hi int64) {
	c.ok(v >= lo && v <= hi, field, "must be between %d and %d", lo, hi)
}

// arg checks a value that is handed to ffmpeg as an argument.
func (c *checker) arg(field, v string) {
	c.ok(v == "" || encoderArg.MatchString(v), field, "must be empty or letters, digits, '_' and '.', starting with a letter or digit")
}

func validateVideo(c *checker, v *fractalv1.VideoEncodeSpec) {
	c.ok(v.Codec != fractalv1.VideoEncodeSpec_CODEC_UNSPECIFIED && fractalv1.VideoEncodeSpec_Codec_name[int32(v.Codec)] != "",
		"video.codec", "is required: H264, HEVC or AV1")
	c.ok(v.Width >= 16 && v.Width <= 16384 && v.Width%2 == 0, "video.width", "must be even and between 16 and 16384")
	c.ok(v.Height >= 16 && v.Height <= 16384 && v.Height%2 == 0, "video.height", "must be even and between 16 and 16384")
	c.intIn("video.bitrateBps", v.BitrateBps, 1_000, 1_000_000_000)
	c.ok(v.MaxBitrateBps == 0 || (v.MaxBitrateBps >= v.BitrateBps && v.MaxBitrateBps <= 1_000_000_000),
		"video.maxBitrateBps", "must be 0 or between bitrateBps and 1000000000")
	if v.Crf != nil {
		hi := int64(51)
		if v.Codec == fractalv1.VideoEncodeSpec_AV1 {
			hi = 63
		}
		c.intIn("video.crf", int64(*v.Crf), 0, hi)
	}
	c.ok(v.MaxFrameRate >= 0 && v.MaxFrameRate <= 240, "video.maxFrameRate", "must be 0 or at most 240")
	c.arg("video.encoder", v.Encoder)
	c.arg("video.preset", v.Preset)
	c.arg("video.pixelFormat", v.PixelFormat)
	c.arg("video.profile", v.Profile)
	c.arg("video.level", v.Level)
}

func validateAudio(c *checker, a *fractalv1.AudioEncodeSpec) {
	c.ok(a.Codec != fractalv1.AudioEncodeSpec_CODEC_UNSPECIFIED && fractalv1.AudioEncodeSpec_Codec_name[int32(a.Codec)] != "",
		"audio.codec", "is required: AAC or OPUS")
	c.intIn("audio.bitrateBps", a.BitrateBps, 8_000, 1_500_000)
	c.intIn("audio.channels", int64(a.Channels), 0, 8)
	c.ok(a.SampleRateHz == 0 || (a.SampleRateHz >= 8000 && a.SampleRateHz <= 192000), "audio.sampleRateHz", "must be 0 or between 8000 and 192000")
	c.arg("audio.encoder", a.Encoder)
}

func validateTracks(c *checker, t *fractalv1.AudioTrackSelection) {
	c.ok(fractalv1.AudioTrackSelection_Mode_name[int32(t.Mode)] != "" && t.Mode != fractalv1.AudioTrackSelection_MODE_UNSPECIFIED,
		"audioTracks.mode", "is not a known mode")
	byLanguage := t.Mode == fractalv1.AudioTrackSelection_BY_LANGUAGE || t.Mode == fractalv1.AudioTrackSelection_ORIGINAL_PLUS_PREFERRED
	c.ok(!byLanguage || len(t.LanguageCodes) > 0, "audioTracks.languageCodes", "is required for this mode")
	c.ok(len(t.LanguageCodes) <= 16, "audioTracks.languageCodes", "must have at most 16 entries")
	for _, l := range t.LanguageCodes {
		c.ok(settings.ValidLanguageTag(l), "audioTracks.languageCodes", "%q is not a language tag", l)
	}
	c.intIn("audioTracks.maxTracks", int64(t.MaxTracks), 0, 64)
	c.intIn("audioTracks.maxChannels", int64(t.MaxChannels), 0, 8)
}
