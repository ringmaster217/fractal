package settings

import (
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Defaults returns the settings of a new server, with every sub-message set.
// It has no server name and no default profile IDs: the first belongs to setup
// and the second to the seeded profiles (Options.Seed).
func Defaults() *fractalv1.Settings {
	return &fractalv1.Settings{
		MetadataLanguage: "en",
		MetadataRegion:   "US",
		Transcoding:      defaultTranscoding(),
		Transcription:    defaultTranscription(),
		Subtitles:        defaultSubtitles(),
		Scanning:         defaultScanning(),
		ImageCache:       defaultImageCache(),
		Auth:             auth.DefaultSettings(),
		Workers:          defaultWorkers(),
		Playback:         defaultPlayback(),
		Trickplay:        defaultTrickplay(),
		Markers:          defaultMarkers(),
		Search:           defaultSearch(),
		Updates:          defaultUpdates(),
	}
}

func defaultUpdates() *fractalv1.SoftwareUpdateSettings {
	return &fractalv1.SoftwareUpdateSettings{InstallAutomatically: true, CheckInterval: dur(6 * time.Hour)}
}

func dur(d time.Duration) *durationpb.Duration { return durationpb.New(d) }

func defaultTranscoding() *fractalv1.TranscodingSettings {
	return &fractalv1.TranscodingSettings{
		StoragePlacementPolicy:          fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES,
		DefaultTaskMaxAttempts:          3,
		SegmentDuration:                 dur(6 * time.Second),
		HardwareAcceleration:            defaultHardware(),
		IncludeTrickplayByDefault:       true,
		IncludeMarkerDetectionByDefault: true,
	}
}

func defaultHardware() *fractalv1.HardwareAccelerationSettings {
	return &fractalv1.HardwareAccelerationSettings{
		Mode:                  fractalv1.HardwareAccelerationSettings_DISABLED,
		HardwareDecode:        true,
		HardwareEncode:        true,
		AllowSoftwareFallback: true,
	}
}

func defaultPlayback() *fractalv1.PlaybackSettings {
	return &fractalv1.PlaybackSettings{
		SessionIdleTimeout: dur(time.Minute),
		SessionEndTimeout:  dur(5 * time.Minute),
		SessionRetention:   dur(24 * time.Hour),
	}
}

func defaultTrickplay() *fractalv1.TrickplaySettings {
	return &fractalv1.TrickplaySettings{
		Enabled:     true,
		Interval:    dur(10 * time.Second),
		Widths:      []int32{320},
		ImageFormat: "jpeg",
		JpegQuality: 80,
		TileColumns: 10,
		TileRows:    10,
	}
}

func defaultMarkers() *fractalv1.MarkerSettings {
	return &fractalv1.MarkerSettings{
		Enabled:            true,
		DetectTypes:        []fractalv1.Marker_Type{fractalv1.Marker_INTRO, fractalv1.Marker_CREDITS},
		MinConfidence:      0.7,
		MinIntroDuration:   dur(10 * time.Second),
		MaxIntroDuration:   dur(300 * time.Second),
		DeriveFromChapters: true,
	}
}

func defaultSearch() *fractalv1.SearchSettings {
	return &fractalv1.SearchSettings{
		FuzzyEnabled:    true,
		MaxEditDistance: 2,
		IndexFilePaths:  true,
		IndexOverviews:  true,
		SuggestLimit:    10,
	}
}

func defaultTranscription() *fractalv1.TranscriptionSettings {
	return &fractalv1.TranscriptionSettings{
		Model:             fractalv1.TranscriptionSettings_BASE,
		WordTimestamps:    true,
		Device:            fractalv1.TranscriptionSettings_AUTO,
		ComputeType:       fractalv1.TranscriptionSettings_FLOAT16,
		VadFilter:         true,
		BeamSize:          5,
		MaxSourceDuration: dur(6 * time.Hour),
	}
}

func defaultSubtitles() *fractalv1.SubtitleSettings {
	return &fractalv1.SubtitleSettings{
		ExtractEmbeddedOnScan:            true,
		ImportSidecarFiles:               true,
		SidecarExtensions:                []string{".srt", ".ass", ".vtt"},
		AutoAlignOnImport:                true,
		AutoAlignOnTranscriptionComplete: true,
		MinAlignmentConfidence:           0.75,
		MaxAutoOffset:                    dur(300 * time.Second),
	}
}

func defaultWorkers() *fractalv1.WorkerSettings {
	return &fractalv1.WorkerSettings{
		EnableBuiltinWorker:      true,
		BuiltinWorkerMaxTasks:    1,
		LeaseDuration:            dur(60 * time.Second),
		HeartbeatInterval:        dur(15 * time.Second),
		EphemeralRegistrationTtl: dur(120 * time.Second),
		LeasePollTimeout:         dur(30 * time.Second),
	}
}

func defaultScanning() *fractalv1.ScanSettings {
	return &fractalv1.ScanSettings{
		ScanOnStartup: true,
		ScanInterval:  dur(6 * time.Hour),
	}
}

func defaultImageCache() *fractalv1.ImageCacheSettings {
	return &fractalv1.ImageCacheSettings{
		DownloadOnScan: true,
		CachedTypes: []fractalv1.Image_Type{
			fractalv1.Image_POSTER, fractalv1.Image_BACKDROP, fractalv1.Image_LOGO,
			fractalv1.Image_STILL, fractalv1.Image_PROFILE,
		},
		AllowAnonymousImages: true,
	}
}

// normalise makes the settings complete: a sub-message that is nil becomes its
// defaults, and a field of one that is set but left at zero takes its default,
// except where zero has a meaning of its own (an unlimited cap, "no periodic
// scan"). Booleans are left as they are. It also trims the text fields that
// have a canonical form. See the package comment.
func normalise(s *fractalv1.Settings) {
	s.ServerName = strings.TrimSpace(s.ServerName)
	s.TmdbApiKey = strings.TrimSpace(s.TmdbApiKey)
	s.MetadataRegion = strings.ToUpper(strings.TrimSpace(s.MetadataRegion))
	if s.MetadataLanguage == "" {
		s.MetadataLanguage = "en"
	}

	if s.Transcoding == nil {
		s.Transcoding = defaultTranscoding()
	}
	t := s.Transcoding
	if t.StoragePlacementPolicy == fractalv1.TranscodingSettings_STORAGE_PLACEMENT_POLICY_UNSPECIFIED {
		t.StoragePlacementPolicy = fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES
	}
	if t.DefaultTaskMaxAttempts == 0 {
		t.DefaultTaskMaxAttempts = 3
	}
	fillDuration(&t.SegmentDuration, 6*time.Second)
	if t.HardwareAcceleration == nil {
		t.HardwareAcceleration = defaultHardware()
	}
	if t.HardwareAcceleration.Mode == fractalv1.HardwareAccelerationSettings_MODE_UNSPECIFIED {
		t.HardwareAcceleration.Mode = fractalv1.HardwareAccelerationSettings_DISABLED
	}

	if s.Playback == nil {
		s.Playback = defaultPlayback()
	}
	fillDuration(&s.Playback.SessionIdleTimeout, time.Minute)
	fillDuration(&s.Playback.SessionEndTimeout, 5*time.Minute)
	fillDuration(&s.Playback.SessionRetention, 24*time.Hour)

	if s.Trickplay == nil {
		s.Trickplay = defaultTrickplay()
	}
	tp := s.Trickplay
	fillDuration(&tp.Interval, 10*time.Second)
	if len(tp.Widths) == 0 {
		tp.Widths = []int32{320}
	}
	if tp.ImageFormat == "" {
		tp.ImageFormat = "jpeg"
	}
	fillInt(&tp.JpegQuality, 80)
	fillInt(&tp.TileColumns, 10)
	fillInt(&tp.TileRows, 10)

	if s.Markers == nil {
		s.Markers = defaultMarkers()
	}
	m := s.Markers
	if len(m.DetectTypes) == 0 {
		m.DetectTypes = defaultMarkers().DetectTypes
	}
	if m.MinConfidence == 0 {
		m.MinConfidence = 0.7
	}
	fillDuration(&m.MinIntroDuration, 10*time.Second)
	fillDuration(&m.MaxIntroDuration, 300*time.Second)

	if s.Search == nil {
		s.Search = defaultSearch()
	}
	fillInt(&s.Search.MaxEditDistance, 2)
	fillInt(&s.Search.SuggestLimit, 10)

	if s.Transcription == nil {
		s.Transcription = defaultTranscription()
	}
	tr := s.Transcription
	if tr.Model == fractalv1.TranscriptionSettings_WHISPER_MODEL_UNSPECIFIED {
		tr.Model = fractalv1.TranscriptionSettings_BASE
	}
	if tr.Device == fractalv1.TranscriptionSettings_DEVICE_UNSPECIFIED {
		tr.Device = fractalv1.TranscriptionSettings_AUTO
	}
	if tr.ComputeType == fractalv1.TranscriptionSettings_COMPUTE_TYPE_UNSPECIFIED {
		tr.ComputeType = fractalv1.TranscriptionSettings_FLOAT16
	}
	fillInt(&tr.BeamSize, 5)
	fillDuration(&tr.MaxSourceDuration, 6*time.Hour)

	if s.Subtitles == nil {
		s.Subtitles = defaultSubtitles()
	}
	sub := s.Subtitles
	if len(sub.SidecarExtensions) == 0 {
		sub.SidecarExtensions = defaultSubtitles().SidecarExtensions
	}
	for i, ext := range sub.SidecarExtensions {
		sub.SidecarExtensions[i] = strings.ToLower(strings.TrimSpace(ext))
	}
	if sub.MinAlignmentConfidence == 0 {
		sub.MinAlignmentConfidence = 0.75
	}
	fillDuration(&sub.MaxAutoOffset, 300*time.Second)

	if s.Workers == nil {
		s.Workers = defaultWorkers()
	}
	w := s.Workers
	fillInt(&w.BuiltinWorkerMaxTasks, 1)
	fillDuration(&w.LeaseDuration, 60*time.Second)
	fillDuration(&w.HeartbeatInterval, 15*time.Second)
	fillDuration(&w.EphemeralRegistrationTtl, 120*time.Second)
	fillDuration(&w.LeasePollTimeout, 30*time.Second)

	if s.Scanning == nil {
		s.Scanning = defaultScanning()
	}

	if s.Updates == nil {
		s.Updates = defaultUpdates()
	}

	if s.ImageCache == nil {
		s.ImageCache = defaultImageCache()
	}
	if len(s.ImageCache.CachedTypes) == 0 {
		s.ImageCache.CachedTypes = defaultImageCache().CachedTypes
	}

	s.Auth = auth.FillSettings(s.Auth)
}

func fillInt(p *int32, def int32) {
	if *p == 0 {
		*p = def
	}
}

func fillDuration(p **durationpb.Duration, def time.Duration) {
	if *p == nil || (*p).AsDuration() == 0 {
		*p = dur(def)
	}
}

// clone is proto.Clone for a Settings.
func clone(s *fractalv1.Settings) *fractalv1.Settings { return proto.CloneOf(s) }
