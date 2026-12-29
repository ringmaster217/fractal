package settings

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The defaults that the spec states (sections 7.2 to 7.6), written out here
// rather than read from Defaults, so that the test does not compare it with
// itself.
func TestDefaultsMatchSpec(t *testing.T) {
	d := Defaults()
	secs := func(n int) *durationpb.Duration { return durationpb.New(time.Duration(n) * time.Second) }
	for name, c := range map[string]struct{ got, want any }{
		"placement":           {d.Transcoding.StoragePlacementPolicy, fractalv1.TranscodingSettings_MOST_AVAILABLE_BYTES},
		"idle timeout":        {d.Playback.SessionIdleTimeout.AsDuration(), time.Minute},
		"end timeout":         {d.Playback.SessionEndTimeout.AsDuration(), 5 * time.Minute},
		"retention":           {d.Playback.SessionRetention.AsDuration(), 24 * time.Hour},
		"trickplay interval":  {d.Trickplay.Interval.AsDuration(), 10 * time.Second},
		"trickplay widths":    {d.Trickplay.Widths, []int32{320}},
		"trickplay format":    {d.Trickplay.ImageFormat, "jpeg"},
		"jpeg quality":        {d.Trickplay.JpegQuality, int32(80)},
		"tile columns":        {d.Trickplay.TileColumns, int32(10)},
		"tile rows":           {d.Trickplay.TileRows, int32(10)},
		"marker types":        {d.Markers.DetectTypes, []fractalv1.Marker_Type{fractalv1.Marker_INTRO, fractalv1.Marker_CREDITS}},
		"min confidence":      {d.Markers.MinConfidence, 0.7},
		"min intro":           {d.Markers.MinIntroDuration.AsDuration(), 10 * time.Second},
		"max intro":           {d.Markers.MaxIntroDuration.AsDuration(), 300 * time.Second},
		"edit distance":       {d.Search.MaxEditDistance, int32(2)},
		"index file paths":    {d.Search.IndexFilePaths, true},
		"index overviews":     {d.Search.IndexOverviews, true},
		"suggest limit":       {d.Search.SuggestLimit, int32(10)},
		"sidecar extensions":  {d.Subtitles.SidecarExtensions, []string{".srt", ".ass", ".vtt"}},
		"alignment":           {d.Subtitles.MinAlignmentConfidence, 0.75},
		"max auto offset":     {d.Subtitles.MaxAutoOffset.AsDuration(), 300 * time.Second},
		"lease":               {d.Workers.LeaseDuration.AsDuration(), secs(60).AsDuration()},
		"heartbeat":           {d.Workers.HeartbeatInterval.AsDuration(), 15 * time.Second},
		"ephemeral ttl":       {d.Workers.EphemeralRegistrationTtl.AsDuration(), 120 * time.Second},
		"poll timeout":        {d.Workers.LeasePollTimeout.AsDuration(), 30 * time.Second},
		"anonymous images":    {d.ImageCache.AllowAnonymousImages, true},
		"access lifetime":     {d.Auth.AccessTokenLifetime.AsDuration(), time.Hour},
		"refresh lifetime":    {d.Auth.RefreshTokenLifetime.AsDuration(), 30 * 24 * time.Hour},
		"delivery lifetime":   {d.Auth.DeliveryTokenLifetime.AsDuration(), 8 * time.Hour},
		"min password length": {d.Auth.MinPasswordLength, int32(8)},
		"max failures":        {d.Auth.MaxFailedSignInAttempts, int32(5)},
		"lockout":             {d.Auth.SignInLockoutDuration.AsDuration(), 15 * time.Minute},
		"api keys":            {d.Auth.AllowApiKeys, true},
	} {
		if !equalAny(c.got, c.want) {
			t.Errorf("%s = %v, want %v", name, c.got, c.want)
		}
	}
}

func equalAny(a, b any) bool {
	switch x := a.(type) {
	case []int32:
		return slices.Equal(x, b.([]int32))
	case []string:
		return slices.Equal(x, b.([]string))
	case []fractalv1.Marker_Type:
		return slices.Equal(x, b.([]fractalv1.Marker_Type))
	}
	return a == b
}

