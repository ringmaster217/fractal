package worker

// The RENDITION and AUDIO_RENDITION tasks: fragmented MP4 cut into segments at
// the same times in every rendition of an item, so that a player can switch
// between them.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

const (
	playlistName = "index.m3u8" // read for the segment durations, then removed
	singleName   = "media.mp4"
	initName     = "init.mp4"
)

// DefaultHandlers are the kinds of task this program can run.
func DefaultHandlers() Handlers {
	e := &encoders{}
	return Handlers{
		fractalv1.TranscodeTask_RENDITION:        e.video,
		fractalv1.TranscodeTask_AUDIO_RENDITION:  e.audio,
		fractalv1.TranscodeTask_TRICKPLAY:        trickplay,
		fractalv1.TranscodeTask_TRANSCRIPTION:    transcribe,
		fractalv1.TranscodeTask_MARKER_DETECTION: markers,
	}
}

// encoders remembers what each ffmpeg can encode with, and counts the tasks on
// each device and the encoding sessions open there.
type encoders struct {
	mu       sync.Mutex
	have     map[string][]string // by program
	tasks    map[string]int      // by deviceID
	sessions map[sessionKey]int
	freed    chan struct{} // closed when a device is given back
}

// pick returns the encoder a profile names, or the first of the choices that
// this ffmpeg has.
func (e *encoders) pick(ctx context.Context, job *Job, named string, choices ...string) (string, error) {
	if named != "" {
		return named, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	have, ok := e.have[job.Tools.FFmpeg]
	if !ok {
		var err error
		if have, err = listEncoders(ctx, job.Tools.FFmpeg); err != nil {
			return "", fmt.Errorf("listing the encoders: %w", err)
		}
		if e.have == nil {
			e.have = map[string][]string{}
		}
		e.have[job.Tools.FFmpeg] = have
	}
	for _, c := range choices {
		if slices.Contains(have, c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("this worker's ffmpeg has none of the encoders %s", strings.Join(choices, ", "))
}

// source fetches the source of a task and how long it is.
func source(ctx context.Context, job *Job) (string, *fractalv1.MediaSource, error) {
	file, err := job.Source(ctx)
	if err != nil {
		return "", nil, err
	}
	probed, err := media.Probe(ctx, job.Tools.FFprobe, file)
	switch {
	case errors.Is(err, media.ErrNotMedia):
		return "", nil, Permanent(err)
	case err != nil:
		return "", nil, err
	}
	return file, probed.Source, nil
}

func segmentSeconds(spec *fractalv1.ProfileSpec) string {
	d := spec.GetSegmentDuration().AsDuration()
	if d <= 0 {
		d = 6 * time.Second
	}
	return strconv.FormatFloat(d.Seconds(), 'f', -1, 64)
}

// hls are the arguments that cut the output, which is written in the directory
// ffmpeg runs in.
func hls(spec *fractalv1.ProfileSpec) []string {
	args := []string{
		"-map_metadata", "-1", "-map_chapters", "-1",
		"-f", "hls", "-hls_time", segmentSeconds(spec), "-hls_playlist_type", "vod", "-hls_segment_type", "fmp4",
	}
	if spec.GetPackaging().GetSingleFileSegments() {
		args = append(args, "-hls_flags", "single_file", "-hls_segment_filename", singleName)
	} else {
		args = append(args, "-hls_fmp4_init_filename", initName, "-start_number", "1", "-hls_segment_filename", "seg-%05d.m4s")
	}
	return append(args, playlistName)
}

// segments reads and removes the playlist of a finished encode.
func segments(dir string) ([]*durationpb.Duration, error) {
	name := filepath.Join(dir, playlistName)
	// Read whole, as Windows does not remove a file that is still open.
	playlist, err := os.ReadFile(name) //nolint:gosec // In the task's own output directory.
	if err != nil {
		return nil, fmt.Errorf("reading the playlist: %w", err)
	}
	var out []*durationpb.Duration
	lines := bufio.NewScanner(bytes.NewReader(playlist))
	for lines.Scan() {
		value, ok := strings.CutPrefix(lines.Text(), "#EXTINF:")
		if !ok {
			continue
		}
		value, _, _ = strings.Cut(value, ",")
		seconds, err := strconv.ParseFloat(value, 64)
		if err != nil || seconds < 0 {
			return nil, fmt.Errorf("reading the playlist: a segment of %q seconds", value)
		}
		// A last segment too short to show would be no segment to a player.
		out = append(out, durationpb.New(max(time.Duration(seconds*float64(time.Second)).Round(time.Microsecond), time.Microsecond)))
	}
	if err := lines.Err(); err != nil {
		return nil, fmt.Errorf("reading the playlist: %w", err)
	}
	if len(out) == 0 {
		return nil, errors.New("ffmpeg made no segments")
	}
	return out, os.Remove(name)
}

var videoEncoders = map[fractalv1.VideoEncodeSpec_Codec]struct {
	name    string
	choices []string
}{
	fractalv1.VideoEncodeSpec_H264: {"h264", []string{"libx264"}},
	fractalv1.VideoEncodeSpec_HEVC: {"hevc", []string{"libx265"}},
	fractalv1.VideoEncodeSpec_AV1:  {"av1", []string{"libsvtav1", "libaom-av1"}},
}

// videoPlan is how a video rendition is to be made.
type videoPlan struct {
	filters []string
	// sourceRange is what the source is and outputRange what comes out.
	sourceRange, outputRange fractalv1.VideoStream_DynamicRange
	transfer                 string // of an HDR output
	dolby, tonemapped        bool
	pixelFormat              string
	frameRate                float64
	step                     int // every nth frame is kept; 0 or 1 keeps all
}

// planVideo decides what to do with the picture: its size, rate and range.
func planVideo(spec *fractalv1.ProfileSpec, src *fractalv1.VideoStream, picture *media.Picture, encoder string, dolbyCapable bool,
) (*videoPlan, error) {
	v := spec.Video
	p := &videoPlan{
		sourceRange: src.GetDynamicRange(), outputRange: fractalv1.VideoStream_SDR, frameRate: picture.FrameRate,
		filters: []string{"bwdif=mode=send_frame:deint=interlaced"},
	}
	// Every nth frame, so that what is left stays evenly spaced.
	if limit := v.GetMaxFrameRate(); limit > 0 && picture.FrameRate > limit+0.01 {
		p.step = int(math.Ceil(picture.FrameRate/limit - 0.001))
		p.filters = append(p.filters, "framestep="+strconv.Itoa(p.step))
		p.frameRate = picture.FrameRate / float64(p.step)
	}
	// Square pixels, then into the box without enlarging.
	width, height := "iw", "ih"
	if v.GetWidth() > 0 {
		width = fmt.Sprintf("min(iw,%d)", v.Width)
	}
	if v.GetHeight() > 0 {
		height = fmt.Sprintf("min(ih,%d)", v.Height)
	}
	p.filters = append(p.filters, `scale=w='if(gt(sar,0),iw*sar,iw)':h=ih`,
		fmt.Sprintf("scale=w='%s':h='%s':force_original_aspect_ratio=decrease:force_divisible_by=2", width, height), "setsar=1")

	// The HDR signal that is there to keep or to map from.
	transfer := ""
	switch {
	case picture.DolbyProfile > 0:
		p.sourceRange = fractalv1.VideoStream_DOLBY_VISION
		switch picture.DolbyCompatibility {
		case 1, 6:
			transfer = "smpte2084"
		case 4:
			transfer = "arib-std-b67"
		}
	case p.sourceRange == fractalv1.VideoStream_HLG:
		transfer = "arib-std-b67"
	case p.sourceRange == fractalv1.VideoStream_HDR10, p.sourceRange == fractalv1.VideoStream_HDR10_PLUS:
		transfer = "smpte2084"
	}
	hdr := p.sourceRange != fractalv1.VideoStream_SDR && p.sourceRange != fractalv1.VideoStream_DYNAMIC_RANGE_UNSPECIFIED
	if !hdr {
		p.sourceRange = fractalv1.VideoStream_SDR
	}
	// Dolby Vision whose base layer is SDR is SDR without its metadata.
	sdrBase := picture.DolbyProfile > 0 && picture.DolbyCompatibility == 2

	wide := strings.Contains(v.GetPixelFormat(), "10") || strings.Contains(v.GetPixelFormat(), "12")
	// Whether this encode can carry HDR at all.
	cannot := ""
	switch {
	case v.GetPixelFormat() != "" && !wide:
		cannot = "the profile's pixel format " + v.GetPixelFormat() + " has 8 bits"
	case v.GetCodec() == fractalv1.VideoEncodeSpec_H264 && slices.Contains([]string{"baseline", "main", "high"}, v.GetProfile()):
		cannot = "the H.264 profile " + v.GetProfile() + " has 8 bits"
	}
	preserve := false
	switch spec.DynamicRangeHandling {
	case fractalv1.TranscodeProfile_PRESERVE:
		if !hdr || sdrBase {
			break
		}
		switch {
		case cannot != "":
			return nil, Permanent(fmt.Errorf("HDR cannot be preserved: %s", cannot))
		case picture.DolbyProfile > 0 && !dolbyCapable:
			return nil, Permanent(fmt.Errorf("the Dolby Vision signal cannot be preserved by %s of this ffmpeg", encoder))
		case picture.DolbyProfile == 0 && transfer == "":
			return nil, Permanent(errors.New("HDR cannot be preserved: what the source is cannot be told"))
		}
		preserve = true
	case fractalv1.TranscodeProfile_PASSTHROUGH_OR_TONEMAP, fractalv1.TranscodeProfile_DYNAMIC_RANGE_HANDLING_UNSPECIFIED:
		// Players do not expect HDR in H.264.
		preserve = hdr && !sdrBase && cannot == "" && v.GetCodec() != fractalv1.VideoEncodeSpec_H264 &&
			(transfer != "" || dolbyCapable)
	}

	p.pixelFormat = v.GetPixelFormat()
	switch {
	case preserve:
		p.dolby = picture.DolbyProfile > 0 && dolbyCapable
		switch {
		case p.dolby:
			p.outputRange = fractalv1.VideoStream_DOLBY_VISION
		case transfer == "arib-std-b67":
			p.outputRange = fractalv1.VideoStream_HLG
		default:
			p.outputRange = fractalv1.VideoStream_HDR10
		}
		p.transfer = transfer
		if p.pixelFormat == "" {
			p.pixelFormat = "yuv420p10le"
		}
	case hdr && !sdrBase:
		if transfer == "" {
			return nil, Permanent(fmt.Errorf("no HDR10 or HLG layer to tonemap from in Dolby Vision profile %d", picture.DolbyProfile))
		}
		p.tonemapped = true
		p.filters = append(p.filters,
			"zscale=tin="+transfer+":min=bt2020nc:pin=bt2020:t=linear:npl=100", "format=gbrpf32le", "zscale=p=bt709",
			"tonemap=tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
		if p.pixelFormat == "" {
			p.pixelFormat = "yuv420p"
		}
	case p.pixelFormat == "":
		p.pixelFormat = "yuv420p"
		tenBit := strings.Contains(src.GetPixelFormat(), "10") || strings.Contains(src.GetPixelFormat(), "12")
		if tenBit && v.GetCodec() != fractalv1.VideoEncodeSpec_H264 {
			p.pixelFormat = "yuv420p10le"
		}
	}
	p.filters = append(p.filters, "format="+p.pixelFormat)
	return p, nil
}

var svtPresets = map[string]string{
	"ultrafast": "12", "superfast": "11", "veryfast": "10", "faster": "9", "fast": "8", "medium": "7", "slow": "5",
	"slower": "4", "veryslow": "3",
}

var aomSpeeds = map[string]string{
	"ultrafast": "8", "superfast": "8", "veryfast": "7", "faster": "6", "fast": "6", "medium": "4", "slow": "2",
	"slower": "1", "veryslow": "1",
}

// videoArgs are the encoder's arguments.
func videoArgs(spec *fractalv1.ProfileSpec, encoder string, plan *videoPlan) []string {
	v := spec.Video
	args := []string{"-c:v", encoder}
	preset := v.GetPreset()
	switch encoder {
	case "libsvtav1":
		if n, ok := svtPresets[preset]; ok {
			preset = n
		}
		if preset != "" {
			args = append(args, "-preset", preset)
		}
	case "libaom-av1":
		if n, ok := aomSpeeds[preset]; ok {
			preset = n
		}
		if preset != "" {
			args = append(args, "-cpu-used", preset)
		}
		args = append(args, "-row-mt", "1")
	default:
		if preset != "" {
			args = append(args, "-preset", preset)
		}
	}

	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	bitrate, ceiling := v.GetBitrateBps(), v.GetMaxBitrateBps()
	if v.Crf != nil {
		args = append(args, "-crf", strconv.Itoa(int(v.GetCrf())))
		if encoder == "libaom-av1" {
			args = append(args, "-b:v", "0")
		}
	} else if bitrate > 0 {
		args = append(args, "-b:v", number(bitrate))
		if encoder == "libsvtav1" {
			ceiling = 0 // SVT-AV1 caps constant quality only
		}
	}
	// Dolby Vision is only encoded within a ceiling.
	if ceiling == 0 && plan.dolby && encoder == "libx265" {
		ceiling = max(2*bitrate, 20_000_000)
	}
	if ceiling > 0 {
		args = append(args, "-maxrate", number(ceiling), "-bufsize", number(2*ceiling))
	}
	if v.GetProfile() != "" {
		args = append(args, "-profile:v", v.GetProfile())
	}
	if v.GetLevel() != "" {
		args = append(args, "-level", v.GetLevel())
	}

	// A key frame at every segment boundary, at the same times whatever the
	// rung, and none that the pictures alone decide.
	args = append(args, "-force_key_frames", "expr:gte(t,n_forced*"+segmentSeconds(spec)+")")
	switch encoder {
	case "libx264":
		args = append(args, "-sc_threshold", "0", "-forced-idr", "1")
	case "libx265":
		args = append(args, "-forced-idr", "1", "-x265-params", "scenecut=0:open-gop=0:log-level=error", "-tag:v", "hvc1")
	case "libsvtav1":
		args = append(args, "-svtav1-params", "scd=0")
	}

	switch {
	case plan.tonemapped:
		args = append(args, "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709", "-color_range", "tv")
	case plan.transfer != "":
		args = append(args, "-color_primaries", "bt2020", "-color_trc", plan.transfer, "-colorspace", "bt2020nc")
	}
	if plan.dolby {
		args = append(args, "-dolbyvision", "1", "-strict", "unofficial")
	}
	return args
}

func (e *encoders) video(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error) {
	spec := job.Lease.GetTask().GetProfileSpec()
	codec, ok := videoEncoders[spec.GetVideo().GetCodec()]
	if !ok {
		return nil, Permanent(errors.New("the profile names no video codec this worker knows"))
	}
	onDevices, without := chooseAccelerators(job, spec)
	// The software encoder, for the attempts that use it.
	software := ""
	if without.software || slices.ContainsFunc(onDevices, func(u use) bool { return u.software }) {
		named := spec.Video.Encoder
		if _, _, hardware := hardwareEncoder(named); hardware {
			named = ""
		}
		var err error
		if software, err = e.pick(ctx, job, named, codec.choices...); err != nil {
			return nil, err
		}
	}
	file, src, err := source(ctx, job)
	if err != nil {
		return nil, err
	}
	picture, err := media.ProbePicture(ctx, job.Tools.FFprobe, file)
	if err != nil {
		return nil, err
	}
	dolby := false
	if picture.DolbyProfile > 0 && (software == "libx265" || software == "libsvtav1") {
		help, err := job.Command(ctx, job.Tools.FFmpeg, "-hide_banner", "-h", "encoder="+software).Output()
		if err != nil {
			return nil, fmt.Errorf("asking ffmpeg about %s: %w", software, err)
		}
		dolby = strings.Contains(string(help), "-dolbyvision")
	}
	limited := limitBitrate(spec)
	if !proto.Equal(limited.Video, spec.Video) {
		job.Logf("the source justifies %d b/s: encoding at %d b/s, at most %d (the profile asks for %d, at most %d)",
			spec.SourceBitrateLimitBps, limited.Video.BitrateBps, limited.Video.MaxBitrateBps,
			spec.Video.BitrateBps, spec.Video.MaxBitrateBps)
	}
	attempts, err := waysOf(job, limited, src.Video, picture, software, dolby)
	if err != nil {
		return nil, err
	}
	dir, err := job.OutputDir(ctx)
	if err != nil {
		return nil, err
	}
	used, err := e.encode(ctx, job, dir, file, src.GetDuration().AsDuration(), attempts)
	if err != nil {
		if used != nil && used.plan.dolby && spec.DynamicRangeHandling == fractalv1.TranscodeProfile_PRESERVE && ctx.Err() == nil {
			return nil, Permanent(fmt.Errorf("the Dolby Vision signal cannot be preserved: %w", err))
		}
		return nil, err
	}
	plan := used.plan
	durations, err := segments(dir)
	if err != nil {
		return nil, err
	}
	first := initName
	if spec.GetPackaging().GetSingleFileSegments() {
		first = singleName
	}
	made, err := media.ProbePicture(ctx, job.Tools.FFprobe, filepath.Join(dir, first))
	if err != nil {
		return nil, fmt.Errorf("reading what was made: %w", err)
	}
	out := &fractalv1.VideoRendition{
		VideoCodec: codec.name, Width: made.Width, Height: made.Height, FrameRate: math.Round(plan.frameRate*1000) / 1000,
		DynamicRange: plan.outputRange, SourceDynamicRange: plan.sourceRange, Tonemapped: plan.tonemapped,
		ColorPrimaries: made.ColorPrimaries, TransferCharacteristics: made.ColorTransfer,
	}
	if plan.outputRange == fractalv1.VideoStream_SDR && out.ColorPrimaries == "" {
		out.ColorPrimaries, out.TransferCharacteristics = "bt709", "bt709"
	}
	return &fractalv1.CompleteLeaseRequest{
		Output: &fractalv1.CompleteLeaseRequest_RenditionOutput{RenditionOutput: out}, SegmentDurations: durations,
	}, nil
}

// limitBitrate is the spec with its video bitrates lowered to what the source
// justifies, both by the same factor.
func limitBitrate(spec *fractalv1.ProfileSpec) *fractalv1.ProfileSpec {
	limit, v := spec.GetSourceBitrateLimitBps(), spec.GetVideo()
	// The average the profile aims for; a cap alone is half as much again.
	target := v.GetBitrateBps()
	if target == 0 {
		target = v.GetMaxBitrateBps() * 2 / 3
	}
	if target == 0 {
		target = videoBitrate(v)
	}
	if limit <= 0 || limit >= target {
		return spec
	}
	out := proto.CloneOf(spec)
	scale := func(n int64) int64 { return int64(math.Round(float64(n) * float64(limit) / float64(target))) }
	out.Video.BitrateBps, out.Video.MaxBitrateBps = scale(v.GetBitrateBps()), scale(v.GetMaxBitrateBps())
	// Constant quality with no cap gets one.
	if v.GetBitrateBps() == 0 && v.GetMaxBitrateBps() == 0 {
		out.Video.MaxBitrateBps = limit * 3 / 2
	}
	return out
}

// encode tries each way of making a rendition until one works, and returns the
// one that did, or the last tried. A device is held while it is tried.
func (e *encoders) encode(ctx context.Context, job *Job, dir, file string, total time.Duration, attempts ways,
) (*pipeline, error) {
	var (
		last    *pipeline
		failure = errors.New("this worker has no accelerator that can make this rendition")
	)
	// try reports whether there is no point in trying anything else.
	try := func(p *pipeline, on string) bool {
		args := slices.Concat([]string{"-y"}, p.input, []string{"-i", media.FileArg(file), "-map", "0:V:0", "-an", "-sn", "-dn"})
		args = append(args, "-vf", strings.Join(p.filters, ","))
		args = append(args, p.output...)
		if on != "" {
			on = " (GPU " + on + ")"
		}
		job.Logf("encoding with %s%s", p.name, on)
		last, failure = p, job.RunFFmpeg(ctx, dir, total, append(args, hls(job.Lease.GetTask().GetProfileSpec())...)...)
		if failure == nil || ctx.Err() != nil {
			return true
		}
		job.Logf("%s%s failed", p.name, on)
		if err := empty(dir); err != nil {
			failure = err
			return true
		}
		return false
	}
	tryDevice := func(d *onDevice, release func()) bool {
		defer release()
		return slices.ContainsFunc(d.pipelines, func(p *pipeline) bool { return try(p, d.device) })
	}

	for left := slices.Clone(attempts.devices); len(left) > 0; {
		// With another way to go, full devices are not waited for.
		d, release, err := e.claim(ctx, left, len(attempts.without) == 0)
		if err != nil {
			return last, err
		}
		if d == nil {
			job.Logf("the accelerators have all their sessions in use")
			break
		}
		if tryDevice(d, release) {
			return last, failure
		}
		left = slices.DeleteFunc(left, func(other *onDevice) bool { return other == d })
	}
	for _, p := range attempts.without {
		if try(p, "") {
			break
		}
	}
	return last, failure
}

// empty removes what a failed attempt left.
func empty(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

// layouts are the channel layouts encoded as they are; others are mixed down to
// the next of them.
var layouts = []struct {
	channels int32
	name     string
}{{8, "7.1"}, {6, "5.1"}, {2, "stereo"}, {1, "mono"}}

// outputChannels is how many channels a track gets: never more than it has.
func outputChannels(spec *fractalv1.ProfileSpec, has int32) (int32, string) {
	n := has
	if want := spec.GetAudio().GetChannels(); want > 0 && want < n {
		n = want
	}
	if most := spec.GetAudioTracks().GetMaxChannels(); most > 0 && n > most {
		n = min(2, most)
	}
	for _, l := range layouts {
		if n >= l.channels {
			return l.channels, l.name
		}
	}
	return 2, "stereo" // a source that does not say
}

func (e *encoders) audio(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error) {
	spec := job.Lease.GetTask().GetProfileSpec()
	a := spec.GetAudio()
	var codec, encoder string
	switch a.GetCodec() {
	case fractalv1.AudioEncodeSpec_AAC:
		codec, encoder = "aac", "aac"
	case fractalv1.AudioEncodeSpec_OPUS:
		codec, encoder = "opus", "libopus"
	default:
		return nil, Permanent(errors.New("the profile names no audio codec this worker knows"))
	}
	encoder, err := e.pick(ctx, job, a.Encoder, encoder)
	if err != nil {
		return nil, err
	}
	file, src, err := source(ctx, job)
	if err != nil {
		return nil, err
	}
	index := job.Lease.Task.SourceAudioStreamIndex
	i := slices.IndexFunc(src.Audio, func(s *fractalv1.AudioStream) bool { return s.StreamIndex == index })
	if i < 0 {
		return nil, Permanent(fmt.Errorf("the source has no audio stream %d", index))
	}
	channels, layout := outputChannels(spec, src.Audio[i].Channels)
	rate := a.GetSampleRateHz()
	if rate == 0 {
		rate = src.Audio[i].SampleRateHz
	}
	switch {
	case codec == "opus":
		rate = 48000 // what Opus is
	case rate <= 0 || rate > 96000:
		rate = 48000
	}
	dir, err := job.OutputDir(ctx)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-y", "-i", media.FileArg(file), "-map", "0:" + strconv.Itoa(int(index)), "-vn", "-sn", "-dn", "-c:a", encoder,
		"-ar", strconv.Itoa(int(rate)), "-af", "aformat=channel_layouts=" + layout,
	}
	if a.GetBitrateBps() > 0 {
		args = append(args, "-b:a", strconv.FormatInt(a.BitrateBps, 10))
	}
	if err := job.RunFFmpeg(ctx, dir, src.GetDuration().AsDuration(), append(args, hls(spec)...)...); err != nil {
		return nil, err
	}
	durations, err := segments(dir)
	if err != nil {
		return nil, err
	}
	return &fractalv1.CompleteLeaseRequest{
		Output: &fractalv1.CompleteLeaseRequest_AudioRenditionOutput{AudioRenditionOutput: &fractalv1.AudioRendition{
			Codec: codec, Channels: channels, SampleRateHz: rate, BitrateBps: a.GetBitrateBps(),
		}},
		SegmentDurations: durations,
	}, nil
}
