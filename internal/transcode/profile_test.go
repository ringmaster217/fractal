package transcode

import (
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/settings"
	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

func errField(t *testing.T, err error) string {
	t.Helper()
	e := apierr.From(err)
	if e.HTTPStatus() != 400 {
		t.Fatalf("error %v is not a 400", err)
	}
	field, _, _ := strings.Cut(e.Message, ":")
	return field
}

func TestValidateProfileID(t *testing.T) {
	for id, ok := range map[string]bool{
		"1080p-h264": true, "HD": true, "a": true, "x_y-z": true, "foo-a": true, "foo-1": true, "a1": true,
		"": false, "bad id!": false, "-lead": false, strings.Repeat("a", 64): false,
		"trickplay": false, "Transcript": false, "SUBTITLES": false,
		"foo-a1": false, "foo-A1": false, "aac-a12": false, "x-a": true, "-a1": false, "a-a0": false,
	} {
		err := ValidateProfileID(id)
		if (err == nil) != ok {
			t.Errorf("ValidateProfileID(%q) = %v, want ok=%v", id, err, ok)
		}
		if err != nil && errField(t, err) != "id" {
			t.Errorf("%q: error names %q", id, errField(t, err))
		}
	}
}

func video() *fractalv1.TranscodeProfile {
	return &fractalv1.TranscodeProfile{
		Kind: fractalv1.TranscodeProfile_VIDEO,
		Video: &fractalv1.VideoEncodeSpec{
			Codec: fractalv1.VideoEncodeSpec_H264, Encoder: "libx264", Width: 1280, Height: 720,
			BitrateBps: 3_000_000, MaxBitrateBps: 4_500_000, Preset: "medium", PixelFormat: "yuv420p",
		},
	}
}

func audio() *fractalv1.TranscodeProfile {
	return &fractalv1.TranscodeProfile{
		Kind:  fractalv1.TranscodeProfile_AUDIO,
		Audio: &fractalv1.AudioEncodeSpec{Codec: fractalv1.AudioEncodeSpec_OPUS, BitrateBps: 128_000, Channels: 2},
	}
}

func TestValidateProfile(t *testing.T) {
	for _, c := range []struct {
		name  string
		base  func() *fractalv1.TranscodeProfile
		field string // "" = valid
		edit  func(p *fractalv1.TranscodeProfile)
	}{
		{"video ok", video, "", func(*fractalv1.TranscodeProfile) {}},
		{"audio ok", audio, "", func(*fractalv1.TranscodeProfile) {}},
		{"both", video, "transcodeProfile.audio", func(p *fractalv1.TranscodeProfile) { p.Audio = audio().Audio }},
		{"audio profile with video", audio, "transcodeProfile.video", func(p *fractalv1.TranscodeProfile) { p.Video = video().Video }},
		{"audio skipping SDR", audio, "transcodeProfile.skipIfSourceSdr", func(p *fractalv1.TranscodeProfile) { p.SkipIfSourceSdr = true }},
		{"neither video", video, "transcodeProfile.video", func(p *fractalv1.TranscodeProfile) { p.Video = nil }},
		{"neither audio", audio, "transcodeProfile.audio", func(p *fractalv1.TranscodeProfile) { p.Audio = nil }},
		{"no kind", video, "transcodeProfile.kind", func(p *fractalv1.TranscodeProfile) { p.Kind = 0 }},
		{"audioTracks on video", video, "transcodeProfile.audioTracks", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ALL}
		}},
		{"dynamic range on audio", audio, "transcodeProfile.dynamicRangeHandling", func(p *fractalv1.TranscodeProfile) {
			p.DynamicRangeHandling = fractalv1.TranscodeProfile_TONEMAP
		}},
		{"long name", video, "transcodeProfile.displayName", func(p *fractalv1.TranscodeProfile) { p.DisplayName = strings.Repeat("x", 101) }},
		{"long description", video, "transcodeProfile.description", func(p *fractalv1.TranscodeProfile) { p.Description = strings.Repeat("x", 1001) }},
		{"codec", video, "transcodeProfile.video.codec", func(p *fractalv1.TranscodeProfile) { p.Video.Codec = 0 }},
		{"odd width", video, "transcodeProfile.video.width", func(p *fractalv1.TranscodeProfile) { p.Video.Width = 1281 }},
		{"small height", video, "transcodeProfile.video.height", func(p *fractalv1.TranscodeProfile) { p.Video.Height = 8 }},
		{"huge height", video, "transcodeProfile.video.height", func(p *fractalv1.TranscodeProfile) { p.Video.Height = 20000 }},
		{"no bitrate", video, "transcodeProfile.video.bitrateBps", func(p *fractalv1.TranscodeProfile) { p.Video.BitrateBps = 0 }},
		{"max below bitrate", video, "transcodeProfile.video.maxBitrateBps", func(p *fractalv1.TranscodeProfile) { p.Video.MaxBitrateBps = 1000 }},
		{"crf", video, "transcodeProfile.video.crf", func(p *fractalv1.TranscodeProfile) { p.Video.Crf = proto.Int32(52) }},
		{"frame rate", video, "transcodeProfile.video.maxFrameRate", func(p *fractalv1.TranscodeProfile) { p.Video.MaxFrameRate = 500 }},
		{"av1 crf 60", video, "", func(p *fractalv1.TranscodeProfile) {
			p.Video.Codec, p.Video.Crf = fractalv1.VideoEncodeSpec_AV1, proto.Int32(60)
		}},
		{"encoder flag", video, "transcodeProfile.video.encoder", func(p *fractalv1.TranscodeProfile) { p.Video.Encoder = "-vf" }},
		{"encoder space", video, "transcodeProfile.video.preset", func(p *fractalv1.TranscodeProfile) { p.Video.Preset = "very fast" }},
		{"pixel format", video, "transcodeProfile.video.pixelFormat", func(p *fractalv1.TranscodeProfile) { p.Video.PixelFormat = "yuv420p;rm" }},
		{"audio codec", audio, "transcodeProfile.audio.codec", func(p *fractalv1.TranscodeProfile) { p.Audio.Codec = 0 }},
		{"audio bitrate", audio, "transcodeProfile.audio.bitrateBps", func(p *fractalv1.TranscodeProfile) { p.Audio.BitrateBps = 100 }},
		{"channels", audio, "transcodeProfile.audio.channels", func(p *fractalv1.TranscodeProfile) { p.Audio.Channels = 9 }},
		{"sample rate", audio, "transcodeProfile.audio.sampleRateHz", func(p *fractalv1.TranscodeProfile) { p.Audio.SampleRateHz = 100 }},
		{"audio encoder", audio, "transcodeProfile.audio.encoder", func(p *fractalv1.TranscodeProfile) { p.Audio.Encoder = "-y" }},
		{"by language, none", audio, "transcodeProfile.audioTracks.languageCodes", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_BY_LANGUAGE}
		}},
		{"by language, ok", audio, "", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_BY_LANGUAGE, LanguageCodes: []string{"ja", "en"}}
		}},
		{"bad language", audio, "transcodeProfile.audioTracks.languageCodes", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ORIGINAL_PLUS_PREFERRED, LanguageCodes: []string{"english please"}}
		}},
		{"max tracks", audio, "transcodeProfile.audioTracks.maxTracks", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ALL, MaxTracks: 65}
		}},
		{"max channels", audio, "transcodeProfile.audioTracks.maxChannels", func(p *fractalv1.TranscodeProfile) {
			p.AudioTracks = &fractalv1.AudioTrackSelection{Mode: fractalv1.AudioTrackSelection_ALL, MaxChannels: 9}
		}},
		{"override without mode", video, "transcodeProfile.hardwareAccelerationOverride.mode", func(p *fractalv1.TranscodeProfile) {
			p.HardwareAccelerationOverride = &fractalv1.HardwareAccelerationSettings{HardwareDecode: true}
		}},
		{"override, preferred, no decode or encode", video, "transcodeProfile.hardwareAccelerationOverride.hardwareEncode", func(p *fractalv1.TranscodeProfile) {
			p.HardwareAccelerationOverride = &fractalv1.HardwareAccelerationSettings{Mode: fractalv1.HardwareAccelerationSettings_PREFERRED}
		}},
		{"override, disabled", video, "", func(p *fractalv1.TranscodeProfile) {
			p.HardwareAccelerationOverride = &fractalv1.HardwareAccelerationSettings{Mode: fractalv1.HardwareAccelerationSettings_DISABLED}
		}},
		{"override, preferred", video, "", func(p *fractalv1.TranscodeProfile) {
			p.HardwareAccelerationOverride = &fractalv1.HardwareAccelerationSettings{Mode: fractalv1.HardwareAccelerationSettings_PREFERRED, HardwareEncode: true}
		}},
		{"selector key", video, "transcodeProfile.workerSelector", func(p *fractalv1.TranscodeProfile) { p.WorkerSelector = map[string]string{"bad key": "x"} }},
		{"selector value", video, "transcodeProfile.workerSelector", func(p *fractalv1.TranscodeProfile) {
			p.WorkerSelector = map[string]string{"gpu": strings.Repeat("x", 256)}
		}},
		{"selector ok", video, "", func(p *fractalv1.TranscodeProfile) {
			p.WorkerSelector = map[string]string{"gpu": "nvidia", "zone/a": "1"}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := c.base()
			p.Id = "p1"
			c.edit(p)
			normaliseProfile(p)
			err := validateProfile(p)
			if c.field == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			if got := errField(t, err); got != c.field {
				t.Errorf("error names %q, want %q (%v)", got, c.field, err)
			}
		})
	}
}

