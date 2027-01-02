package worker

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// The encoders that are looked for.
var (
	softwareEncoders = []string{"libx264", "libx265", "libsvtav1", "libaom-av1", "librav1e"}
	audioEncoders    = []string{"aac", "libfdk_aac", "aac_at", "libopus", "opus"}
)

// probeTimeout bounds each run of a tool while looking at what there is.
const probeTimeout = 20 * time.Second

func output(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, program, args...).Output() //nolint:gosec // The worker's own tools.
	return string(out), err
}

// DetectOptions says what Detect looks at.
type DetectOptions struct {
	Tools   Tools
	Version string
	Log     *slog.Logger // nil discards
}

// listEncoders names the encoders an ffmpeg has.
func listEncoders(ctx context.Context, ffmpeg string) ([]string, error) {
	listed, err := output(ctx, ffmpeg, "-hide_banner", "-encoders")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range strings.Split(listed, "\n") {
		if fields := strings.Fields(line); len(fields) > 1 {
			names = append(names, fields[1])
		}
	}
	return names, nil
}

// Detect finds what this machine can do. Which kinds of task the worker takes
// is added by Supports, from the handlers it has.
func Detect(ctx context.Context, opts DetectOptions) *fractalv1.WorkerCapabilities {
	c := &fractalv1.WorkerCapabilities{
		CpuCount: int32(runtime.NumCPU()), MemoryBytes: totalMemory(), Platform: runtime.GOOS + "/" + runtime.GOARCH,
		WorkerVersion: opts.Version,
	}
	// Without fpcalc an episode cannot be fingerprinted.
	if _, err := output(ctx, opts.Tools.Fpcalc, "-version"); err == nil {
		c.SupportsMarkerDetection = true
	}
	// Without the program there is no transcribing, whatever models are there.
	if _, err := output(ctx, opts.Tools.WhisperCLI, "--help"); err == nil {
		c.SupportsTranscription, c.WhisperModels = true, models(opts.Tools.ModelsDir)
		if opts.Tools.ModelsDir != "" {
			c.DownloadableWhisperModels = opts.Tools.Downloads.speechModels()
		}
	}
	if out, err := output(ctx, opts.Tools.FFmpeg, "-hide_banner", "-version"); err == nil {
		if fields := strings.Fields(out); len(fields) > 2 {
			c.FfmpegVersion = fields[2]
		}
	}
	present, err := listEncoders(ctx, opts.Tools.FFmpeg)
	if err != nil {
		return c
	}
	for _, e := range softwareEncoders {
		if slices.Contains(present, e) {
			c.VideoEncoders = append(c.VideoEncoders, e)
		}
	}
	for _, e := range audioEncoders {
		if slices.Contains(present, e) {
			c.AudioEncoders = append(c.AudioEncoders, e)
		}
	}
	c.Accelerators = detectAccelerators(ctx, opts.Tools, present, cmp.Or(opts.Log, slog.New(slog.DiscardHandler)))
	for _, a := range c.Accelerators {
		for _, codec := range a.EncodeCodecs {
			// Once, however many devices have it.
			if name := codec + backendOf(a.Backend).suffix; !slices.Contains(c.VideoEncoders, name) {
				c.VideoEncoders = append(c.VideoEncoders, name)
			}
		}
	}
	return c
}

// models lists the whisper.cpp models in dir, a quantized one also under the
// name of the model it is a smaller copy of.
func models(dir string) []string {
	if dir == "" {
		return nil
	}
	found, err := filepath.Glob(filepath.Join(dir, "ggml-*.bin"))
	if err != nil {
		return nil
	}
	var out []string
	for _, f := range found {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "ggml-"), ".bin")
		if strings.HasPrefix(name, "silero-") {
			continue // voice activity, not speech to text
		}
		out = append(out, name, quantized.ReplaceAllString(name, ""))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// totalMemory reads how much memory the machine has, or 0.
func totalMemory() int64 {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	lines := bufio.NewScanner(bytes.NewReader(data))
	for lines.Scan() {
		if rest, ok := strings.CutPrefix(lines.Text(), "MemTotal:"); ok {
			if fields := strings.Fields(rest); len(fields) > 0 {
				kib, err := strconv.ParseInt(fields[0], 10, 64)
				if err == nil {
					return kib * 1024
				}
			}
		}
	}
	return 0
}

// Supports returns caps with the kinds of task the handlers can run turned on,
// and what the machine lacks the tools for left off.
func Supports(caps *fractalv1.WorkerCapabilities, handlers Handlers) *fractalv1.WorkerCapabilities {
	has := func(t fractalv1.TranscodeTask_Type) bool { return handlers[t] != nil }
	caps.SupportsRendition = has(fractalv1.TranscodeTask_RENDITION)
	caps.SupportsAudioRendition = has(fractalv1.TranscodeTask_AUDIO_RENDITION)
	caps.SupportsTranscription = caps.SupportsTranscription && has(fractalv1.TranscodeTask_TRANSCRIPTION)
	caps.SupportsTrickplay = has(fractalv1.TranscodeTask_TRICKPLAY)
	caps.SupportsMarkerDetection = caps.SupportsMarkerDetection && has(fractalv1.TranscodeTask_MARKER_DETECTION)
	return caps
}
