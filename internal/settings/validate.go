package settings

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// day is 24 hours.
const day = 24 * time.Hour

var languageTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{1,8})*$`)

// ValidLanguageTag reports whether s has the form of a language tag, such as
// "en" or "pt-BR", of at most 35 bytes.
func ValidLanguageTag(s string) bool { return len(s) <= 35 && languageTag.MatchString(s) }

// checker records the first problem it is told of. Paths are those of the JSON
// resource, under prefix.
type checker struct {
	prefix string
	err    error
}

func (c *checker) fail(field, format string, args ...any) {
	if c.err == nil {
		c.err = apierr.InvalidField(c.prefix+field, format, args...)
	}
}

func (c *checker) ok(cond bool, field, format string, args ...any) {
	if !cond {
		c.fail(field, format, args...)
	}
}

func (c *checker) intIn(field string, v int64, lo, hi int64) {
	c.ok(v >= lo && v <= hi, field, "must be between %d and %d", lo, hi)
}

func (c *checker) durIn(field string, d *durationpb.Duration, lo, hi time.Duration) {
	v := d.AsDuration()
	c.ok(d.IsValid() && v >= lo && v <= hi, field, "must be between %s and %s", lo, hi)
}

func (c *checker) floatIn(field string, v, lo, hi float64) {
	c.ok(v > lo && v <= hi, field, "must be greater than %g and at most %g", lo, hi)
}

// text checks a string that is shown or passed on: valid UTF-8, no control
// characters, at most max bytes.
func (c *checker) text(field, v string, max int) {
	c.ok(len(v) <= max, field, "must be at most %d bytes", max)
	c.ok(utf8.ValidString(v), field, "must be valid UTF-8")
	c.ok(!strings.ContainsFunc(v, unicode.IsControl), field, "must not contain control characters")
}

func (c *checker) tags(field string, v []string, max int) {
	c.ok(len(v) <= max, field, "must have at most %d entries", max)
	for _, t := range v {
		c.ok(ValidLanguageTag(t), field, "%q is not a language tag", t)
	}
}

func unique[T comparable](v []T) bool {
	seen := make(map[T]bool, len(v))
	for _, x := range v {
		if seen[x] {
			return false
		}
		seen[x] = true
	}
	return true
}

// validate checks the settings after normalise. old is what they were before
// the change: the server name is checked only if it differs, as it is empty
// before setup. The error names the offending field and never quotes the TMDB
// key.
func validate(s, old *fractalv1.Settings) error {
	c := &checker{prefix: "settings."}
	if s.ServerName != old.GetServerName() {
		n := utf8.RuneCountInString(s.ServerName)
		c.ok(n >= 1 && n <= 100 && utf8.ValidString(s.ServerName) && !strings.ContainsFunc(s.ServerName, unicode.IsControl),
			"serverName", "must be 1 to 100 characters, without control characters")
	}
	c.ok(ValidLanguageTag(s.MetadataLanguage), "metadataLanguage", "must be a language tag such as \"en\" or \"pt-BR\"")
	c.ok(s.MetadataRegion == "" || (len(s.MetadataRegion) == 2 && isLetters(s.MetadataRegion)),
		"metadataRegion", "must be empty or a two-letter country code")
	c.ok(s.TmdbApiKey == "" || (len(s.TmdbApiKey) <= 1024 && isPrintableASCII(s.TmdbApiKey)),
		"tmdbApiKey", "must be 1 to 1024 printable ASCII characters, or empty to remove it")
	if c.err != nil {
		return c.err
	}
	for _, f := range []func(*checker, *fractalv1.Settings){
		validateTranscoding, validatePlayback, validateTrickplay, validateMarkers, validateSearch,
		validateTranscription, validateSubtitles, validateWorkers, validateScanning, validateImageCache,
		validateAuth, validateUpdates,
	} {
		f(c, s)
		if c.err != nil {
			return c.err
		}
	}
	return nil
}

func isLetters(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') })
}

func isPrintableASCII(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x21 || r > 0x7e })
}

func validateTranscoding(c *checker, s *fractalv1.Settings) {
	t := s.Transcoding
	c.intIn("transcoding.maxConcurrentJobs", int64(t.MaxConcurrentJobs), 0, 10000)
	c.intIn("transcoding.maxConcurrentTasks", int64(t.MaxConcurrentTasks), 0, 10000)
	c.intIn("transcoding.defaultTaskMaxAttempts", int64(t.DefaultTaskMaxAttempts), 1, 100)
	c.durIn("transcoding.segmentDuration", t.SegmentDuration, time.Second, time.Minute)
	c.ok(t.StoragePlacementPolicy == fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES ||
		t.StoragePlacementPolicy == fractalv1.TranscodingSettings_FIXED,
		"transcoding.storagePlacementPolicy", "is not a known policy")
	c.ok(t.DefaultStorageLocationId == "" || store.ValidID(t.DefaultStorageLocationId),
		"transcoding.defaultStorageLocationId", "is not a storage location ID")
	c.ok(t.StoragePlacementPolicy != fractalv1.TranscodingSettings_FIXED || t.DefaultStorageLocationId != "",
		"transcoding.defaultStorageLocationId", "is required when storagePlacementPolicy is FIXED")
	for _, l := range []struct {
		field string
		ids   []string
	}{
		{"transcoding.defaultProfileIds", t.DefaultProfileIds},
		{"transcoding.defaultAudioProfileIds", t.DefaultAudioProfileIds},
	} {
		c.ok(len(l.ids) <= 32, l.field, "must have at most 32 entries")
		c.ok(unique(l.ids), l.field, "must not repeat an ID")
		for _, id := range l.ids {
			c.ok(store.ValidID(id), l.field, "%q is not a profile ID", id)
		}
	}
	if c.err == nil {
		c.err = ValidateHardwareAcceleration("settings.transcoding.hardwareAcceleration", t.HardwareAcceleration, false)
	}
}

// ValidateHardwareAcceleration checks hardware acceleration settings, those of
// Settings.transcoding or the override of a transcode profile (override is
// true: its mode is then required rather than defaulted). field is the JSON
// path the errors name.
func ValidateHardwareAcceleration(field string, hw *fractalv1.HardwareAccelerationSettings, override bool) error {
	c := &checker{}
	at := func(name string) string { return field + "." + name }
	mode := hw.GetMode()
	switch mode {
	case fractalv1.HardwareAccelerationSettings_DISABLED,
		fractalv1.HardwareAccelerationSettings_PREFERRED,
		fractalv1.HardwareAccelerationSettings_REQUIRED:
	case fractalv1.HardwareAccelerationSettings_MODE_UNSPECIFIED:
		c.ok(!override, at("mode"), "is required")
	default:
		c.fail(at("mode"), "is not a known mode")
	}
	for _, b := range hw.GetAllowedBackends() {
		c.ok(b != fractalv1.HardwareAccelerationSettings_BACKEND_UNSPECIFIED && fractalv1.HardwareAccelerationSettings_Backend_name[int32(b)] != "",
			at("allowedBackends"), "has an unknown backend")
	}
	c.ok(unique(hw.GetAllowedBackends()), at("allowedBackends"), "must not repeat a backend")
	for _, k := range hw.GetHardwareCodecs() {
		c.ok(k != fractalv1.VideoEncodeSpec_CODEC_UNSPECIFIED && fractalv1.VideoEncodeSpec_Codec_name[int32(k)] != "",
			at("hardwareCodecs"), "has an unknown codec")
	}
	c.ok(unique(hw.GetHardwareCodecs()), at("hardwareCodecs"), "must not repeat a codec")
	c.text(at("device"), hw.GetDevice(), 255)
	c.intIn(at("maxConcurrentSessions"), int64(hw.GetMaxConcurrentSessions()), 0, 1000)
	if mode != fractalv1.HardwareAccelerationSettings_DISABLED && mode != fractalv1.HardwareAccelerationSettings_MODE_UNSPECIFIED {
		c.ok(hw.GetHardwareDecode() || hw.GetHardwareEncode(), at("hardwareEncode"),
			"hardware decode or encode must be on when mode is not DISABLED, or the hardware would never be used")
	}
	return c.err
}

func validatePlayback(c *checker, s *fractalv1.Settings) {
	p := s.Playback
	c.intIn("playback.maxConcurrentStreamsPerUser", int64(p.MaxConcurrentStreamsPerUser), 0, 10000)
	c.intIn("playback.maxConcurrentStreamsTotal", int64(p.MaxConcurrentStreamsTotal), 0, 10000)
	c.durIn("playback.sessionIdleTimeout", p.SessionIdleTimeout, 10*time.Second, time.Hour)
	c.durIn("playback.sessionEndTimeout", p.SessionEndTimeout, 10*time.Second, day)
	c.ok(p.SessionEndTimeout.AsDuration() > p.SessionIdleTimeout.AsDuration(),
		"playback.sessionEndTimeout", "must be longer than sessionIdleTimeout")
	c.durIn("playback.sessionRetention", p.SessionRetention, time.Hour, 365*day)
}

func validateTrickplay(c *checker, s *fractalv1.Settings) {
	t := s.Trickplay
	c.durIn("trickplay.interval", t.Interval, time.Second, 10*time.Minute)
	c.intIn("trickplay.widths", int64(len(t.Widths)), 1, 8)
	c.ok(unique(t.Widths), "trickplay.widths", "must not repeat a width")
	for _, w := range t.Widths {
		c.ok(w >= 32 && w <= 1920 && w%2 == 0, "trickplay.widths", "each width must be even and between 32 and 1920")
	}
	c.ok(t.ImageFormat == "jpeg" || t.ImageFormat == "webp", "trickplay.imageFormat", "must be \"jpeg\" or \"webp\"")
	c.intIn("trickplay.jpegQuality", int64(t.JpegQuality), 1, 100)
	c.intIn("trickplay.tileColumns", int64(t.TileColumns), 1, 20)
	c.intIn("trickplay.tileRows", int64(t.TileRows), 1, 20)
}

func validateMarkers(c *checker, s *fractalv1.Settings) {
	m := s.Markers
	for _, t := range m.DetectTypes {
		c.ok(t != fractalv1.Marker_TYPE_UNSPECIFIED && fractalv1.Marker_Type_name[int32(t)] != "",
			"markers.detectTypes", "has an unknown marker type")
	}
	c.ok(unique(m.DetectTypes), "markers.detectTypes", "must not repeat a type")
	c.floatIn("markers.minConfidence", m.MinConfidence, 0, 1)
	c.durIn("markers.minIntroDuration", m.MinIntroDuration, time.Second, 30*time.Minute)
	c.durIn("markers.maxIntroDuration", m.MaxIntroDuration, time.Second, 30*time.Minute)
	c.ok(m.MinIntroDuration.AsDuration() < m.MaxIntroDuration.AsDuration(),
		"markers.maxIntroDuration", "must be longer than minIntroDuration")
}

func validateSearch(c *checker, s *fractalv1.Settings) {
	c.intIn("search.maxEditDistance", int64(s.Search.MaxEditDistance), 1, 3)
	c.intIn("search.suggestLimit", int64(s.Search.SuggestLimit), 1, 50)
}

func validateTranscription(c *checker, s *fractalv1.Settings) {
	t := s.Transcription
	c.ok(fractalv1.TranscriptionSettings_WhisperModel_name[int32(t.Model)] != "", "transcription.model", "is not a known model")
	c.ok(fractalv1.TranscriptionSettings_Device_name[int32(t.Device)] != "", "transcription.device", "is not a known device")
	c.ok(fractalv1.TranscriptionSettings_ComputeType_name[int32(t.ComputeType)] != "", "transcription.computeType", "is not a known compute type")
	c.text("transcription.customModelId", t.CustomModelId, 255)
	c.ok(t.Model != fractalv1.TranscriptionSettings_CUSTOM || t.CustomModelId != "",
		"transcription.customModelId", "is required when model is CUSTOM")
	c.ok(!strings.ContainsAny(t.CustomModelId, `/\`), "transcription.customModelId", "is the name of a model, not a path")
	c.ok(t.LanguageCode == "" || ValidLanguageTag(t.LanguageCode), "transcription.languageCode", "must be empty or a language tag")
	c.intIn("transcription.beamSize", int64(t.BeamSize), 1, 16)
	c.durIn("transcription.maxSourceDuration", t.MaxSourceDuration, time.Minute, 48*time.Hour)
}

// SidecarExtensions are the subtitle formats that can be imported from a file
// next to the media.
var SidecarExtensions = []string{".srt", ".vtt", ".ass", ".ssa"}

func validateSubtitles(c *checker, s *fractalv1.Settings) {
	t := s.Subtitles
	for _, e := range t.SidecarExtensions {
		c.ok(slices.Contains(SidecarExtensions, e), "subtitles.sidecarExtensions",
			"%q is not one of %s", e, strings.Join(SidecarExtensions, ", "))
	}
	c.ok(unique(t.SidecarExtensions), "subtitles.sidecarExtensions", "must not repeat an extension")
	c.tags("subtitles.preferredLanguageCodes", t.PreferredLanguageCodes, 32)
	c.floatIn("subtitles.minAlignmentConfidence", t.MinAlignmentConfidence, 0, 1)
	c.durIn("subtitles.maxAutoOffset", t.MaxAutoOffset, time.Second, time.Hour)
}

func validateWorkers(c *checker, s *fractalv1.Settings) {
	w := s.Workers
	c.intIn("workers.builtinWorkerMaxTasks", int64(w.BuiltinWorkerMaxTasks), 1, 64)
	c.durIn("workers.leaseDuration", w.LeaseDuration, 10*time.Second, time.Hour)
	c.durIn("workers.heartbeatInterval", w.HeartbeatInterval, time.Second, w.LeaseDuration.AsDuration()/2)
	c.durIn("workers.ephemeralRegistrationTtl", w.EphemeralRegistrationTtl, 30*time.Second, day)
	c.durIn("workers.leasePollTimeout", w.LeasePollTimeout, time.Second, 5*time.Minute)
	c.intIn("workers.maxLeaseExtensions", int64(w.MaxLeaseExtensions), 0, 1<<30)
}

func validateScanning(c *checker, s *fractalv1.Settings) {
	sc := s.Scanning
	// 0 means no periodic scan.
	if sc.ScanInterval.AsDuration() != 0 || (sc.ScanInterval != nil && !sc.ScanInterval.IsValid()) {
		c.durIn("scanning.scanInterval", sc.ScanInterval, 5*time.Minute, 30*day)
	}
	c.ok(len(sc.IgnoredPatterns) <= 100, "scanning.ignoredPatterns", "must have at most 100 entries")
	for _, p := range sc.IgnoredPatterns {
		c.ok(len(p) >= 1 && len(p) <= 255 && utf8.ValidString(p) && !strings.ContainsRune(p, 0),
			"scanning.ignoredPatterns", "each pattern must be 1 to 255 bytes of text without NUL")
	}
}

func validateUpdates(c *checker, s *fractalv1.Settings) {
	// 0 means never check.
	if d := s.Updates.CheckInterval; d.AsDuration() != 0 || (d != nil && !d.IsValid()) {
		c.durIn("updates.checkInterval", d, time.Hour, 7*day)
	}
}

func validateImageCache(c *checker, s *fractalv1.Settings) {
	ic := s.ImageCache
	c.text("imageCache.path", ic.Path, 4096)
	c.ok(ic.Path == "" || (filepath.IsAbs(ic.Path) && filepath.Clean(ic.Path) == ic.Path),
		"imageCache.path", "must be empty or a clean absolute path")
	c.ok(ic.MaxSizeBytes >= 0, "imageCache.maxSizeBytes", "must not be negative")
	for _, t := range ic.CachedTypes {
		c.ok(t != fractalv1.Image_TYPE_UNSPECIFIED && fractalv1.Image_Type_name[int32(t)] != "",
			"imageCache.cachedTypes", "has an unknown image type")
	}
	c.ok(unique(ic.CachedTypes), "imageCache.cachedTypes", "must not repeat a type")
}

func validateAuth(c *checker, s *fractalv1.Settings) {
	a := s.Auth
	c.durIn("auth.accessTokenLifetime", a.AccessTokenLifetime, time.Minute, day)
	c.durIn("auth.refreshTokenLifetime", a.RefreshTokenLifetime, time.Hour, 365*day)
	c.durIn("auth.deliveryTokenLifetime", a.DeliveryTokenLifetime, time.Minute, 7*day)
	c.durIn("auth.workerTokenLifetime", a.WorkerTokenLifetime, time.Minute, day)
	c.durIn("auth.signInLockoutDuration", a.SignInLockoutDuration, time.Second, day)
	c.intIn("auth.minPasswordLength", int64(a.MinPasswordLength), 1, 128)
	c.intIn("auth.maxFailedSignInAttempts", int64(a.MaxFailedSignInAttempts), 1, 100)
}

// keyHint is the TMDB key as shown to clients: its last four characters, if it
// is long enough that they give nothing away.
func keyHint(key string) string {
	if len(key) < 12 {
		return ""
	}
	return fmt.Sprintf("…%s", key[len(key)-4:])
}