func TestNormaliseProfile(t *testing.T) {
	v := video()
	v.Id = "p1"
	v.DisplayName = "  "
	normaliseProfile(v)
	if v.DisplayName != "p1" || v.DynamicRangeHandling != fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP || v.Packaging == nil {
		t.Errorf("video %v", v)
	}
	a := audio()
	a.Id = "a1"
	normaliseProfile(a)
	if a.AudioTracks.GetMode() != fractalv1.AudioTrackSelection_ALL || a.DynamicRangeHandling != 0 {
		t.Errorf("audio %v", a)
	}
}

type fixture struct {
	db       *store.DB
	settings *settings.Service
	profiles *Profiles
	now      time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{db: storetest.Open(t), now: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
	f.settings = settings.New(f.db, settings.Options{Seed: SeedProfiles, Check: CheckDefaultProfiles})
	f.profiles = NewProfiles(f.db, ProfileOptions{Settings: f.settings, Now: func() time.Time { return f.now }})
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		return store.SetMeta(t.Context(), tx, store.MetaServerName, "Home")
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.settings.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSeedProfiles(t *testing.T) {
	f := newFixture(t)
	get := func(id string) *fractalv1.TranscodeProfile {
		t.Helper()
		p, err := f.profiles.Get(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	sizes := []struct {
		name string
		w, h int32
	}{{"2160p", 3840, 2160}, {"1080p", 1920, 1080}, {"720p", 1280, 720}, {"480p", 854, 480}}
	var ids []string
	for _, l := range []struct {
		suffix, name         string
		codec                fractalv1.VideoEncodeSpec_Codec
		handling             fractalv1.TranscodeProfile_DynamicRangeHandling
		pixelFormat, profile string
		hdr                  bool
		bitrates             [4]int64
		enabled              [4]bool
	}{
		{"h264", "H.264", fractalv1.VideoEncodeSpec_H264, fractalv1.TranscodeProfile_TONEMAP, "yuv420p", "high", false,
			[4]int64{16_000_000, 6_000_000, 3_000_000, 1_200_000}, [4]bool{false, true, true, true}},
		{"hevc", "HEVC", fractalv1.VideoEncodeSpec_HEVC, fractalv1.TranscodeProfile_TONEMAP, "yuv420p", "main", false,
			[4]int64{10_000_000, 4_000_000, 2_000_000, 800_000}, [4]bool{}},
		{"hevc-hdr", "HEVC HDR", fractalv1.VideoEncodeSpec_HEVC, fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP, "", "", true,
			[4]int64{12_000_000, 5_000_000, 2_500_000, 1_000_000}, [4]bool{}},
		{"av1-hdr", "AV1 HDR", fractalv1.VideoEncodeSpec_AV1, fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP, "", "", true,
			[4]int64{9_000_000, 3_500_000, 1_800_000, 700_000}, [4]bool{}},
	} {
		for i, size := range sizes {
			p := get(size.name + "-" + l.suffix)
			ids = append(ids, p.Id)
			v := p.Video
			if p.DisplayName != size.name+" "+l.name || p.Kind != fractalv1.TranscodeProfile_VIDEO || p.Enabled != l.enabled[i] ||
				v.Width != size.w || v.Height != size.h || v.BitrateBps != l.bitrates[i] || v.MaxBitrateBps != l.bitrates[i]*3/2 ||
				v.Codec != l.codec || v.Encoder != "" || v.Preset != "medium" || v.PixelFormat != l.pixelFormat ||
				v.Profile != l.profile || v.Crf != nil || p.DynamicRangeHandling != l.handling ||
				p.SkipIfSourceSmaller != (size.name != "480p") || p.SkipIfSourceSdr != l.hdr || p.Audio != nil ||
				p.HardwareAccelerationOverride != nil || len(p.WorkerSelector) != 0 || p.Etag == "" {
				t.Errorf("%s: %v", p.Id, p)
			}
		}
	}
	for id, want := range map[string]struct {
		bitrate  int64
		channels int32
		skip     bool
	}{"aac-stereo": {160_000, 2, false}, "aac-surround": {384_000, 6, true}} {
		p := get(id)
		a := p.Audio
		if p.Kind != fractalv1.TranscodeProfile_AUDIO || !p.Enabled || a.Codec != fractalv1.AudioEncodeSpec_AAC || a.Encoder != "aac" ||
			a.BitrateBps != want.bitrate || a.Channels != want.channels || a.SampleRateHz != 48000 || p.Video != nil ||
			p.AudioTracks.Mode != fractalv1.AudioTrackSelection_ALL || p.AudioTracks.IncludeCommentary ||
			p.SkipIfSourceSmaller != want.skip {
			t.Errorf("%s: %v", id, p)
		}
	}
	cur := f.settings.Current().Transcoding
	if !slices.Equal(cur.DefaultProfileIds, ids) {
		t.Errorf("default profiles %v", cur.DefaultProfileIds)
	}
	if got := strings.Join(cur.DefaultAudioProfileIds, ","); got != "aac-stereo,aac-surround" {
		t.Errorf("default audio profiles %s", got)
	}
}

func TestCheckDefaultProfiles(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct {
		edit  func(t *fractalv1.TranscodingSettings)
		field string
	}{
		"unknown":        {func(t *fractalv1.TranscodingSettings) { t.DefaultProfileIds = []string{"nope"} }, "settings.transcoding.defaultProfileIds"},
		"audio in video": {func(t *fractalv1.TranscodingSettings) { t.DefaultProfileIds = []string{"aac-stereo"} }, "settings.transcoding.defaultProfileIds"},
		"video in audio": {func(t *fractalv1.TranscodingSettings) { t.DefaultAudioProfileIds = []string{"720p-h264"} }, "settings.transcoding.defaultAudioProfileIds"},
		"duplicate":      {func(t *fractalv1.TranscodingSettings) { t.DefaultProfileIds = []string{"720p-h264", "720p-h264"} }, "settings.transcoding.defaultProfileIds"},
	} {
		_, err := f.settings.Update(t.Context(), settings.UpdateOptions{}, func(_ *sql.Tx, cur *fractalv1.Settings) error {
			c.edit(cur.Transcoding)
			return nil
		})
		if err == nil || errField(t, err) != c.field {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Existing profiles of the right kind, in any order, are fine.
	if _, err := f.settings.Update(t.Context(), settings.UpdateOptions{}, func(_ *sql.Tx, cur *fractalv1.Settings) error {
		cur.Transcoding.DefaultProfileIds = []string{"480p-h264", "1080p-h264"}
		return nil
	}); err != nil {
		t.Error(err)
	}
}

func TestProfileCRUD(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := video()
	in.DisplayName = "HD"
	f.now = f.now.Add(time.Minute)
	created, err := f.profiles.Create(ctx, "hd", in, false)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.profiles.Get(ctx, "hd")
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(created, got) {
		t.Errorf("Create\n%v\nGet\n%v", created, got)
	}
	if _, err := f.profiles.Get(ctx, "HD"); apierr.From(err).HTTPStatus() != 404 {
		t.Errorf("Get(HD) = %v", err)
	}

	// Case-insensitive uniqueness.
	for _, id := range []string{"hd", "HD", "1080P-H264"} {
		_, err := f.profiles.Create(ctx, id, video(), false)
		if apierr.From(err).HTTPStatus() != 409 {
			t.Errorf("Create(%q) = %v", id, err)
		}
	}
	// validateOnly writes nothing.
	if _, err := f.profiles.Create(ctx, "dry", video(), true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.profiles.Get(ctx, "dry"); apierr.From(err).HTTPStatus() != 404 {
		t.Errorf("validateOnly stored the profile: %v", err)
	}

	// Update: a no-op keeps the etag, a change moves it.
	same, err := f.profiles.Update(ctx, "hd", func(*fractalv1.TranscodeProfile) error { return nil }, false)
	if err != nil || same.Etag != got.Etag {
		t.Errorf("no-op update: %v, etag %q", err, same.Etag)
	}
	f.now = f.now.Add(time.Minute)
	changed, err := f.profiles.Update(ctx, "hd", func(cur *fractalv1.TranscodeProfile) error {
		cur.Video.BitrateBps, cur.Video.MaxBitrateBps = 5_000_000, 7_000_000
		cur.Enabled = false
		return nil
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Etag == got.Etag || changed.Video.BitrateBps != 5_000_000 || changed.Enabled || !changed.UpdateTime.AsTime().After(got.UpdateTime.AsTime()) {
		t.Errorf("changed %v", changed)
	}
	if again, _ := f.profiles.Get(ctx, "hd"); !proto.Equal(again, changed) {
		t.Errorf("Get\n%v\nUpdate\n%v", again, changed)
	}
	// An invalid result is not stored.
	if _, err := f.profiles.Update(ctx, "hd", func(cur *fractalv1.TranscodeProfile) error { cur.Video.Width = 1; return nil }, false); err == nil {
		t.Error("accepted")
	}
	if _, err := f.profiles.Update(ctx, "nope", func(*fractalv1.TranscodeProfile) error { return nil }, false); apierr.From(err).HTTPStatus() != 404 {
		t.Errorf("Update(nope) = %v", err)
	}

	// Delete with a stale etag, then a good one.
	if err := f.profiles.Delete(ctx, "hd", got.Etag, false); apierr.From(err).HTTPStatus() != 409 {
		t.Errorf("stale delete = %v", err)
	}
	if err := f.profiles.Delete(ctx, "hd", changed.Etag, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.profiles.Get(ctx, "hd"); err != nil {
		t.Errorf("validateOnly delete removed it: %v", err)
	}
	if err := f.profiles.Delete(ctx, "hd", changed.Etag, false); err != nil {
		t.Fatal(err)
	}
	if err := f.profiles.Delete(ctx, "hd", "", false); apierr.From(err).HTTPStatus() != 404 {
		t.Errorf("second delete = %v", err)
	}
}

func TestDeleteStripsDefaults(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	var told []string
	f.settings.OnChange(func(c settings.Change) { told = append(told, c.Paths...) })
	if err := f.profiles.Delete(ctx, "720p-h264", "", false); err != nil {
		t.Fatal(err)
	}
	if got := f.settings.Current().Transcoding.DefaultProfileIds; len(got) != 15 || slices.Contains(got, "720p-h264") {
		t.Errorf("defaults %v", got)
	}
	if len(told) != 1 || told[0] != "transcoding.default_profile_ids" {
		t.Errorf("told %v", told)
	}
	// A profile that is not a default is deleted without a settings change.
	if _, err := f.profiles.Create(ctx, "extra", video(), false); err != nil {
		t.Fatal(err)
	}
	told = nil
	if err := f.profiles.Delete(ctx, "extra", "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := f.profiles.Get(ctx, "extra"); apierr.From(err).HTTPStatus() != 404 {
		t.Errorf("not deleted: %v", err)
	}
	if len(told) != 0 {
		t.Errorf("told %v", told)
	}
}

func TestProfileEtagAfterRecreate(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	old, _ := f.profiles.Get(ctx, "720p-h264")
	if err := f.profiles.Delete(ctx, "720p-h264", "", false); err != nil {
		t.Fatal(err)
	}
	f.now = f.now.Add(time.Second)
	in := proto.CloneOf(old)
	in.Etag = ""
	if _, err := f.profiles.Create(ctx, "720p-h264", in, false); err != nil {
		t.Fatal(err)
	}
	fresh, _ := f.profiles.Get(ctx, "720p-h264")
	if fresh.Etag == old.Etag {
		t.Fatal("a recreated profile has the old etag")
	}
}