// The defaults that the spec leaves open and that were decided (plan 6.1).
func TestDefaultsDecided(t *testing.T) {
	d := Defaults()
	hw := d.Transcoding.HardwareAcceleration
	for name, c := range map[string]struct{ got, want any }{
		"language":            {d.MetadataLanguage, "en"},
		"region":              {d.MetadataRegion, "US"},
		"max jobs":            {d.Transcoding.MaxConcurrentJobs, int32(0)},
		"max attempts":        {d.Transcoding.DefaultTaskMaxAttempts, int32(3)},
		"segment":             {d.Transcoding.SegmentDuration.AsDuration(), 6 * time.Second},
		"delete renditions":   {d.Transcoding.DeleteRenditionsOnSourceRemoval, false},
		"transcription":       {d.Transcoding.IncludeTranscriptionByDefault, false},
		"trickplay":           {d.Transcoding.IncludeTrickplayByDefault, true},
		"marker detection":    {d.Transcoding.IncludeMarkerDetectionByDefault, true},
		"hw mode":             {hw.Mode, fractalv1.HardwareAccelerationSettings_DISABLED},
		"hw decode":           {hw.HardwareDecode, true},
		"hw encode":           {hw.HardwareEncode, true},
		"hw fallback":         {hw.AllowSoftwareFallback, true},
		"hw tonemap":          {hw.TonemapOnGpu, false},
		"hw sessions":         {hw.MaxConcurrentSessions, int32(0)},
		"streams per user":    {d.Playback.MaxConcurrentStreamsPerUser, int32(0)},
		"terminate oldest":    {d.Playback.TerminateOldestOnLimit, false},
		"trickplay enabled":   {d.Trickplay.Enabled, true},
		"markers enabled":     {d.Markers.Enabled, true},
		"derive chapters":     {d.Markers.DeriveFromChapters, true},
		"auto detect":         {d.Markers.AutoDetectOnScan, false},
		"fuzzy":               {d.Search.FuzzyEnabled, true},
		"transcription on":    {d.Transcription.Enabled, false},
		"model":               {d.Transcription.Model, fractalv1.TranscriptionSettings_BASE},
		"word timestamps":     {d.Transcription.WordTimestamps, true},
		"device":              {d.Transcription.Device, fractalv1.TranscriptionSettings_AUTO},
		"compute type":        {d.Transcription.ComputeType, fractalv1.TranscriptionSettings_FLOAT16},
		"vad":                 {d.Transcription.VadFilter, true},
		"beam":                {d.Transcription.BeamSize, int32(5)},
		"max source":          {d.Transcription.MaxSourceDuration.AsDuration(), 6 * time.Hour},
		"extract embedded":    {d.Subtitles.ExtractEmbeddedOnScan, true},
		"import sidecar":      {d.Subtitles.ImportSidecarFiles, true},
		"align on import":     {d.Subtitles.AutoAlignOnImport, true},
		"align on transcript": {d.Subtitles.AutoAlignOnTranscriptionComplete, true},
		"rate adjustment":     {d.Subtitles.AllowRateAdjustmentByDefault, false},
		"builtin worker":      {d.Workers.EnableBuiltinWorker, true},
		"builtin tasks":       {d.Workers.BuiltinWorkerMaxTasks, int32(1)},
		"scan on startup":     {d.Scanning.ScanOnStartup, true},
		"watch":               {d.Scanning.WatchFilesystem, false},
		"scan interval":       {d.Scanning.ScanInterval.AsDuration(), 6 * time.Hour},
		"cache path":          {d.ImageCache.Path, ""},
		"download on scan":    {d.ImageCache.DownloadOnScan, true},
	} {
		if !equalAny(c.got, c.want) {
			t.Errorf("%s = %v, want %v", name, c.got, c.want)
		}
	}
	if len(d.ImageCache.CachedTypes) != 5 {
		t.Errorf("cached types %v", d.ImageCache.CachedTypes)
	}
	if d.ServerName != "" || len(d.Transcoding.DefaultProfileIds) != 0 {
		t.Errorf("a name or profiles: %v", d)
	}
}

