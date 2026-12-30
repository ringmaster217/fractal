// Package media reads media files with ffprobe and names what it finds in the
// API's terms. The scanner and the workers share it.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/language"
	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The reasons a subtitle stream cannot be extracted (spec section 4.1).
const (
	ReasonImageBased  = "IMAGE_BASED_FORMAT"
	ReasonUnsupported = "UNSUPPORTED_CODEC"
	ReasonUndecodable = "UNDECODABLE_STREAM"
)

// ErrNotMedia is a file that ffprobe cannot read, or that holds no video.
var ErrNotMedia = errors.New("not a readable video file")

// Result is what probing a file finds.
type Result struct {
	// Source holds container, duration, video, audio, subtitles and chapters.
	// The fields about the file itself are the caller's to set.
	Source *fractalv1.MediaSource
}

// probeTimeout bounds one run of ffprobe: a network drive can be slow, a dead
// one never answers.
const probeTimeout = 2 * time.Minute

type ffStream struct {
	Index          int               `json:"index"`
	CodecType      string            `json:"codec_type"`
	CodecName      string            `json:"codec_name"`
	SampleAspect   string            `json:"sample_aspect_ratio"`
	FieldOrder     string            `json:"field_order"`
	Width          int32             `json:"width"`
	Height         int32             `json:"height"`
	PixFmt         string            `json:"pix_fmt"`
	AvgFrameRate   string            `json:"avg_frame_rate"`
	RFrameRate     string            `json:"r_frame_rate"`
	BitRate        string            `json:"bit_rate"`
	Channels       int32             `json:"channels"`
	SampleRate     string            `json:"sample_rate"`
	ColorTransfer  string            `json:"color_transfer"`
	ColorPrimaries string            `json:"color_primaries"`
	Duration       string            `json:"duration"`
	Tags           map[string]string `json:"tags"`
	Disposition    map[string]int    `json:"disposition"`
	SideData       []struct {
		Type string `json:"side_data_type"`
		// Of a "DOVI configuration record".
		DolbyProfile       int `json:"dv_profile"`
		DolbyCompatibility int `json:"dv_bl_signal_compatibility_id"`
		Rotation           int `json:"rotation"`
	} `json:"side_data_list"`
}

