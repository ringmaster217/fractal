package transcode

// What a job is made of (spec section 8.5) and where its output goes (7.2.2).

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/storage"
)

// request is a job asked for, however it was asked.
type request struct {
	itemID string
	// profileIDs empty means the default profiles, unless noProfiles.
	profileIDs                        []string
	noProfiles                        bool
	transcription, trickplay, markers *bool
	storageLocationID                 string
	priority                          int32
	override                          *fractalv1.TranscriptionOverride
	// prefix is the path of the request in a batch, for errors.
	prefix string
}

type plannedTask struct {
	typ         fractalv1.TranscodeTask_Type
	profileID   string
	profileName string
	stream      int32
	spec        *fractalv1.TranscodeTask // only its spec fields
	skip        string
	bytes       int64
	// The profile has no hardware override of its own.
	serverHardware bool
}

type plannedJob struct {
	item                              *catalog.Item
	profileIDs                        []string
	transcription, trickplay, markers bool
	tasks                             []plannedTask
}

func (p *plannedJob) estimate() int64 {
	var n int64
	for _, t := range p.tasks {
		if t.skip == "" {
			n += t.bytes
		}
	}
	return n
}

// outputPath is where a task writes, below the storage location (plan B5).
func outputPath(itemID string, t plannedTask) string {
	switch t.typ {
	case fractalv1.TranscodeTask_RENDITION:
		return itemID + "/" + t.profileID + "/"
	case fractalv1.TranscodeTask_AUDIO_RENDITION:
		return itemID + "/" + t.profileID + "-a" + itoa(t.stream) + "/"
	case fractalv1.TranscodeTask_TRANSCRIPTION:
		return itemID + "/transcript/"
	case fractalv1.TranscodeTask_TRICKPLAY:
		return itemID + "/trickplay/"
	}
	return ""
}

// The reasons a task is skipped.
const (
	skipSmaller = "SOURCE_SMALLER_THAN_PROFILE"
	skipNotHDR  = "SOURCE_NOT_HDR"
	skipNoVideo = "NO_VIDEO_STREAM"
	skipTooLong = "SOURCE_TOO_LONG"
)

// Roughly what trickplay sheets and a transcript take.
const (
	trickplayBytes  = 10 << 20
	transcriptBytes = 1 << 20
)

