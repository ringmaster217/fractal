package worker

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
	"github.com/ringmaster217/fractal/internal/media/mediatest"
)

type hwSettings = fractalv1.HardwareAccelerationSettings

const (
	off       = fractalv1.HardwareAccelerationSettings_DISABLED
	preferred = fractalv1.HardwareAccelerationSettings_PREFERRED
	required  = fractalv1.HardwareAccelerationSettings_REQUIRED
)

func hwJob(hw *hwSettings, codec fractalv1.VideoEncodeSpec_Codec, encoder string, have ...*fractalv1.Accelerator) (*Job, *fractalv1.ProfileSpec) {
	spec := &fractalv1.ProfileSpec{
		Video: &fractalv1.VideoEncodeSpec{
			Codec: codec, Encoder: encoder, Width: 1280, Height: 720, BitrateBps: 3_000_000, MaxBitrateBps: 4_500_000, Preset: "medium",
		},
		HardwareAcceleration: hw, DynamicRangeHandling: fractalv1.TranscodeProfile_TONEMAP,
	}
	return &Job{
		Lease: &fractalv1.TaskLease{Task: &fractalv1.TranscodeTask{ProfileSpec: spec}}, Accelerators: have,
		Tools: Tools{FFmpeg: "ffmpeg", FFprobe: "ffprobe"},
	}, spec
}

func on(b backend, codecs ...string) *fractalv1.Accelerator {
	return &fractalv1.Accelerator{Backend: b, EncodeCodecs: codecs, DecodeCodecs: []string{"h264", "hevc"}}
}

