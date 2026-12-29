package settings

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func secs(n int) *durationpb.Duration { return durationpb.New(time.Duration(n) * time.Second) }

// errField is the field that an INVALID_ARGUMENT error names.
func errField(t *testing.T, err error) string {
	t.Helper()
	e := apierr.From(err)
	if e.HTTPStatus() != 400 {
		t.Fatalf("error %v is not a 400", err)
	}
	// The field leads the message: "field: description".
	field, _, _ := strings.Cut(e.Message, ":")
	return field
}

func TestValidate(t *testing.T) {
	valid := func() *fractalv1.Settings {
		s := Defaults()
		s.ServerName = "Home"
		normalise(s)
		return s
	}
	if err := validate(valid(), valid()); err != nil {
		t.Fatalf("the defaults are invalid: %v", err)
	}
	for _, c := range []struct {
		name  string
		field string
		edit  func(s *fractalv1.Settings)
	}{
		{"empty name", "settings.serverName", func(s *fractalv1.Settings) { s.ServerName = "" }},
		{"long name", "settings.serverName", func(s *fractalv1.Settings) { s.ServerName = strings.Repeat("x", 101) }},
		{"language", "settings.metadataLanguage", func(s *fractalv1.Settings) { s.MetadataLanguage = "english please" }},
		{"region", "settings.metadataRegion", func(s *fractalv1.Settings) { s.MetadataRegion = "USA" }},
		{"key with space", "settings.tmdbApiKey", func(s *fractalv1.Settings) { s.TmdbApiKey = "a b" }},
		{"long key", "settings.tmdbApiKey", func(s *fractalv1.Settings) { s.TmdbApiKey = strings.Repeat("k", 1025) }},
		{"jobs", "settings.transcoding.maxConcurrentJobs", func(s *fractalv1.Settings) { s.Transcoding.MaxConcurrentJobs = -1 }},
		{"tasks", "settings.transcoding.maxConcurrentTasks", func(s *fractalv1.Settings) { s.Transcoding.MaxConcurrentTasks = 10001 }},
		{"attempts", "settings.transcoding.defaultTaskMaxAttempts", func(s *fractalv1.Settings) { s.Transcoding.DefaultTaskMaxAttempts = 101 }},
		{"segment", "settings.transcoding.segmentDuration", func(s *fractalv1.Settings) { s.Transcoding.SegmentDuration = durationpb.New(100 * time.Millisecond) }},
		{"segment long", "settings.transcoding.segmentDuration", func(s *fractalv1.Settings) { s.Transcoding.SegmentDuration = secs(61) }},
		{"policy", "settings.transcoding.storagePlacementPolicy", func(s *fractalv1.Settings) { s.Transcoding.StoragePlacementPolicy = 9 }},
		{"location id", "settings.transcoding.defaultStorageLocationId", func(s *fractalv1.Settings) { s.Transcoding.DefaultStorageLocationId = "no good!" }},
		{"fixed without location", "settings.transcoding.defaultStorageLocationId", func(s *fractalv1.Settings) {
			s.Transcoding.StoragePlacementPolicy = fractalv1.TranscodingSettings_FIXED
		}},
		{"duplicate profile", "settings.transcoding.defaultProfileIds", func(s *fractalv1.Settings) {
			s.Transcoding.DefaultProfileIds = []string{"a", "a"}
		}},
		{"bad profile id", "settings.transcoding.defaultAudioProfileIds", func(s *fractalv1.Settings) {
			s.Transcoding.DefaultAudioProfileIds = []string{"-x"}
		}},
		{"hw mode", "settings.transcoding.hardwareAcceleration.mode", func(s *fractalv1.Settings) {
			s.Transcoding.HardwareAcceleration.Mode = 9
		}},
		{"hw backend", "settings.transcoding.hardwareAcceleration.allowedBackends", func(s *fractalv1.Settings) {
			s.Transcoding.HardwareAcceleration.AllowedBackends = []fractalv1.HardwareAccelerationSettings_Backend{0}
		}},
		{"hw duplicate codec", "settings.transcoding.hardwareAcceleration.hardwareCodecs", func(s *fractalv1.Settings) {
			s.Transcoding.HardwareAcceleration.HardwareCodecs = []fractalv1.VideoEncodeSpec_Codec{1, 1}
		}},
		{"hw device", "settings.transcoding.hardwareAcceleration.device", func(s *fractalv1.Settings) {
			s.Transcoding.HardwareAcceleration.Device = "a\nb"
		}},
		{"hw sessions", "settings.transcoding.hardwareAcceleration.maxConcurrentSessions", func(s *fractalv1.Settings) {
			s.Transcoding.HardwareAcceleration.MaxConcurrentSessions = 1001
		}},
		{"hw preferred, no decode or encode", "settings.transcoding.hardwareAcceleration.hardwareEncode", func(s *fractalv1.Settings) {
			hw := s.Transcoding.HardwareAcceleration
			hw.Mode, hw.HardwareDecode, hw.HardwareEncode = fractalv1.HardwareAccelerationSettings_PREFERRED, false, false
		}},
		{"hw required, no decode or encode", "settings.transcoding.hardwareAcceleration.hardwareEncode", func(s *fractalv1.Settings) {
			hw := s.Transcoding.HardwareAcceleration
			hw.Mode, hw.HardwareDecode, hw.HardwareEncode = fractalv1.HardwareAccelerationSettings_REQUIRED, false, false
		}},
		{"streams", "settings.playback.maxConcurrentStreamsPerUser", func(s *fractalv1.Settings) { s.Playback.MaxConcurrentStreamsPerUser = -1 }},
		{"idle", "settings.playback.sessionIdleTimeout", func(s *fractalv1.Settings) { s.Playback.SessionIdleTimeout = secs(5) }},
		{"end before idle", "settings.playback.sessionEndTimeout", func(s *fractalv1.Settings) { s.Playback.SessionEndTimeout = secs(30) }},
		{"retention", "settings.playback.sessionRetention", func(s *fractalv1.Settings) { s.Playback.SessionRetention = secs(60) }},
		{"interval", "settings.trickplay.interval", func(s *fractalv1.Settings) { s.Trickplay.Interval = durationpb.New(time.Millisecond) }},
		{"odd width", "settings.trickplay.widths", func(s *fractalv1.Settings) { s.Trickplay.Widths = []int32{321} }},
		{"too many widths", "settings.trickplay.widths", func(s *fractalv1.Settings) {
			s.Trickplay.Widths = []int32{32, 64, 96, 128, 160, 192, 224, 256, 288}
		}},
		{"format", "settings.trickplay.imageFormat", func(s *fractalv1.Settings) { s.Trickplay.ImageFormat = "png" }},
		{"quality", "settings.trickplay.jpegQuality", func(s *fractalv1.Settings) { s.Trickplay.JpegQuality = 101 }},
		{"columns", "settings.trickplay.tileColumns", func(s *fractalv1.Settings) { s.Trickplay.TileColumns = 21 }},
		{"rows", "settings.trickplay.tileRows", func(s *fractalv1.Settings) { s.Trickplay.TileRows = -1 }},
		{"marker type", "settings.markers.detectTypes", func(s *fractalv1.Settings) {
			s.Markers.DetectTypes = []fractalv1.Marker_Type{fractalv1.Marker_INTRO, fractalv1.Marker_INTRO}
		}},
		{"confidence", "settings.markers.minConfidence", func(s *fractalv1.Settings) { s.Markers.MinConfidence = 1.5 }},
		{"intro order", "settings.markers.maxIntroDuration", func(s *fractalv1.Settings) { s.Markers.MaxIntroDuration = secs(5) }},
		{"edit distance", "settings.search.maxEditDistance", func(s *fractalv1.Settings) { s.Search.MaxEditDistance = 4 }},
		{"suggest", "settings.search.suggestLimit", func(s *fractalv1.Settings) { s.Search.SuggestLimit = 51 }},
		{"custom model", "settings.transcription.customModelId", func(s *fractalv1.Settings) {
			s.Transcription.Model = fractalv1.TranscriptionSettings_CUSTOM
		}},
		{"language code", "settings.transcription.languageCode", func(s *fractalv1.Settings) { s.Transcription.LanguageCode = "!!" }},
		{"beam", "settings.transcription.beamSize", func(s *fractalv1.Settings) { s.Transcription.BeamSize = 17 }},
		{"max source", "settings.transcription.maxSourceDuration", func(s *fractalv1.Settings) { s.Transcription.MaxSourceDuration = secs(10) }},
		{"extension", "settings.subtitles.sidecarExtensions", func(s *fractalv1.Settings) { s.Subtitles.SidecarExtensions = []string{".txt"} }},
		{"duplicate extension", "settings.subtitles.sidecarExtensions", func(s *fractalv1.Settings) {
			s.Subtitles.SidecarExtensions = []string{".srt", ".srt"}
		}},
		{"subtitle language", "settings.subtitles.preferredLanguageCodes", func(s *fractalv1.Settings) {
			s.Subtitles.PreferredLanguageCodes = []string{"en", "x"}
		}},
		{"alignment", "settings.subtitles.minAlignmentConfidence", func(s *fractalv1.Settings) { s.Subtitles.MinAlignmentConfidence = 2 }},
		{"offset", "settings.subtitles.maxAutoOffset", func(s *fractalv1.Settings) { s.Subtitles.MaxAutoOffset = secs(7200) }},
		{"builtin tasks", "settings.workers.builtinWorkerMaxTasks", func(s *fractalv1.Settings) { s.Workers.BuiltinWorkerMaxTasks = 65 }},
		{"lease", "settings.workers.leaseDuration", func(s *fractalv1.Settings) { s.Workers.LeaseDuration = secs(5) }},
		{"heartbeat", "settings.workers.heartbeatInterval", func(s *fractalv1.Settings) { s.Workers.HeartbeatInterval = secs(40) }},
		{"ttl", "settings.workers.ephemeralRegistrationTtl", func(s *fractalv1.Settings) { s.Workers.EphemeralRegistrationTtl = secs(5) }},
		{"poll", "settings.workers.leasePollTimeout", func(s *fractalv1.Settings) { s.Workers.LeasePollTimeout = secs(600) }},
		{"extensions", "settings.workers.maxLeaseExtensions", func(s *fractalv1.Settings) { s.Workers.MaxLeaseExtensions = -1 }},
		{"scan interval", "settings.scanning.scanInterval", func(s *fractalv1.Settings) { s.Scanning.ScanInterval = secs(60) }},
		{"pattern", "settings.scanning.ignoredPatterns", func(s *fractalv1.Settings) { s.Scanning.IgnoredPatterns = []string{""} }},
		{"cache path", "settings.imageCache.path", func(s *fractalv1.Settings) { s.ImageCache.Path = "relative/dir" }},
		{"cache path unclean", "settings.imageCache.path", func(s *fractalv1.Settings) { s.ImageCache.Path = "/a/../b" }},
		{"cache size", "settings.imageCache.maxSizeBytes", func(s *fractalv1.Settings) { s.ImageCache.MaxSizeBytes = -1 }},
		{"cache type", "settings.imageCache.cachedTypes", func(s *fractalv1.Settings) {
			s.ImageCache.CachedTypes = []fractalv1.Image_Type{fractalv1.Image_POSTER, fractalv1.Image_POSTER}
		}},
		{"access lifetime", "settings.auth.accessTokenLifetime", func(s *fractalv1.Settings) { s.Auth.AccessTokenLifetime = secs(1) }},
		{"refresh lifetime", "settings.auth.refreshTokenLifetime", func(s *fractalv1.Settings) { s.Auth.RefreshTokenLifetime = secs(60) }},
		{"password length", "settings.auth.minPasswordLength", func(s *fractalv1.Settings) { s.Auth.MinPasswordLength = 129 }},
		{"failures", "settings.auth.maxFailedSignInAttempts", func(s *fractalv1.Settings) { s.Auth.MaxFailedSignInAttempts = 101 }},
		{"lockout", "settings.auth.signInLockoutDuration", func(s *fractalv1.Settings) { s.Auth.SignInLockoutDuration = secs(100000) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := valid()
			c.edit(s)
			normalise(s)
			err := validate(s, valid())
			if err == nil {
				t.Fatal("accepted")
			}
			if got := errField(t, err); got != c.field {
				t.Errorf("error names %q, want %q: %v", got, c.field, err)
			}
			if strings.Contains(err.Error(), "a b") && c.field == "settings.tmdbApiKey" {
				t.Errorf("the error quotes the key: %v", err)
			}
		})
	}
}

