package worker

import (
	"bufio"
	"bytes"
	"context"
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

type hardware struct {
	backend fractalv1.HardwareAccelerationSettings_Backend
	suffix  string
	// before and filter are what a test encode needs ahead of the input and on
	// the way to the encoder.
	before []string
	filter string
}

func hardwareBackends(vaapiDevice string) []hardware {
	return []hardware{
		{backend: fractalv1.HardwareAccelerationSettings_NVENC, suffix: "_nvenc"},
		{
			backend: fractalv1.HardwareAccelerationSettings_VAAPI, suffix: "_vaapi",
			before: []string{"-vaapi_device", vaapiDevice}, filter: "format=nv12,hwupload",
		},
		{
			backend: fractalv1.HardwareAccelerationSettings_QSV, suffix: "_qsv",
			before: []string{"-init_hw_device", "qsv=hw", "-filter_hw_device", "hw"}, filter: "format=nv12,hwupload=extra_hw_frames=64",
		},
		{backend: fractalv1.HardwareAccelerationSettings_VIDEOTOOLBOX, suffix: "_videotoolbox"},
		{backend: fractalv1.HardwareAccelerationSettings_AMF, suffix: "_amf"},
		{backend: fractalv1.HardwareAccelerationSettings_V4L2M2M, suffix: "_v4l2m2m"},
		{backend: fractalv1.HardwareAccelerationSettings_RKMPP, suffix: "_rkmpp"},
	}
}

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
	// VAAPIDevice is the render node tried for VAAPI; "" tries the first.
	VAAPIDevice string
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
	device := opts.VAAPIDevice
	if device == "" {
		device = "/dev/dri/renderD128"
	}
	// An encoder ffmpeg was built with says nothing of the machine: each is
	// tried.
	for _, hw := range hardwareBackends(device) {
		accelerator := &fractalv1.Accelerator{Backend: hw.backend}
		for _, codec := range []string{"h264", "hevc", "av1"} {
			encoder := codec + hw.suffix
			if slices.Contains(present, encoder) && tryEncode(ctx, opts.Tools.FFmpeg, hw, encoder) {
				c.VideoEncoders = append(c.VideoEncoders, encoder)
				accelerator.EncodeCodecs = append(accelerator.EncodeCodecs, codec)
			}
		}
		if len(accelerator.EncodeCodecs) == 0 {
			continue
		}
		accelerator.Name = hw.backend.String()
		switch hw.backend {
		case fractalv1.HardwareAccelerationSettings_NVENC:
			if name, err := output(ctx, "nvidia-smi", "--query-gpu=name", "--format=csv,noheader"); err == nil {
				accelerator.Name, _, _ = strings.Cut(strings.TrimSpace(name), "\n")
			}
		case fractalv1.HardwareAccelerationSettings_VAAPI:
			accelerator.Device = device
		}
		c.Accelerators = append(c.Accelerators, accelerator)
	}
	return c
}

func tryEncode(ctx context.Context, ffmpeg string, hw hardware, encoder string) bool {
	args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error"}, hw.before...)
	args = append(args, "-f", "lavfi", "-i", "color=black:s=640x360:r=25:d=0.2")
	if hw.filter != "" {
		args = append(args, "-vf", hw.filter)
	}
	args = append(args, "-c:v", encoder, "-f", "null", "-")
	_, err := output(ctx, ffmpeg, args...)
	return err == nil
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