type ffOutput struct {
	Streams []ffStream `json:"streams"`
	Format  struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		BitRate    string `json:"bit_rate"`
	} `json:"format"`
	Chapters []struct {
		Start string            `json:"start_time"`
		End   string            `json:"end_time"`
		Tags  map[string]string `json:"tags"`
	} `json:"chapters"`
	Frames []struct {
		SideData []struct {
			Type string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"frames"`
}

func ffprobe(ctx context.Context, program string, args ...string) (*ffOutput, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return nil, fmt.Errorf("%w: %s", ErrNotMedia, firstLine(stderr.String()))
		}
		return nil, fmt.Errorf("running ffprobe: %w", err)
	}
	var out ffOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		return nil, fmt.Errorf("reading what ffprobe said: %w", err)
	}
	return &out, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}

// FileArg is how a path is given to ffmpeg and ffprobe, which would otherwise
// read "name:rest" as a protocol and a leading "-" as an option.
func FileArg(path string) string { return "file:" + path }

// Probe reads a media file. A file without a video stream is ErrNotMedia.
func Probe(ctx context.Context, program, path string) (*Result, error) {
	out, err := ffprobe(ctx, program, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", "-show_chapters", FileArg(path))
	if err != nil {
		return nil, err
	}
	duration := seconds(out.Format.Duration)
	source := &fractalv1.MediaSource{
		Container: container(out.Format.FormatName, path),
		Duration:  durationpb.New(duration),
	}
	for _, s := range out.Streams {
		switch s.CodecType {
		case "video":
			// Cover art is a video stream to ffmpeg.
			if source.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue
			}
			source.Video = videoStream(s, out.Format.BitRate, len(out.Streams))
			if source.Video.DynamicRange == fractalv1.VideoStream_HDR10 && hasHDR10Plus(ctx, program, path, s.Index) {
				source.Video.DynamicRange = fractalv1.VideoStream_HDR10_PLUS
			}
		case "audio":
			source.Audio = append(source.Audio, audioStream(s))
		case "subtitle":
			source.Subtitles = append(source.Subtitles, subtitleStream(s))
		}
	}
	if source.Video == nil || duration <= 0 {
		return nil, fmt.Errorf("%w: no video or no duration", ErrNotMedia)
	}
	for i, c := range out.Chapters {
		start, end := seconds(c.Start), seconds(c.End)
		if i+1 < len(out.Chapters) {
			end = seconds(out.Chapters[i+1].Start)
		} else {
			end = max(min(end, duration), start)
			if end == start {
				end = duration
			}
		}
		source.Chapters = append(source.Chapters, &fractalv1.Chapter{
			Index: int32(i), Title: tag(c.Tags, "title"),
			StartTime: durationpb.New(start), EndTime: durationpb.New(end),
		})
	}
	return &Result{Source: source}, nil
}

// Picture is what an encoder needs to know of a video stream beyond what
// MediaSource says.
type Picture struct {
	Width, Height                 int32
	FrameRate                     float64
	ColorPrimaries, ColorTransfer string
	// DolbyProfile is 0 without Dolby Vision. DolbyCompatibility says what the
	// base layer is by itself: 1 and 6 HDR10, 2 SDR, 4 HLG, 0 nothing.
	DolbyProfile, DolbyCompatibility int
	// SampleAspect is the width of a pixel to its height, 1 if not said.
	SampleAspect float64
	Interlaced   bool
	Rotated      bool // to be shown turned
}

// ProbePicture describes the first video stream of a file.
func ProbePicture(ctx context.Context, program, path string) (*Picture, error) {
	out, err := ffprobe(ctx, program, "-v", "error", "-print_format", "json", "-select_streams", "V:0", "-show_streams", FileArg(path))
	if err != nil {
		return nil, err
	}
	if len(out.Streams) == 0 {
		return nil, fmt.Errorf("%w: no video", ErrNotMedia)
	}
	s := out.Streams[0]
	p := &Picture{
		Width: s.Width, Height: s.Height, FrameRate: rate(s.AvgFrameRate),
		ColorPrimaries: s.ColorPrimaries, ColorTransfer: s.ColorTransfer,
		SampleAspect: 1,
		Interlaced:   s.FieldOrder != "" && s.FieldOrder != "progressive" && s.FieldOrder != "unknown",
	}
	if a, b, ok := strings.Cut(s.SampleAspect, ":"); ok {
		if x, y := integer(a), integer(b); x > 0 && y > 0 {
			p.SampleAspect = float64(x) / float64(y)
		}
	}
	if p.FrameRate == 0 {
		p.FrameRate = rate(s.RFrameRate)
	}
	for _, d := range s.SideData {
		if strings.Contains(d.Type, "DOVI") {
			p.DolbyProfile, p.DolbyCompatibility = d.DolbyProfile, d.DolbyCompatibility
		}
		p.Rotated = p.Rotated || d.Rotation != 0
	}
	return p, nil
}

// hasHDR10Plus looks for dynamic metadata on the first frame.
func hasHDR10Plus(ctx context.Context, program, path string, stream int) bool {
	out, err := ffprobe(ctx, program, "-v", "error", "-print_format", "json",
		"-select_streams", strconv.Itoa(stream), "-read_intervals", "%+#1", "-show_frames", FileArg(path))
	if err != nil {
		return false
	}
	for _, f := range out.Frames {
		for _, d := range f.SideData {
			if strings.Contains(d.Type, "SMPTE2094-40") {
				return true
			}
		}
	}
	return false
}

func seconds(s string) time.Duration {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || f < 0 || f > 1e8 {
		return 0
	}
	return time.Duration(f * float64(time.Second)).Round(time.Microsecond)
}

func integer(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// tag reads a tag whatever the case of its name.
func tag(tags map[string]string, name string) string {
	for k, v := range tags {
		if strings.EqualFold(k, name) {
			return strings.ToValidUTF8(v, "\uFFFD")
		}
	}
	return ""
}

func container(formats, path string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	first, _, _ := strings.Cut(formats, ",")
	switch {
	case first == "matroska" && ext == "webm":
		return "webm"
	case first == "mov" && ext != "mov":
		return "mp4"
	}
	return first
}

// rate reads a frame rate written as a fraction.
func rate(s string) float64 {
	num, den, ok := strings.Cut(s, "/")
	n, err1 := strconv.ParseFloat(num, 64)
	d := 1.0
	var err2 error
	if ok {
		d, err2 = strconv.ParseFloat(den, 64)
	}
	if err1 != nil || err2 != nil || d == 0 || n <= 0 {
		return 0
	}
	return math.Round(n/d*1000) / 1000
}

func bitrate(s ffStream) int64 {
	if n := integer(s.BitRate); n > 0 {
		return n
	}
	// Matroska keeps it in a tag.
	if n := integer(tag(s.Tags, "BPS")); n > 0 {
		return n
	}
	return integer(tag(s.Tags, "BPS-eng"))
}

func videoStream(s ffStream, formatRate string, streams int) *fractalv1.VideoStream {
	v := &fractalv1.VideoStream{
		Codec: s.CodecName, Width: s.Width, Height: s.Height, PixelFormat: s.PixFmt,
		FrameRate: rate(s.AvgFrameRate), BitrateBps: bitrate(s), DynamicRange: DynamicRange(s.ColorTransfer),
	}
	if v.FrameRate == 0 {
		v.FrameRate = rate(s.RFrameRate)
	}
	// With nothing else in the file worth counting, the whole is the video.
	if v.BitrateBps == 0 && streams <= 2 {
		v.BitrateBps = integer(formatRate)
	}
	for _, d := range s.SideData {
		if strings.Contains(d.Type, "DOVI") {
			v.DynamicRange = fractalv1.VideoStream_DOLBY_VISION
		}
	}
	return v
}

// DynamicRange is the range a transfer characteristic means.
func DynamicRange(transfer string) fractalv1.VideoStream_DynamicRange {
	switch transfer {
	case "smpte2084":
		return fractalv1.VideoStream_HDR10
	case "arib-std-b67":
		return fractalv1.VideoStream_HLG
	}
	return fractalv1.VideoStream_SDR
}

// Language turns a container's language tag into BCP-47; "" if it says nothing.
func Language(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	t, err := language.Parse(s)
	if err != nil {
		return ""
	}
	switch out := t.String(); out {
	case "und", "mul", "zxx", "mis":
		return ""
	default:
		return out
	}
}

func audioStream(s ffStream) *fractalv1.AudioStream {
	return &fractalv1.AudioStream{
		Codec: s.CodecName, Channels: s.Channels, BitrateBps: bitrate(s),
		SampleRateHz: int32(min(integer(s.SampleRate), math.MaxInt32)), LanguageCode: Language(tag(s.Tags, "language")),
		Title: tag(s.Tags, "title"), IsDefault: s.Disposition["default"] == 1, StreamIndex: int32(s.Index),
	}
}

func subtitleStream(s ffStream) *fractalv1.SubtitleStream {
	out := &fractalv1.SubtitleStream{
		StreamIndex: int32(s.Index), Codec: s.CodecName, LanguageCode: Language(tag(s.Tags, "language")),
		Title: tag(s.Tags, "title"), IsForced: s.Disposition["forced"] == 1, IsDefault: s.Disposition["default"] == 1,
		IsHearingImpaired: s.Disposition["hearing_impaired"] == 1,
		ExtractionState:   fractalv1.SubtitleStream_NOT_EXTRACTABLE,
	}
	switch s.CodecName {
	// ffmpeg writes TTML but cannot read it, so a stream of it is unsupported.
	case "subrip", "srt", "ass", "ssa", "mov_text", "webvtt", "text":
		out.ExtractionState = fractalv1.SubtitleStream_EXTRACTABLE
	case "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "xsub", "dvb_teletext":
		out.NotExtractableReason = ReasonImageBased
	case "":
		out.NotExtractableReason = ReasonUndecodable
	default:
		out.NotExtractableReason = ReasonUnsupported
	}
	return out
}