// Every message in the defaults is present, however deep.
func TestDefaultsComplete(t *testing.T) {
	var walk func(path string, m protoreflect.Message)
	walk = func(path string, m protoreflect.Message) {
		fields := m.Descriptor().Fields()
		for i := range fields.Len() {
			fd := fields.Get(i)
			if fd.Message() == nil || fd.IsList() || fd.IsMap() {
				continue
			}
			if fd.Message().FullName().Parent() != "fractal.v1" {
				continue // a duration or timestamp
			}
			if !m.Has(fd) {
				t.Errorf("%s%s is not set", path, fd.Name())
				continue
			}
			walk(path+string(fd.Name())+".", m.Get(fd).Message())
		}
	}
	walk("", Defaults().ProtoReflect())
}

// What normalise leaves at zero even though the default is not: booleans, and
// the fields where zero has a meaning of its own.
func TestNormaliseFillsDefaults(t *testing.T) {
	s := &fractalv1.Settings{
		Transcoding: &fractalv1.TranscodingSettings{}, Transcription: &fractalv1.TranscriptionSettings{},
		Subtitles: &fractalv1.SubtitleSettings{}, Scanning: &fractalv1.ScanSettings{},
		ImageCache: &fractalv1.ImageCacheSettings{}, Auth: &fractalv1.AuthSettings{},
		Workers: &fractalv1.WorkerSettings{}, Playback: &fractalv1.PlaybackSettings{},
		Trickplay: &fractalv1.TrickplaySettings{}, Markers: &fractalv1.MarkerSettings{},
		Search: &fractalv1.SearchSettings{},
	}
	normalise(s)

	want := Defaults()
	// Booleans.
	want.Transcoding.IncludeTrickplayByDefault, want.Transcoding.IncludeMarkerDetectionByDefault = false, false
	want.MetadataRegion = "" // a field of the top level: "" is a valid region
	want.Transcription.WordTimestamps, want.Transcription.VadFilter = false, false
	want.Subtitles.ExtractEmbeddedOnScan, want.Subtitles.ImportSidecarFiles = false, false
	want.Subtitles.AutoAlignOnImport, want.Subtitles.AutoAlignOnTranscriptionComplete = false, false
	want.Scanning.ScanOnStartup = false
	want.ImageCache.DownloadOnScan, want.ImageCache.AllowAnonymousImages = false, false
	want.Workers.EnableBuiltinWorker = false
	want.Trickplay.Enabled, want.Markers.Enabled, want.Markers.DeriveFromChapters = false, false, false
	want.Search.FuzzyEnabled, want.Search.IndexFilePaths, want.Search.IndexOverviews = false, false, false
	want.Auth.AllowApiKeys = false
	// A zero that means something.
	want.Scanning.ScanInterval = nil
	if !proto.Equal(s, want) {
		t.Errorf("normalised\n%v\nwant\n%v", s, want)
	}

	// A sub-message that is missing altogether is its defaults, booleans too.
	n := &fractalv1.Settings{}
	normalise(n)
	wantNil := Defaults()
	wantNil.MetadataRegion = ""
	if !proto.Equal(n, wantNil) {
		t.Errorf("nil sub-messages normalised to\n%v", n)
	}
}

func TestNormaliseKeepsMeaningfulZero(t *testing.T) {
	s := Defaults()
	s.Scanning.ScanInterval = durationpb.New(0)
	s.Transcoding.MaxConcurrentJobs = 0
	s.Playback.MaxConcurrentStreamsTotal = 0
	s.MetadataRegion = " de "
	normalise(s)
	if s.Scanning.ScanInterval.AsDuration() != 0 || s.MetadataRegion != "DE" {
		t.Errorf("scan interval %v, region %q", s.Scanning.ScanInterval, s.MetadataRegion)
	}
	// A negative value is not turned into a default: it is an error.
	s.Playback.SessionIdleTimeout = durationpb.New(-time.Second)
	s.Search.SuggestLimit = -1
	normalise(s)
	if err := validate(s, s); err == nil {
		t.Error("negative values pass")
	}
}
