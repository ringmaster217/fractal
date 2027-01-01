package transcode

import (
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestCapable(t *testing.T) {
	worker := func(encoders []string, accelerators ...*fractalv1.Accelerator) *agent {
		return &agent{
			labels: map[string]string{"zone": "a"},
			caps:   &fractalv1.WorkerCapabilities{SupportsRendition: true, VideoEncoders: encoders, Accelerators: accelerators},
		}
	}
	nvidia := &fractalv1.Accelerator{Backend: fractalv1.HardwareAccelerationSettings_NVENC, EncodeCodecs: []string{"h264", "hevc"}}
	rendition := func(codec fractalv1.VideoEncodeSpec_Codec, mode fractalv1.HardwareAccelerationSettings_Mode,
		change ...func(*fractalv1.ProfileSpec),
	) *need {
		p := &fractalv1.ProfileSpec{
			Video:                &fractalv1.VideoEncodeSpec{Codec: codec},
			HardwareAcceleration: &fractalv1.HardwareAccelerationSettings{Mode: mode, HardwareEncode: true, AllowSoftwareFallback: true},
		}
		for _, fn := range change {
			fn(p)
		}
		return &need{typ: fractalv1.TranscodeTask_RENDITION, spec: &fractalv1.TranscodeTask{ProfileSpec: p}}
	}
	const (
		h264      = fractalv1.VideoEncodeSpec_H264
		hevc      = fractalv1.VideoEncodeSpec_HEVC
		off       = fractalv1.HardwareAccelerationSettings_DISABLED
		preferred = fractalv1.HardwareAccelerationSettings_PREFERRED
		required  = fractalv1.HardwareAccelerationSettings_REQUIRED
	)
	software := worker([]string{"libx264"})
	gpu := worker([]string{"h264_nvenc", "hevc_nvenc"}, nvidia)

	hdr := func(n *need) *need {
		n.dynamic = fractalv1.VideoStream_HDR10
		n.spec.ProfileSpec.DynamicRangeHandling = fractalv1.TranscodeProfile_PRESERVE
		return n
	}
	for name, c := range map[string]struct {
		agent *agent
		need  *need
		want  bool
	}{
		"software":            {software, rendition(h264, off), true},
		"other codec":         {software, rendition(hevc, off), false},
		"software only, gpu":  {gpu, rendition(h264, off), false},
		"preferred, software": {software, rendition(h264, preferred), true},
		"preferred, gpu":      {gpu, rendition(h264, preferred), true},
		"required, software":  {software, rendition(h264, required), false},
		"required, gpu":       {gpu, rendition(h264, required), true},
		"backend not allowed": {gpu, rendition(h264, required, func(p *fractalv1.ProfileSpec) {
			p.HardwareAcceleration.AllowedBackends = []fractalv1.HardwareAccelerationSettings_Backend{fractalv1.HardwareAccelerationSettings_QSV}
		}), false},
		"codec not for hardware": {software, rendition(h264, required, func(p *fractalv1.ProfileSpec) {
			p.HardwareAcceleration.HardwareCodecs = []fractalv1.VideoEncodeSpec_Codec{hevc}
		}), true},
		"no fallback":       {software, rendition(h264, preferred, func(p *fractalv1.ProfileSpec) { p.HardwareAcceleration.AllowSoftwareFallback = false }), false},
		"named encoder":     {gpu, rendition(h264, preferred, func(p *fractalv1.ProfileSpec) { p.Video.Encoder = "libx264" }), false},
		"selector":          {software, rendition(h264, off, func(p *fractalv1.ProfileSpec) { p.WorkerSelector = map[string]string{"zone": "a"} }), true},
		"selector misses":   {software, rendition(h264, off, func(p *fractalv1.ProfileSpec) { p.WorkerSelector = map[string]string{"zone": "b"} }), false},
		"hardware h264 HDR": {gpu, hdr(rendition(h264, required)), false},
		"hardware hevc HDR": {gpu, hdr(rendition(hevc, required)), true},
	} {
		if got := capable(c.agent, c.need); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestCapableOfModel(t *testing.T) {
	a := &agent{caps: &fractalv1.WorkerCapabilities{
		SupportsTranscription: true, WhisperModels: []string{"mine"}, DownloadableWhisperModels: []string{"base"},
	}}
	for name, want := range map[string]bool{"mine": true, "base": true, "theirs": false} {
		n := &need{typ: fractalv1.TranscodeTask_TRANSCRIPTION, spec: &fractalv1.TranscodeTask{
			TranscriptionSpec: &fractalv1.TranscriptionSpec{Model: fractalv1.TranscriptionSettings_CUSTOM, CustomModelId: name},
		}}
		if got := capable(a, n); got != want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