// profilesByID returns the profiles of a job, in the order given.
func profilesByID(ctx context.Context, tx *sql.Tx, st *fractalv1.Settings, r request) ([]*fractalv1.TranscodeProfile, error) {
	if r.noProfiles {
		return nil, nil
	}
	ids, explicit := r.profileIDs, len(r.profileIDs) > 0
	if !explicit {
		ids = slices.Concat(st.GetTranscoding().GetDefaultProfileIds(), st.GetTranscoding().GetDefaultAudioProfileIds())
	}
	field := r.prefix + "profileIds"
	var out []*fractalv1.TranscodeProfile
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			return nil, apierr.InvalidField(field, "%q is listed twice", id)
		}
		seen[id] = true
		p, _, err := scanProfile(tx.QueryRowContext(ctx, "SELECT "+profileColumns+" FROM transcode_profiles p WHERE p.id = ?", id))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, apierr.InvalidField(field, "%q is not a transcode profile", id)
		}
		if err != nil {
			return nil, err
		}
		if !p.Enabled {
			if explicit {
				return nil, apierr.FailedPrecondition("a profile of the job is disabled", &errdetails.PreconditionFailure_Violation{
					Type: "PROFILE_DISABLED", Subject: id, Description: "enable the profile to use it",
				})
			}
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func included(explicit *bool, byDefault, enabled bool) bool {
	if explicit != nil {
		return *explicit
	}
	return byDefault && enabled
}

// plan works out the tasks of a request for an item. It may have none.
func plan(ctx context.Context, tx *sql.Tx, st *fractalv1.Settings, v catalog.Viewer, r request) (*plannedJob, error) {
	item, err := catalog.LoadItem(ctx, tx, v, r.itemID)
	if err != nil {
		return nil, err
	}
	profiles, err := profilesByID(ctx, tx, st, r)
	if err != nil {
		return nil, err
	}
	t := st.GetTranscoding()
	out := &plannedJob{
		item:          item,
		transcription: included(r.transcription, t.GetIncludeTranscriptionByDefault(), st.GetTranscription().GetEnabled()),
		trickplay:     included(r.trickplay, t.GetIncludeTrickplayByDefault(), st.GetTrickplay().GetEnabled()),
		markers:       included(r.markers, t.GetIncludeMarkerDetectionByDefault(), st.GetMarkers().GetEnabled()),
	}
	source := item.Source
	seconds := source.GetDuration().AsDuration().Seconds()
	size := func(bitsPerSecond int64) int64 { return int64(float64(bitsPerSecond) * seconds / 8) }

	for _, p := range profiles {
		out.profileIDs = append(out.profileIDs, p.Id)
	}
	// Tasks are leased in the order they are made here (spec section 8.5): the
	// audio, then the video from the smallest picture, so that the item can be
	// played as early as possible.
	for _, p := range profiles {
		if p.Kind != fractalv1.TranscodeProfile_AUDIO {
			continue
		}
		spec := profileSpec(p, t)
		for _, stream := range selectAudio(source.GetAudio(), p.AudioTracks) {
			bitrate := p.Audio.GetBitrateBps()
			if bitrate == 0 {
				bitrate = 192_000
			}
			task := plannedTask{
				typ: fractalv1.TranscodeTask_AUDIO_RENDITION, profileID: p.Id, profileName: p.DisplayName,
				stream: stream.StreamIndex, spec: &fractalv1.TranscodeTask{ProfileSpec: spec}, bytes: size(bitrate),
				serverHardware: p.HardwareAccelerationOverride == nil,
			}
			// A stream that does not say how many channels it has is encoded.
			if p.SkipIfSourceSmaller && stream.Channels > 0 && stream.Channels < p.Audio.GetChannels() {
				task.skip = skipSmaller
			}
			out.tasks = append(out.tasks, task)
		}
	}
	smallestFirst := slices.Clone(profiles)
	slices.SortStableFunc(smallestFirst, func(a, b *fractalv1.TranscodeProfile) int { return cmp.Compare(pictureSize(a), pictureSize(b)) })
	for _, p := range smallestFirst {
		if p.Kind == fractalv1.TranscodeProfile_VIDEO {
			spec := profileSpec(p, t)
			average := videoBitrate(p.Video)
			if limit := bitrateLimit(source, p.Video); limit > 0 {
				spec.SourceBitrateLimitBps, average = limit, min(average, limit)
			}
			task := plannedTask{
				typ: fractalv1.TranscodeTask_RENDITION, profileID: p.Id, profileName: p.DisplayName,
				serverHardware: p.HardwareAccelerationOverride == nil,
				spec:           &fractalv1.TranscodeTask{ProfileSpec: spec}, bytes: size(average),
			}
			switch video := source.GetVideo(); {
			case video == nil:
				task.skip = skipNoVideo
			case p.SkipIfSourceSdr && !hdr(video.DynamicRange):
				task.skip = skipNotHDR
			case p.SkipIfSourceSmaller && video.Width < p.Video.GetWidth() && video.Height < p.Video.GetHeight():
				task.skip = skipSmaller
			}
			out.tasks = append(out.tasks, task)
		}
	}
	if out.transcription && len(source.GetAudio()) > 0 {
		spec, err := transcriptionSpec(st.GetTranscription(), r.override, r.prefix)
		if err != nil {
			return nil, err
		}
		task := plannedTask{
			typ: fractalv1.TranscodeTask_TRANSCRIPTION, spec: &fractalv1.TranscodeTask{TranscriptionSpec: spec}, bytes: transcriptBytes,
		}
		if limit := st.GetTranscription().GetMaxSourceDuration().AsDuration(); limit > 0 && source.GetDuration().AsDuration() > limit {
			task.skip = skipTooLong
		}
		out.tasks = append(out.tasks, task)
	}
	if out.trickplay && source.GetVideo() != nil {
		tp := st.GetTrickplay()
		out.tasks = append(out.tasks, plannedTask{
			typ: fractalv1.TranscodeTask_TRICKPLAY, bytes: trickplayBytes,
			spec: &fractalv1.TranscodeTask{TrickplaySpec: &fractalv1.TrickplaySpec{
				Interval: tp.GetInterval(), Widths: tp.GetWidths(), ImageFormat: tp.GetImageFormat(),
				JpegQuality: tp.GetJpegQuality(), TileColumns: tp.GetTileColumns(), TileRows: tp.GetTileRows(),
			}},
		})
	}
	if out.markers {
		m := st.GetMarkers()
		out.tasks = append(out.tasks, plannedTask{
			typ: fractalv1.TranscodeTask_MARKER_DETECTION,
			spec: &fractalv1.TranscodeTask{MarkerDetectionSpec: &fractalv1.MarkerDetectionSpec{
				DetectTypes: m.GetDetectTypes(), MinConfidence: m.GetMinConfidence(),
				MinIntroDuration: m.GetMinIntroDuration(), MaxIntroDuration: m.GetMaxIntroDuration(),
				EmitFingerprint: !item.Movie && slices.Contains(m.GetDetectTypes(), fractalv1.Marker_INTRO),
			}},
		})
	}
	return out, nil
}

// pictureSize is the pixels in the box of a video profile, 0 for an audio one.
func pictureSize(p *fractalv1.TranscodeProfile) int64 {
	return int64(p.GetVideo().GetWidth()) * int64(p.GetVideo().GetHeight())
}

func videoBitrate(v *fractalv1.VideoEncodeSpec) int64 {
	switch {
	case v.GetBitrateBps() > 0:
		return v.GetBitrateBps()
	case v.GetMaxBitrateBps() > 0:
		return v.GetMaxBitrateBps()
	}
	// Constant quality with no cap: a guess from the picture size.
	return int64(v.GetWidth()) * int64(v.GetHeight()) * 2
}

func profileSpec(p *fractalv1.TranscodeProfile, t *fractalv1.TranscodingSettings) *fractalv1.ProfileSpec {
	hw := p.HardwareAccelerationOverride
	if hw == nil {
		hw = t.GetHardwareAcceleration()
	}
	return proto.CloneOf(&fractalv1.ProfileSpec{
		Kind: p.Kind, Video: p.Video, Audio: p.Audio, AudioTracks: p.AudioTracks, Packaging: p.Packaging,
		SkipIfSourceSmaller: p.SkipIfSourceSmaller, SkipIfSourceSdr: p.SkipIfSourceSdr, DynamicRangeHandling: p.DynamicRangeHandling,
		HardwareAcceleration: hw, WorkerSelector: p.WorkerSelector, SegmentDuration: t.GetSegmentDuration(),
	})
}

func transcriptionSpec(t *fractalv1.TranscriptionSettings, o *fractalv1.TranscriptionOverride, prefix string,
) (*fractalv1.TranscriptionSpec, error) {
	out := &fractalv1.TranscriptionSpec{
		Model: t.GetModel(), CustomModelId: t.GetCustomModelId(), LanguageCode: t.GetLanguageCode(),
		WordTimestamps: t.GetWordTimestamps(), ComputeType: t.GetComputeType(), VadFilter: t.GetVadFilter(), BeamSize: t.GetBeamSize(),
		Device: t.GetDevice(),
	}
	if o == nil {
		return out, nil
	}
	field := func(name string) string { return prefix + "transcriptionOverride." + name }
	if o.Model != nil {
		if _, ok := fractalv1.TranscriptionSettings_WhisperModel_name[int32(*o.Model)]; !ok || *o.Model == 0 {
			return nil, apierr.InvalidField(field("model"), "is not a model")
		}
		out.Model = *o.Model
	}
	if o.CustomModelId != nil {
		out.CustomModelId = *o.CustomModelId
	}
	if o.LanguageCode != nil {
		out.LanguageCode = *o.LanguageCode
	}
	if o.WordTimestamps != nil {
		out.WordTimestamps = *o.WordTimestamps
	}
	if o.ComputeType != nil {
		if _, ok := fractalv1.TranscriptionSettings_ComputeType_name[int32(*o.ComputeType)]; !ok || *o.ComputeType == 0 {
			return nil, apierr.InvalidField(field("computeType"), "is not a compute type")
		}
		out.ComputeType = *o.ComputeType
	}
	if o.VadFilter != nil {
		out.VadFilter = *o.VadFilter
	}
	if o.BeamSize != nil {
		if *o.BeamSize < 1 || *o.BeamSize > 20 {
			return nil, apierr.InvalidField(field("beamSize"), "must be 1 to 20")
		}
		out.BeamSize = *o.BeamSize
	}
	// Both reach a command line on a worker.
	for name, value := range map[string]string{"customModelId": out.CustomModelId, "languageCode": out.LanguageCode} {
		if strings.HasPrefix(value, "-") || strings.ContainsFunc(value, func(r rune) bool { return r < ' ' }) || len(value) > 500 {
			return nil, apierr.InvalidField(field(name), "is not valid")
		}
	}
	if out.Model == fractalv1.TranscriptionSettings_CUSTOM && out.CustomModelId == "" {
		return nil, apierr.InvalidField(field("customModelId"), "is required for a custom model")
	}
	// A model is a file in the worker's models directory, and nowhere else.
	if strings.ContainsAny(out.CustomModelId, `/\`) {
		return nil, apierr.InvalidField(field("customModelId"), "is the name of a model, not a path")
	}
	return out, nil
}

func isCommentary(s *fractalv1.AudioStream) bool {
	title := strings.ToLower(s.Title)
	return strings.Contains(title, "commentary") || strings.Contains(title, "descripti")
}

func speaks(s *fractalv1.AudioStream, want string) bool {
	have, want := strings.ToLower(s.LanguageCode), strings.ToLower(want)
	return have == want || strings.HasPrefix(have, want+"-")
}

// selectAudio is the streams an audio profile encodes. A source with audio
// always has one.
func selectAudio(streams []*fractalv1.AudioStream, sel *fractalv1.AudioTrackSelection) []*fractalv1.AudioStream {
	var eligible []*fractalv1.AudioStream
	for _, s := range streams {
		if sel.GetIncludeCommentary() || !isCommentary(s) {
			eligible = append(eligible, s)
		}
	}
	if len(eligible) == 0 {
		eligible = streams
	}
	if len(eligible) == 0 {
		return nil
	}
	first := eligible[0]
	if i := slices.IndexFunc(eligible, func(s *fractalv1.AudioStream) bool { return s.IsDefault }); i >= 0 {
		first = eligible[i]
	}
	var out []*fractalv1.AudioStream
	add := func(s *fractalv1.AudioStream) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	switch sel.GetMode() {
	case fractalv1.AudioTrackSelection_DEFAULT_ONLY:
		add(first)
	case fractalv1.AudioTrackSelection_BY_LANGUAGE, fractalv1.AudioTrackSelection_ORIGINAL_PLUS_PREFERRED:
		if sel.GetMode() == fractalv1.AudioTrackSelection_ORIGINAL_PLUS_PREFERRED {
			add(first)
		}
		for _, code := range sel.GetLanguageCodes() {
			for _, s := range eligible {
				if speaks(s, code) {
					add(s)
				}
			}
		}
		if len(out) == 0 {
			add(first)
		}
	default:
		out = slices.Clone(eligible)
	}
	if n := int(sel.GetMaxTracks()); n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// placer chooses storage locations for the jobs of one transaction, counting
// what each has been given (spec section 7.2.2).
type placer struct {
	settings   *fractalv1.TranscodingSettings
	candidates []storage.Candidate
}

func unavailable(kind, subject, description string) error {
	return apierr.FailedPrecondition("there is nowhere to put the output", &errdetails.PreconditionFailure_Violation{
		Type: kind, Subject: subject, Description: description,
	})
}

func (p *placer) place(explicit, prefix string, estimate int64) (string, error) {
	named := func(id string) int {
		return slices.IndexFunc(p.candidates, func(c storage.Candidate) bool { return c.ID == id })
	}
	chosen := -1
	fixed := explicit
	if fixed == "" && p.settings.GetStoragePlacementPolicy() == fractalv1.TranscodingSettings_FIXED {
		fixed = p.settings.GetDefaultStorageLocationId()
	}
	if fixed != "" {
		if chosen = named(fixed); chosen < 0 {
			return "", apierr.InvalidField(prefix+"storageLocationId", "%q is not a storage location", fixed)
		}
		if !p.candidates[chosen].Usable {
			return "", unavailable("STORAGE_LOCATION_UNAVAILABLE", fixed, "the storage location is disabled or cannot be written to")
		}
	} else {
		preferred := p.settings.GetDefaultStorageLocationId()
		// The most room; equals go to the default, then to the first by ID.
		better := func(a, b storage.Candidate) bool {
			if a.EffectiveAvailable != b.EffectiveAvailable {
				return a.EffectiveAvailable > b.EffectiveAvailable
			}
			if (a.ID == preferred) != (b.ID == preferred) {
				return a.ID == preferred
			}
			return a.IsDefault && !b.IsDefault
		}
		for i, c := range p.candidates {
			if c.Usable && (chosen < 0 || better(c, p.candidates[chosen])) {
				chosen = i
			}
		}
		if chosen < 0 {
			return "", unavailable("NO_STORAGE_LOCATION", "", "no storage location is enabled and working")
		}
		if p.candidates[chosen].EffectiveAvailable <= 0 {
			return "", apierr.ResourceExhausted("every storage location is full")
		}
	}
	p.candidates[chosen].EffectiveAvailable -= estimate
	return p.candidates[chosen].ID, nil
}