func TestValidateAccepts(t *testing.T) {
	for name, edit := range map[string]func(s *fractalv1.Settings){
		"hw disabled, no decode or encode": func(s *fractalv1.Settings) {
			hw := s.Transcoding.HardwareAcceleration
			hw.Mode, hw.HardwareDecode, hw.HardwareEncode = fractalv1.HardwareAccelerationSettings_DISABLED, false, false
		},
		"hw preferred, decode only": func(s *fractalv1.Settings) {
			hw := s.Transcoding.HardwareAcceleration
			hw.Mode, hw.HardwareDecode, hw.HardwareEncode = fractalv1.HardwareAccelerationSettings_PREFERRED, true, false
		},
		"no periodic scan": func(s *fractalv1.Settings) { s.Scanning.ScanInterval = durationpb.New(0) },
		"empty region":     func(s *fractalv1.Settings) { s.MetadataRegion = "" },
		"language tag":     func(s *fractalv1.Settings) { s.MetadataLanguage = "pt-BR" },
		"a key":            func(s *fractalv1.Settings) { s.TmdbApiKey = "abcDEF123-_." },
		"absolute path":    func(s *fractalv1.Settings) { s.ImageCache.Path = "/var/cache/fractal" },
	} {
		s := Defaults()
		s.ServerName = "Home"
		edit(s)
		normalise(s)
		if err := validate(s, s); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestServerNameChecked(t *testing.T) {
	// Empty before setup: not a failure while it does not change.
	s := Defaults()
	if err := validate(s, s); err != nil {
		t.Errorf("unchanged empty name: %v", err)
	}
}

func TestKeyHint(t *testing.T) {
	for key, want := range map[string]string{
		"":                      "",
		"abcdefghijk":           "", // 11 characters
		"abcdefghijkl":          "…ijkl",
		"tmdb-0123456789abcdef": "…cdef",
	} {
		if got := keyHint(key); got != want {
			t.Errorf("keyHint(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestValidateHardwareOverride(t *testing.T) {
	err := ValidateHardwareAcceleration("transcodeProfile.hardwareAccelerationOverride", &fractalv1.HardwareAccelerationSettings{}, true)
	if err == nil || errField(t, err) != "transcodeProfile.hardwareAccelerationOverride.mode" {
		t.Errorf("mode required on an override: %v", err)
	}
	if err := ValidateHardwareAcceleration("x", &fractalv1.HardwareAccelerationSettings{}, false); err != nil {
		t.Errorf("an unset mode on settings is defaulted by normalise: %v", err)
	}
}