func described(t *testing.T, job *Job, spec *fractalv1.ProfileSpec, source string, picture *media.Picture, hdr bool) []*pipeline {
	t.Helper()
	src := &fractalv1.VideoStream{Codec: source, DynamicRange: fractalv1.VideoStream_SDR}
	if hdr {
		src.DynamicRange = fractalv1.VideoStream_HDR10
	}
	out, err := pipelines(spec, src, picture, chooseAccelerator(job, spec), "libx264", false, job.Tools.Device)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func names(pipelines []*pipeline) string {
	var out []string
	for _, p := range pipelines {
		out = append(out, p.name)
	}
	return strings.Join(out, "; ")
}

func command(p *pipeline) string {
	return strings.Join(p.input, " ") + " -i IN -vf " + strings.Join(p.filters, ",") + " " + strings.Join(p.output, " ")
}

// The mode settings, as the scheduler reads them (canEncodeVideo).
func TestHardwareModes(t *testing.T) {
	const h264 = fractalv1.VideoEncodeSpec_H264
	picture := &media.Picture{Width: 1920, Height: 1080, SampleAspect: 1, FrameRate: 24}
	gpu := on(vaapi, "h264", "hevc")
	settings := func(mode fractalv1.HardwareAccelerationSettings_Mode, change ...func(*hwSettings)) *hwSettings {
		s := &hwSettings{Mode: mode, HardwareDecode: true, HardwareEncode: true, AllowSoftwareFallback: true}
		for _, c := range change {
			c(s)
		}
		return s
	}
	all := "h264_vaapi, all on the device; h264_vaapi, decoding on the device; h264_vaapi"
	for name, c := range map[string]struct {
		hw      *hwSettings
		encoder string
		have    []*fractalv1.Accelerator
		want    string
	}{
		"none":           {nil, "", []*fractalv1.Accelerator{gpu}, "libx264"},
		"disabled":       {settings(off), "", []*fractalv1.Accelerator{gpu}, "libx264"},
		"preferred":      {settings(preferred), "", []*fractalv1.Accelerator{gpu}, all + "; libx264"},
		"no hardware":    {settings(preferred), "", nil, "libx264"},
		"required":       {settings(required), "", []*fractalv1.Accelerator{gpu}, all},
		"required, none": {settings(required), "", nil, ""},
		"no fallback":    {settings(preferred, func(s *hwSettings) { s.AllowSoftwareFallback = false }), "", []*fractalv1.Accelerator{gpu}, all},
		"other backend": {
			settings(preferred, func(s *hwSettings) { s.AllowedBackends = []backend{nvenc} }), "", []*fractalv1.Accelerator{gpu}, "libx264",
		},
		"other codec": {
			settings(required, func(s *hwSettings) {
				s.HardwareCodecs = []fractalv1.VideoEncodeSpec_Codec{fractalv1.VideoEncodeSpec_HEVC}
			}),
			"", []*fractalv1.Accelerator{gpu}, "libx264",
		},
		"named software": {settings(preferred), "libx264", []*fractalv1.Accelerator{gpu}, "libx264, decoding on the device; libx264"},
		"named hardware": {settings(required), "h264_vaapi", []*fractalv1.Accelerator{on(nvenc, "h264"), gpu}, all},
		"decode only": {
			settings(required, func(s *hwSettings) { s.HardwareEncode = false }), "", []*fractalv1.Accelerator{gpu},
			"libx264, decoding on the device",
		},
		"encode only": {
			settings(required, func(s *hwSettings) { s.HardwareDecode = false }), "", []*fractalv1.Accelerator{gpu}, "h264_vaapi",
		},
	} {
		job, spec := hwJob(c.hw, h264, c.encoder, c.have...)
		if got := names(described(t, job, spec, "h264", picture, false)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestHardwareCommands(t *testing.T) {
	sd := &media.Picture{Width: 1920, Height: 800, SampleAspect: 1, FrameRate: 24}
	for _, c := range []struct {
		backend backend
		device  string
		hdr     bool
		first   []string // in the command of the best pipeline
	}{
		{nvenc, "1", false, []string{
			"-hwaccel cuda -hwaccel_device 1 -hwaccel_output_format cuda -i", "scale_cuda=w=1280:h=532:format=nv12,setsar=1",
			"-c:v h264_nvenc -gpu 1 -preset p4 -rc vbr -b:v 3000000 -forced-idr 1 -maxrate 4500000 -bufsize 9000000",
		}},
		{nvenc, "", true, []string{"-hwaccel cuda -i", "libplacebo=w=1280:h=532:tonemapping=hable", "-color_trc bt709"}},
		{vaapi, "/dev/dri/renderD129", false, []string{
			"-vaapi_device /dev/dri/renderD129 -hwaccel vaapi -hwaccel_device /dev/dri/renderD129 -hwaccel_output_format vaapi",
			"scale_vaapi=w=1280:h=532:format=nv12", "-c:v h264_vaapi -rc_mode VBR -b:v 3000000 -maxrate 4500000",
		}},
		{vaapi, "", true, []string{"scale_vaapi=w=1280:h=532,tonemap_vaapi=format=nv12:t=bt709"}},
		{qsv, "", false, []string{
			"-init_hw_device qsv=hw,child_device=/dev/dri/renderD128 -filter_hw_device hw -hwaccel qsv -hwaccel_device hw",
			"vpp_qsv=w=1280:h=532:format=nv12", "-c:v h264_qsv -preset medium -b:v 3000000 -forced_idr 1",
		}},
		{qsv, "", true, []string{"vpp_qsv=w=1280:h=532:tonemap=1:format=nv12"}},
		{videotoolbox, "", false, []string{"-hwaccel videotoolbox -i", "format=nv12", "-c:v h264_videotoolbox -b:v 3000000"}},
		{amf, "", false, []string{"-hwaccel auto -i", "-c:v h264_amf -quality balanced -rc vbr_peak -b:v 3000000"}},
		{v4l2m2m, "", false, []string{" -i IN", "format=nv12 -c:v h264_v4l2m2m -b:v 3000000 -maxrate"}},
		{rkmpp, "", false, []string{"-hwaccel rkmpp -i", "-c:v h264_rkmpp -rc_mode VBR -b:v 3000000"}},
	} {
		job, spec := hwJob(&hwSettings{Mode: preferred, HardwareDecode: true, HardwareEncode: true, TonemapOnGpu: true},
			fractalv1.VideoEncodeSpec_H264, "", on(c.backend, "h264"))
		job.Tools.Device = c.device
		got := described(t, job, spec, "h264", sd, c.hdr)
		if len(got) == 0 {
			t.Fatalf("%v: nothing", c.backend)
		}
		for _, want := range c.first {
			if !strings.Contains(command(got[0]), want) {
				t.Errorf("%v (hdr %v): %s\nhas no %q", c.backend, c.hdr, command(got[0]), want)
			}
		}
		if !strings.Contains(command(got[0]), "-force_key_frames expr:gte(t,n_forced*6)") {
			t.Errorf("%v: no key frames: %s", c.backend, command(got[0]))
		}
	}

	// Constant quality, 10 bits, deinterlacing and dropped frames.
	crf := int32(23)
	odd := &media.Picture{Width: 720, Height: 576, SampleAspect: 64.0 / 45, FrameRate: 50, Interlaced: true}
	for _, c := range []struct {
		backend backend
		want    []string
	}{
		{vaapi, []string{"deinterlace_vaapi=auto=1,framestep=2,scale_vaapi=w=1024:h=576:format=p010le", "-rc_mode QVBR -global_quality 23", "-profile:v main10", "-tag:v hvc1"}},
		{nvenc, []string{"bwdif_cuda=deint=interlaced,framestep=2,scale_cuda", "-rc vbr -cq 23 -b:v 0"}},
		{qsv, []string{"vpp_qsv=deinterlace=2,framestep=2,vpp_qsv=w=1024:h=576:format=p010le", "-global_quality 23"}},
	} {
		job, spec := hwJob(&hwSettings{Mode: required, HardwareDecode: true, HardwareEncode: true},
			fractalv1.VideoEncodeSpec_HEVC, "", on(c.backend, "hevc"))
		spec.Video.Crf, spec.Video.MaxFrameRate, spec.Video.PixelFormat = &crf, 30, "yuv420p10le"
		got := described(t, job, spec, "h264", odd, false)
		for _, want := range c.want {
			if !strings.Contains(command(got[0]), want) {
				t.Errorf("%v: %s\nhas no %q", c.backend, command(got[0]), want)
			}
		}
	}

	// What the hardware cannot do is left to software: 10-bit H.264, a source it
	// does not decode, a turned picture.
	job, spec := hwJob(&hwSettings{Mode: preferred, HardwareDecode: true, HardwareEncode: true, AllowSoftwareFallback: true},
		fractalv1.VideoEncodeSpec_H264, "", on(vaapi, "h264"))
	spec.Video.PixelFormat = "yuv420p10le"
	if got := names(described(t, job, spec, "h264", sd, false)); got != "libx264" {
		t.Errorf("10-bit: %s", got)
	}
	spec.Video.PixelFormat = ""
	if got := names(described(t, job, spec, "mpeg4", sd, false)); got != "h264_vaapi; libx264" {
		t.Errorf("not decoded: %s", got)
	}
	turned := &media.Picture{Width: 1920, Height: 1080, SampleAspect: 1, FrameRate: 24, Rotated: true}
	if got := names(described(t, job, spec, "h264", turned, false)); got != "h264_vaapi, decoding on the device; h264_vaapi; libx264" {
		t.Errorf("turned: %s", got)
	}
}

func TestHardwareSessions(t *testing.T) {
	e := &encoders{}
	release, err := e.session(t.Context(), nvenc, 1, true)
	if err != nil || release == nil {
		t.Fatal(err)
	}
	// Full: not waited for where there is another way, and waited for otherwise.
	if again, err := e.session(t.Context(), nvenc, 1, false); err != nil || again != nil {
		t.Errorf("full: %v", err)
	}
	if other, _ := e.session(t.Context(), vaapi, 1, false); other == nil {
		t.Error("another accelerator is full too")
	}
	short, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := e.session(short, nvenc, 1, true); err == nil {
		t.Error("no waiting")
	}
	waited := make(chan func())
	go func() {
		next, _ := e.session(t.Context(), nvenc, 1, true)
		waited <- next
	}()
	time.Sleep(10 * time.Millisecond)
	release()
	select {
	case next := <-waited:
		if next == nil {
			t.Error("not given the session")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
	job := &Job{Accelerators: []*fractalv1.Accelerator{{Backend: nvenc, MaxSessions: 3}}}
	for limit, want := range map[int]int{0: 3, 2: 2, 8: 3} {
		if got := sessionLimit(job, nvenc, limit); got != want {
			t.Errorf("limit %d: %d", limit, got)
		}
	}
}

// Every accelerator the machine has really encodes, decodes and tonemaps.
func TestHardwareEncode(t *testing.T) {
	mediatest.Require(t, "ffmpeg", "ffprobe")
	ctx := t.Context()
	found := Detect(ctx, DetectOptions{Tools: Tools{FFmpeg: "ffmpeg", FFprobe: "ffprobe"}}).Accelerators
	if len(found) == 0 {
		t.Skip("no accelerator here")
	}
	dir := t.TempDir()
	make := func(name string, args ...string) string {
		path := filepath.Join(dir, name)
		args = append([]string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=s=1280x720:r=24:d=4"}, append(args, path)...)
		if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v\n%s", err, out)
		}
		return path
	}
	sdr := make("sdr.mkv", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p")
	hdr := make("hdr.mkv", "-vf", "format=yuv420p10le", "-c:v", "libx265", "-preset", "ultrafast", "-x265-params",
		"colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:log-level=error")
	for _, a := range found {
		t.Logf("%v: encodes %v, decodes %v", a.Backend, a.EncodeCodecs, a.DecodeCodecs)
		for _, codec := range a.EncodeCodecs {
			for _, source := range []string{sdr, hdr} {
				n := map[string]fractalv1.VideoEncodeSpec_Codec{"h264": 1, "hevc": 2, "av1": 3}[codec]
				job, spec := hwJob(&hwSettings{Mode: required, HardwareDecode: true, HardwareEncode: true, TonemapOnGpu: true,
					AllowedBackends: []backend{a.Backend}}, n, "", found...)
				spec.Video.Width, spec.Video.Height = 640, 360
				spec.SegmentDuration = nil
				probed, err := media.Probe(ctx, "ffprobe", source)
				if err != nil {
					t.Fatal(err)
				}
				picture, err := media.ProbePicture(ctx, "ffprobe", source)
				if err != nil {
					t.Fatal(err)
				}
				attempts, err := pipelines(spec, probed.Source.Video, picture, chooseAccelerator(job, spec), "", false, "")
				if err != nil {
					t.Fatal(err)
				}
				out := t.TempDir()
				used, err := (&encoders{}).encode(ctx, job, out, source, 4*time.Second, attempts)
				log, _ := job.log.snapshot()
				if err != nil {
					t.Errorf("%v %s from %s: %v\n%s", a.Backend, codec, filepath.Base(source), err, log)
					continue
				}
				t.Logf("%s from %s: %s", codec, filepath.Base(source), used.name)
				durations, err := segments(out)
				if err != nil || len(durations) != 1 || durations[0].AsDuration() != 4*time.Second {
					t.Errorf("%s: segments %v %v", used.name, durations, err)
				}
				made, err := media.ProbePicture(ctx, "ffprobe", filepath.Join(out, initName))
				if err != nil || made.Width != 640 || made.Height != 360 {
					t.Errorf("%s: made %+v %v", used.name, made, err)
				}
				if source == hdr && !slices.ContainsFunc(used.output, func(s string) bool { return s == "bt709" }) {
					t.Errorf("%s: not tonemapped: %v", used.name, used.output)
				}
			}
		}
	}
}
