package worker

// The TRICKPLAY task (spec section 6.8): sheets of thumbnails, one thumbnail
// for every interval of the film, made in one pass over the picture.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

// sheetExtensions are the file extensions of the image formats.
var sheetExtensions = map[string]string{"jpeg": "jpg", "webp": "webp"}

// sheetQuality are the encoder's arguments for a quality of 1 to 100.
func sheetQuality(format string, quality int32) []string {
	q := int(quality)
	if q <= 0 || q > 100 {
		q = 80
	}
	if format == "webp" {
		return []string{"-c:v", "libwebp", "-quality", strconv.Itoa(q)}
	}
	// ffmpeg's JPEG scale runs from 2, the best, to 31.
	return []string{"-c:v", "mjpeg", "-q:v", strconv.Itoa(2 + (100-q)*29/100)}
}

// trickplayFilter cuts count thumbnails from the picture, one at the start of
// each interval, and tiles them into a sheet for each width, labelled [o0] on.
func trickplayFilter(spec *fractalv1.TrickplaySpec, picture *media.Picture, count int) string {
	interval := spec.GetInterval().AsDuration().Milliseconds()
	// Rounding up puts the frame at exactly each interval in its place, not
	// one up to half an interval away.
	// The picture may end before the file does: its last frame is held for one
	// interval more, and should that not reach, the last thumbnail is repeated.
	chain := []string{
		fmt.Sprintf("[0:V:0]tpad=stop_mode=clone:stop_duration=%dms", interval),
		fmt.Sprintf("fps=fps=1000/%d:start_time=0:round=up", interval),
		fmt.Sprintf("tpad=stop_mode=clone:stop=%d", count),
		fmt.Sprintf(`select=lt(n\,%d)`, count),
		fmt.Sprintf("split=%d%s", len(spec.Widths), labels("i", len(spec.Widths))),
	}
	out := strings.Join(chain, ",")

	// HDR shown as it is stored looks washed out.
	transfer := ""
	switch {
	case picture.ColorTransfer == "smpte2084" || picture.ColorTransfer == "arib-std-b67":
		transfer = picture.ColorTransfer
	case picture.DolbyProfile > 0 && (picture.DolbyCompatibility == 1 || picture.DolbyCompatibility == 6):
		transfer = "smpte2084"
	case picture.DolbyProfile > 0 && picture.DolbyCompatibility == 4:
		transfer = "arib-std-b67"
	}
	format := "yuvj420p"
	if spec.ImageFormat == "webp" {
		format = "yuv420p"
	}
	for i, width := range spec.Widths {
		filters := []string{fmt.Sprintf(`scale=w=%d:h=max(2\,trunc(%d/dar/2)*2)`, width, width), "setsar=1"}
		if transfer != "" {
			filters = append(filters, "zscale=tin="+transfer+":min=bt2020nc:pin=bt2020:t=linear:npl=100", "format=gbrpf32le",
				"zscale=p=bt709", "tonemap=tonemap=hable:desat=0", "zscale=t=bt709:m=bt709:r=tv")
		}
		filters = append(filters, "format="+format, fmt.Sprintf("tile=%dx%d", spec.TileColumns, spec.TileRows))
		out += fmt.Sprintf(";[i%d]%s[o%d]", i, strings.Join(filters, ","), i)
	}
	return out
}

func labels(prefix string, n int) string {
	var out strings.Builder
	for i := range n {
		fmt.Fprintf(&out, "[%s%d]", prefix, i)
	}
	return out.String()
}

func trickplay(ctx context.Context, job *Job) (*fractalv1.CompleteLeaseRequest, error) {
	spec := job.Lease.GetTask().GetTrickplaySpec()
	extension := sheetExtensions[spec.GetImageFormat()]
	switch {
	case extension == "":
		return nil, Permanent(fmt.Errorf("this worker cannot write %q thumbnails", spec.GetImageFormat()))
	case spec.GetInterval().AsDuration() < time.Millisecond || len(spec.GetWidths()) == 0 ||
		spec.GetTileColumns() <= 0 || spec.GetTileRows() <= 0:
		return nil, Permanent(errors.New("the task does not say what to make"))
	}
	file, src, err := source(ctx, job)
	if err != nil {
		return nil, err
	}
	picture, err := media.ProbePicture(ctx, job.Tools.FFprobe, file)
	if err != nil {
		return nil, err
	}
	duration := src.GetDuration().AsDuration()
	count := max(1, int(math.Ceil(float64(duration)/float64(spec.Interval.AsDuration()))))
	dir, err := job.OutputDir(ctx)
	if err != nil {
		return nil, err
	}

	args := []string{"-y", "-i", media.FileArg(file), "-filter_complex", trickplayFilter(spec, picture, count)}
	for i, width := range spec.Widths {
		if err := os.MkdirAll(filepath.Join(dir, strconv.Itoa(int(width))), 0o755); err != nil { //nolint:gosec // As the other output.
			return nil, err
		}
		args = append(args, "-map", fmt.Sprintf("[o%d]", i), "-fps_mode", "passthrough")
		args = append(args, sheetQuality(spec.ImageFormat, spec.JpegQuality)...)
		args = append(args, "-f", "image2", "-start_number", "0", fmt.Sprintf("%d/sheet-%%d.%s", width, extension))
	}
	if err := job.RunFFmpeg(ctx, dir, duration, args...); err != nil {
		return nil, err
	}

	// The server reads the sheets themselves; this says what was asked for.
	first := spec.Widths[0]
	sheets := 0
	for {
		name := filepath.Join(dir, strconv.Itoa(int(first)), "sheet-"+strconv.Itoa(sheets)+"."+extension)
		if _, err := os.Stat(name); err != nil {
			break
		}
		sheets++
	}
	if sheets == 0 {
		return nil, errors.New("ffmpeg made no thumbnails")
	}
	per := int(spec.TileColumns * spec.TileRows)
	return &fractalv1.CompleteLeaseRequest{Output: &fractalv1.CompleteLeaseRequest_TrickplayOutput{
		TrickplayOutput: &fractalv1.TrickplaySet{
			Width: first, Interval: durationpb.New(spec.Interval.AsDuration()), Columns: spec.TileColumns, Rows: spec.TileRows,
			ThumbnailCount: int32(min(count, sheets*per)), SheetCount: int32(sheets), ImageFormat: spec.ImageFormat,
		},
	}}, nil
}
