package worker

// Encoding and decoding on accelerators (spec section 7.5). A rendition is made
// by the first of a list of pipelines that works: the whole way on the GPU,
// then with less of it on the GPU, and at last, where allowed, in software. A
// worker with several GPUs shares its tasks among them, and one that fails on a
// GPU is tried on the next.
//
// NVENC, VAAPI and QSV decode, scale, tonemap and encode. AMF on Windows
// encodes, and decodes with Direct3D 11, on each AMD adapter by itself (see
// hardware_amd.go); its frames go through memory, and the scaling and tonemapping
// are not done on the adapter. VideoToolbox, AMF elsewhere, V4L2 and RKMPP have
// only their commands built here; they have never been run.
//
// A device is a render node ("/dev/dri/renderD128") for VAAPI and QSV, the
// number of a CUDA device ("1") for NVENC, and "amd:1" for the AMD adapter of
// that number on Windows. A bare number is never an AMD adapter, so that a
// machine with NVIDIA and AMD cards keeps the meaning it had.

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

type backend = fractalv1.HardwareAccelerationSettings_Backend

const (
	nvenc        = fractalv1.HardwareAccelerationSettings_NVENC
	qsv          = fractalv1.HardwareAccelerationSettings_QSV
	vaapi        = fractalv1.HardwareAccelerationSettings_VAAPI
	videotoolbox = fractalv1.HardwareAccelerationSettings_VIDEOTOOLBOX
	amf          = fractalv1.HardwareAccelerationSettings_AMF
	v4l2m2m      = fractalv1.HardwareAccelerationSettings_V4L2M2M
	rkmpp        = fractalv1.HardwareAccelerationSettings_RKMPP
)

const defaultRenderNode = "/dev/dri/renderD128"

// renderNodes matches those of the machine; tests replace it.
var renderNodes = "/dev/dri/renderD*"

// accelerator is how ffmpeg is told of a backend.
type accelerator struct {
	backend backend
	suffix  string // of its encoders
	hwaccel string // for decoding; "" if it is not decoded on
	frames  string // the format of decoded frames left on the device
}

var accelerators = []accelerator{
	{backend: nvenc, suffix: "_nvenc", hwaccel: "cuda", frames: "cuda"},
	{backend: vaapi, suffix: "_vaapi", hwaccel: "vaapi", frames: "vaapi"},
	{backend: qsv, suffix: "_qsv", hwaccel: "qsv", frames: "qsv"},
	{backend: videotoolbox, suffix: "_videotoolbox", hwaccel: "videotoolbox"},
	{backend: amf, suffix: "_amf", hwaccel: "auto"},
	{backend: v4l2m2m, suffix: "_v4l2m2m"},
	{backend: rkmpp, suffix: "_rkmpp", hwaccel: "rkmpp"},
}

func backendOf(b backend) accelerator {
	for _, a := range accelerators {
		if a.backend == b {
			return a
		}
	}
	return accelerator{backend: b}
}

// hardwareEncoder reads the codec and backend of a hardware encoder's name.
func hardwareEncoder(name string) (codec string, b backend, ok bool) {
	for _, a := range accelerators {
		if codec, found := strings.CutSuffix(name, a.suffix); found {
			return codec, a.backend, true
		}
	}
	return "", 0, false
}

func renderNode(device string) string {
	if strings.HasPrefix(device, "/") {
		return device
	}
	return defaultRenderNode
}

// cudaDevice is the number of the CUDA device selected, or "".
func cudaDevice(device string) string {
	if _, err := strconv.ParseUint(device, 10, 16); err != nil {
		return ""
	}
	return device
}

// deviceList is the devices configured, the preferred first.
func deviceList(configured string) []string {
	var out []string
	for _, d := range strings.Split(configured, ",") {
		if d = strings.TrimSpace(d); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

// devices are those a backend is to be tried on: of the render nodes or CUDA
// numbers configured, or else every render node and the first CUDA device.
func devices(b backend, configured string) []string {
	var nodes, numbers []string
	for _, d := range deviceList(configured) {
		switch {
		case strings.HasPrefix(d, "/"):
			nodes = append(nodes, d)
		case cudaDevice(d) != "":
			numbers = append(numbers, d)
		}
	}
	switch b {
	case vaapi, qsv:
		if len(nodes) == 0 {
			nodes, _ = filepath.Glob(renderNodes)
		}
		if len(nodes) == 0 {
			return []string{defaultRenderNode}
		}
		return nodes
	case nvenc:
		if len(numbers) > 0 {
			return numbers
		}
	}
	return []string{""}
}

// setup are the arguments, ahead of the input, that open the device for
// filters and encoding.
func (a accelerator) setup(device string) []string {
	switch a.backend {
	case vaapi:
		return []string{"-vaapi_device", renderNode(device)}
	case qsv:
		return []string{"-init_hw_device", "qsv=hw,child_device=" + renderNode(device), "-filter_hw_device", "hw"}
	case amf:
		if n, ok := amdAdapter(device); ok {
			return []string{"-init_hw_device", "d3d11va=dx:" + n, "-filter_hw_device", "dx"}
		}
	}
	return nil
}

// decode are the arguments, ahead of the input, that decode on the device,
// leaving the frames there if asked.
func (a accelerator) decode(device string, keep bool) []string {
	if a.hwaccel == "" {
		return nil
	}
	args := []string{"-hwaccel", a.hwaccel}
	switch a.backend {
	case amf:
		// By the number, so that it needs no setup.
		if n, ok := amdAdapter(device); ok {
			args = []string{"-hwaccel", "d3d11va", "-hwaccel_device", n}
		}
	case vaapi:
		args = append(args, "-hwaccel_device", renderNode(device))
	case qsv:
		args = append(args, "-hwaccel_device", "hw")
	case nvenc:
		if n := cudaDevice(device); n != "" {
			args = append(args, "-hwaccel_device", n)
		}
	}
	if keep && a.frames != "" {
		args = append(args, "-hwaccel_output_format", a.frames)
	}
	return args
}

// uploads is whether the frames are taken to the device before the encoder.
func (a accelerator) uploads(device string) bool {
	_, adapter := amdAdapter(device)
	return a.backend == vaapi || a.backend == qsv || (a.backend == amf && adapter)
}

// upload are the filters that take frames in memory to the encoder.
func (a accelerator) upload(device string, tenBit bool) []string {
	format := "nv12"
	if tenBit {
		format = "p010le"
	}
	switch a.backend {
	case vaapi:
		return []string{"format=" + format, "hwupload"}
	case qsv:
		return []string{"format=" + format, "hwupload=extra_hw_frames=64"}
	case amf:
		if a.uploads(device) {
			return []string{"format=" + format, "hwupload"}
		}
	}
	return []string{"format=" + format}
}

// use is what of an accelerator a rendition may be made with.
type use struct {
	found    bool
	with     accelerator
	device   string   // its render node, CUDA number or "amd:N"; "" is the first
	decodes  []string // the codecs it decodes
	encode   bool     // encode on it
	decode   bool     // decode on it
	software bool     // encoding in software is allowed
	without  bool     // and doing without the accelerator altogether
	tonemap  bool     // tonemap on it
}

// chooseAccelerators applies the task's hardware settings to what the worker
// has. It returns a use for each device that suits, the preferred first, and
// what may be done without any.
func chooseAccelerators(job *Job, spec *fractalv1.ProfileSpec) (onDevices []use, without use) {
	hw := spec.GetHardwareAcceleration()
	codec := videoEncoders[spec.GetVideo().GetCodec()].name
	mode := hw.GetMode()
	if list := hw.GetHardwareCodecs(); len(list) > 0 && !slices.Contains(list, spec.GetVideo().GetCodec()) {
		mode = fractalv1.HardwareAccelerationSettings_DISABLED
	}
	fallback := mode != fractalv1.HardwareAccelerationSettings_REQUIRED &&
		(mode != fractalv1.HardwareAccelerationSettings_PREFERRED || hw.GetAllowSoftwareFallback())
	without = use{software: fallback, without: fallback}
	if mode != fractalv1.HardwareAccelerationSettings_REQUIRED && mode != fractalv1.HardwareAccelerationSettings_PREFERRED {
		return nil, without
	}
	// A profile that names an encoder is encoded with that one.
	named := spec.GetVideo().GetEncoder()
	_, only, hardware := hardwareEncoder(named)
	encode := hw.GetHardwareEncode() && (named == "" || hardware)
	taken := map[string]bool{}
	for _, a := range job.Accelerators {
		if len(hw.GetAllowedBackends()) > 0 && !slices.Contains(hw.GetAllowedBackends(), a.Backend) {
			continue
		}
		if encode && (!slices.Contains(a.EncodeCodecs, codec) || (hardware && a.Backend != only)) {
			continue
		}
		// A device that more than one backend reaches is used by the first.
		if id := deviceID(a.Backend, a.Device); taken[id] {
			continue
		} else {
			taken[id] = true
		}
		u := use{
			found: true, with: backendOf(a.Backend), device: a.Device, decodes: a.DecodeCodecs,
			encode: encode, decode: hw.GetHardwareDecode(), tonemap: hw.GetTonemapOnGpu(),
		}
		// Encoding in software with a device that only decodes is still the use
		// of hardware that was asked for.
		u.software = !u.encode && u.decode
		onDevices = append(onDevices, u)
	}
	order := deviceList(job.Tools.Device)
	rank := func(u use) int {
		if i := slices.Index(order, u.device); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(onDevices, func(a, b use) int { return rank(a) - rank(b) })
	return onDevices, without
}

// deviceID tells devices apart: by path or number, and where there is neither,
// by backend.
func deviceID(b backend, device string) string { return cmp.Or(device, b.String()) }

// pipeline is one way of making a rendition.
type pipeline struct {
	name    string // for the task's log
	input   []string
	filters []string
	output  []string
	plan    *videoPlan
}

// fit is the size of the picture scaled into the profile's box, as the scale
// filter does it.
func fit(picture *media.Picture, v *fractalv1.VideoEncodeSpec) (int, int) {
	width, height := float64(picture.Width)*picture.SampleAspect, float64(picture.Height)
	w, h := width, height
	if v.GetWidth() > 0 {
		w = min(w, float64(v.GetWidth()))
	}
	if v.GetHeight() > 0 {
		h = min(h, float64(v.GetHeight()))
	}
	w, h = min(w, math.Round(h*width/height)), min(h, math.Round(w*height/width))
	return int(w) &^ 1, int(h) &^ 1
}

// gpuFilters scale, and tonemap if asked, frames that stay on the device.
func gpuFilters(a accelerator, plan *videoPlan, picture *media.Picture, v *fractalv1.VideoEncodeSpec, tonemap bool) []string {
	var out []string
	if picture.Interlaced {
		out = append(out, map[backend]string{
			nvenc: "bwdif_cuda=deint=interlaced", vaapi: "deinterlace_vaapi=auto=1", qsv: "vpp_qsv=deinterlace=2",
		}[a.backend])
	}
	if plan.step > 1 {
		out = append(out, "framestep="+strconv.Itoa(plan.step))
	}
	w, h := fit(picture, v)
	size := fmt.Sprintf("w=%d:h=%d", w, h)
	format := "nv12"
	if strings.Contains(plan.pixelFormat, "10") {
		format = "p010le"
	}
	switch {
	case a.backend == vaapi && tonemap:
		out = append(out, "scale_vaapi="+size, "tonemap_vaapi=format="+format+":t=bt709:m=bt709:p=bt709")
	case a.backend == qsv && tonemap:
		out = append(out, "vpp_qsv="+size+":tonemap=1:format="+format+
			":out_color_matrix=bt709:out_color_primaries=bt709:out_color_transfer=bt709")
	case a.backend == qsv:
		out = append(out, "vpp_qsv="+size+":format="+format)
	case a.backend == nvenc:
		out = append(out, "scale_cuda="+size+":format="+format)
	default:
		out = append(out, "scale_vaapi="+size+":format="+format)
	}
	return append(out, "setsar=1")
}

// placeboFilters scale and tonemap on the GPU through Vulkan, from frames in
// memory to frames in memory.
func placeboFilters(plan *videoPlan, picture *media.Picture, v *fractalv1.VideoEncodeSpec) []string {
	var out []string
	if picture.Interlaced {
		out = append(out, "bwdif=mode=send_frame:deint=interlaced")
	}
	if plan.step > 1 {
		out = append(out, "framestep="+strconv.Itoa(plan.step))
	}
	w, h := fit(picture, v)
	return append(out, fmt.Sprintf("libplacebo=w=%d:h=%d:tonemapping=hable:colorspace=bt709:color_primaries=bt709:"+
		"color_trc=bt709:range=tv:format=%s", w, h, plan.pixelFormat), "setsar=1")
}

// hardwarePlan is the plan of an encode on an accelerator, or nil if it cannot
// make what is asked for.
func hardwarePlan(spec *fractalv1.ProfileSpec, src *fractalv1.VideoStream, picture *media.Picture) *videoPlan {
	plan, err := planVideo(spec, src, picture, "the accelerator", false)
	if err != nil {
		return nil
	}
	switch plan.pixelFormat {
	case "yuv420p":
		return plan
	case "yuv420p10le":
		// Hardware H.264 has no 10 bits.
		if spec.GetVideo().GetCodec() != fractalv1.VideoEncodeSpec_H264 {
			return plan
		}
	}
	return nil
}

// pipelines lists the ways to make a rendition, the best first. software is the
// encoder of those that encode in software.
func pipelines(spec *fractalv1.ProfileSpec, src *fractalv1.VideoStream, picture *media.Picture, u use, software string, dolby bool,
) ([]*pipeline, error) {
	device := u.device
	codec := videoEncoders[spec.GetVideo().GetCodec()].name
	// Whether the source can be decoded on the device. ffmpeg falls back by
	// itself for what of a codec the device lacks.
	decodes := u.found && u.decode && u.with.hwaccel != "" && (u.decodes == nil || slices.Contains(u.decodes, src.GetCodec()))

	var out []*pipeline
	if u.found && u.encode {
		if plan := hardwarePlan(spec, src, picture); plan != nil {
			tenBit := strings.Contains(plan.pixelFormat, "10")
			output := hardwareArgs(u.with, codec, spec, plan, device)
			add := func(name string, input, filters []string) {
				out = append(out, &pipeline{name: codec + u.with.suffix + name, input: input, filters: filters, output: output, plan: plan})
			}
			gpu := plan.tonemapped && u.tonemap
			// Frames that never leave the device. A turned picture is turned in
			// memory, and NVDEC has no tonemapper of its own.
			if decodes && u.with.frames != "" && !picture.Rotated && (!plan.tonemapped || (gpu && u.with.backend != nvenc)) {
				add(", all on the device", slices.Concat(u.with.setup(device), u.with.decode(device, true)),
					gpuFilters(u.with, plan, picture, spec.Video, gpu))
			}
			inputs := []struct {
				name string
				args []string
			}{{"", u.with.setup(device)}}
			if decodes {
				inputs = slices.Insert(inputs, 0, struct {
					name string
					args []string
				}{", decoding on the device", slices.Concat(u.with.setup(device), u.with.decode(device, false))})
			}
			for _, in := range inputs {
				if gpu {
					add(in.name+", tonemapping with libplacebo", in.args,
						append(placeboFilters(plan, picture, spec.Video), u.with.upload(device, tenBit)...))
				}
				add(in.name, in.args, slices.Concat(plan.filters, u.with.upload(device, tenBit)))
			}
		}
	}

	if u.software {
		plan, err := planVideo(spec, src, picture, software, dolby)
		if err != nil {
			return nil, err
		}
		output := videoArgs(spec, software, plan)
		add := func(name string, input, filters []string) {
			out = append(out, &pipeline{name: software + name, input: input, filters: filters, output: output, plan: plan})
		}
		// Hardware decoding, where encoding in hardware is not wanted.
		if decodes && !u.encode {
			if plan.tonemapped && u.tonemap {
				add(", decoding and tonemapping on the device", u.with.decode(device, false), placeboFilters(plan, picture, spec.Video))
			}
			add(", decoding on the device", u.with.decode(device, false), plan.filters)
		}
		if u.without {
			add("", nil, plan.filters)
		}
	}
	return out, nil
}

// presets maps the names of x264's presets to NVENC's and QSV's.
var presets = map[string][2]string{
	"ultrafast": {"p1", "veryfast"}, "superfast": {"p1", "veryfast"}, "veryfast": {"p2", "veryfast"}, "faster": {"p3", "faster"},
	"fast": {"p3", "fast"}, "medium": {"p4", "medium"}, "slow": {"p5", "slow"}, "slower": {"p6", "slower"},
	"veryslow": {"p7", "veryslow"},
}

// hardwareArgs are a hardware encoder's arguments.
func hardwareArgs(a accelerator, codec string, spec *fractalv1.ProfileSpec, plan *videoPlan, device string) []string {
	v := spec.Video
	number := func(n int64) string { return strconv.FormatInt(n, 10) }
	bitrate, ceiling := v.GetBitrateBps(), v.GetMaxBitrateBps()
	// What the rate control needs when the profile names none.
	guess := videoBitrate(v)
	crf := int(v.GetCrf())
	quality := v.Crf != nil
	args := []string{"-c:v", codec + a.suffix}
	add := func(more ...string) { args = append(args, more...) }
	rate := func() {
		add("-b:v", number(guess))
	}

	switch a.backend {
	case nvenc:
		if n := cudaDevice(device); n != "" {
			add("-gpu", n)
		}
		if p, ok := presets[v.GetPreset()]; ok {
			add("-preset", p[0])
		}
		add("-rc", "vbr")
		if quality {
			add("-cq", strconv.Itoa(crf), "-b:v", "0")
		} else {
			rate()
		}
		add("-forced-idr", "1")
	case vaapi:
		switch {
		case quality && ceiling > 0:
			add("-rc_mode", "QVBR", "-global_quality", strconv.Itoa(crf), "-b:v", number(cmp.Or(bitrate, ceiling*2/3)))
		case quality && codec == "av1":
			// AV1 counts its quantizer to 255.
			add("-rc_mode", "CQP", "-global_quality", strconv.Itoa(min(255, max(1, crf*4))))
		case quality:
			add("-rc_mode", "CQP", "-qp", strconv.Itoa(crf))
		default:
			add("-rc_mode", "VBR")
			rate()
			// VBR needs a ceiling to vary under.
			ceiling = max(ceiling, guess)
		}
	case qsv:
		if p, ok := presets[v.GetPreset()]; ok {
			add("-preset", p[1])
		}
		if quality {
			add("-global_quality", strconv.Itoa(crf))
		} else {
			rate()
		}
		add("-forced_idr", "1")
	case videotoolbox:
		if quality {
			add("-q:v", strconv.Itoa(min(100, max(1, 100-2*crf))))
		} else {
			rate()
		}
	case amf:
		add("-quality", "balanced")
		if quality {
			qp := crf
			if codec == "av1" {
				// AV1 counts its quantizer to 255.
				qp = min(255, max(1, crf*4))
			}
			add("-rc", "cqp", "-qp_i", strconv.Itoa(qp), "-qp_p", strconv.Itoa(qp))
		} else {
			add("-rc", "vbr_peak")
			rate()
		}
	case rkmpp:
		if quality {
			add("-rc_mode", "CQP", "-qp_init", strconv.Itoa(crf))
		} else {
			add("-rc_mode", "VBR")
			rate()
		}
	default: // V4L2 has a bit rate and nothing else.
		rate()
	}
	if ceiling > 0 {
		add("-maxrate", number(ceiling), "-bufsize", number(2*ceiling))
	}

	if p := v.GetProfile(); p != "" {
		if a.backend == vaapi && codec == "h264" && p == "baseline" {
			p = "constrained_baseline"
		}
		add("-profile:v", p)
	} else if codec == "hevc" && strings.Contains(plan.pixelFormat, "10") {
		add("-profile:v", "main10")
	}
	if l := v.GetLevel(); l != "" && codec != "av1" {
		if n, err := strconv.ParseFloat(l, 64); err == nil && a.backend == qsv && n < 10 {
			l = strconv.Itoa(int(math.Round(n * 10)))
		}
		add("-level", l)
	}
	add("-force_key_frames", "expr:gte(t,n_forced*"+segmentSeconds(spec)+")")
	if codec == "hevc" {
		add("-tag:v", "hvc1")
	}
	switch {
	case plan.tonemapped:
		add("-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709", "-color_range", "tv")
	case plan.transfer != "":
		add("-color_primaries", "bt2020", "-color_trc", plan.transfer, "-colorspace", "bt2020nc")
	}
	return args
}

// videoBitrate is the average a profile aims for, or a guess from its size.
func videoBitrate(v *fractalv1.VideoEncodeSpec) int64 {
	switch {
	case v.GetBitrateBps() > 0:
		return v.GetBitrateBps()
	case v.GetMaxBitrateBps() > 0:
		return v.GetMaxBitrateBps()
	case v.GetWidth() > 0 && v.GetHeight() > 0:
		return int64(v.GetWidth()) * int64(v.GetHeight()) * 2
	}
	return 4_000_000
}

// onDevice is the ways to make a rendition on one device.
type onDevice struct {
	id        string  // of the device, as deviceID gives it
	device    string  // its render node, CUDA number or "amd:N", or ""
	session   backend // the accelerator whose encoding session it takes; 0 none
	limit     int     // the most of those sessions at once; 0 has no limit
	pipelines []*pipeline
}

// ways are how a rendition may be made: on one of the devices, and at last
// without any.
type ways struct {
	devices []*onDevice // the preferred first
	without []*pipeline
}

// waysOf lists them. software is the encoder of those that encode in software.
func waysOf(job *Job, spec *fractalv1.ProfileSpec, src *fractalv1.VideoStream, picture *media.Picture, software string, dolby bool,
) (ways, error) {
	var out ways
	onDevices, without := chooseAccelerators(job, spec)
	for _, u := range onDevices {
		found, err := pipelines(spec, src, picture, u, software, dolby)
		if err != nil {
			return ways{}, err
		}
		if len(found) == 0 {
			continue
		}
		d := &onDevice{id: deviceID(u.with.backend, u.device), device: u.device, pipelines: found}
		if u.encode {
			limit := int(spec.GetHardwareAcceleration().GetMaxConcurrentSessions())
			d.session, d.limit = u.with.backend, sessionLimit(job, u.with.backend, u.device, limit)
		}
		out.devices = append(out.devices, d)
	}
	var err error
	out.without, err = pipelines(spec, src, picture, without, software, dolby)
	return out, err
}

// sessionLimit is the most sessions at once on an accelerator: the lesser of the
// settings' cap and the device's, where either is set.
func sessionLimit(job *Job, b backend, device string, limit int) int {
	for _, a := range job.Accelerators {
		if a.Backend == b && a.Device == device && a.MaxSessions > 0 && (limit == 0 || int(a.MaxSessions) < limit) {
			limit = int(a.MaxSessions)
		}
	}
	return limit
}

// sessionKey is whose encoding sessions are counted.
type sessionKey struct {
	backend backend
	device  string
}

// claim takes a place on one of the devices: of those with a session free, the
// one with the fewest tasks, and the first of equals. It returns how to give the
// place back. With all full it waits, or returns nil.
func (e *encoders) claim(ctx context.Context, from []*onDevice, wait bool) (*onDevice, func(), error) {
	for {
		e.mu.Lock()
		var best *onDevice
		for _, d := range from {
			full := d.session != 0 && d.limit > 0 && e.sessions[sessionKey{d.session, d.id}] >= d.limit
			if !full && (best == nil || e.tasks[d.id] < e.tasks[best.id]) {
				best = d
			}
		}
		if best != nil {
			if e.tasks == nil {
				e.tasks, e.sessions = map[string]int{}, map[sessionKey]int{}
			}
			key := sessionKey{best.session, best.id}
			e.tasks[best.id]++
			e.sessions[key]++
			e.mu.Unlock()
			return best, func() {
				e.mu.Lock()
				defer e.mu.Unlock()
				e.tasks[best.id]--
				e.sessions[key]--
				if e.freed != nil {
					close(e.freed)
					e.freed = nil
				}
			}, nil
		}
		if !wait {
			e.mu.Unlock()
			return nil, nil, nil
		}
		if e.freed == nil {
			e.freed = make(chan struct{})
		}
		freed := e.freed
		e.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-freed:
		}
	}
}

// detectAccelerators tries what ffmpeg was built with on the machine: an
// encoder or decoder it has says nothing of the hardware.
func detectAccelerators(ctx context.Context, tools Tools, present []string, log *slog.Logger) []*fractalv1.Accelerator {
	dir, err := os.MkdirTemp("", "fractal-detect-*")
	if err != nil {
		return nil
	}
	defer func() { _ = os.RemoveAll(dir) }()
	// A moment of each codec that might be decoded, made with what there is.
	samples := map[string]string{}
	for _, s := range []struct{ codec, encoder string }{
		{"h264", "libx264"}, {"hevc", "libx265"}, {"av1", "libsvtav1"}, {"av1", "libaom-av1"}, {"vp9", "libvpx-vp9"},
	} {
		if samples[s.codec] != "" || !slices.Contains(present, s.encoder) {
			continue
		}
		file := filepath.Join(dir, s.codec+".mkv")
		_, err := output(ctx, tools.FFmpeg, "-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi",
			"-i", "color=black:s=640x360:r=25:d=0.2", "-pix_fmt", "yuv420p", "-c:v", s.encoder, file)
		if err == nil {
			samples[s.codec] = file
		}
	}

	var out []*fractalv1.Accelerator
	for _, a := range accelerators {
		// An adapter of AMD's is found by asking Direct3D, where there is one.
		var adapters, chosen []adapter
		var named bool
		targets := devices(a.backend, tools.Device)
		if a.backend == amf && direct3D {
			adapters = listAdapters(ctx, func(ctx context.Context, args ...string) (string, error) {
				return outputAll(ctx, tools.FFmpeg, args...)
			})
			if chosen, named = chooseAdapters(adapters, tools.Device); len(adapters) > 0 {
				targets = nil
				for _, c := range chosen {
					targets = append(targets, c.device())
				}
			}
		}
		var group []*fractalv1.Accelerator
		for _, device := range targets {
			found := &fractalv1.Accelerator{Backend: a.backend, Name: a.backend.String(), Device: device}
			for _, codec := range []string{"h264", "hevc", "av1"} {
				if slices.Contains(present, codec+a.suffix) && tryEncode(ctx, tools, a, device, codec+a.suffix) {
					found.EncodeCodecs = append(found.EncodeCodecs, codec)
				}
			}
			if a.frames != "" {
				for _, codec := range []string{"h264", "hevc", "av1", "vp9"} {
					if samples[codec] != "" && tryDecode(ctx, tools, a, device, samples[codec]) {
						found.DecodeCodecs = append(found.DecodeCodecs, codec)
					}
				}
			}
			if len(found.EncodeCodecs) == 0 && len(found.DecodeCodecs) == 0 {
				continue
			}
			if a.backend == nvenc {
				args := []string{"--query-gpu=name", "--format=csv,noheader"}
				if device != "" {
					args = append(args, "--id="+device)
				}
				if name, err := output(ctx, "nvidia-smi", args...); err == nil {
					found.Name, _, _ = strings.Cut(strings.TrimSpace(name), "\n")
				}
			}
			if i := slices.IndexFunc(adapters, func(c adapter) bool { return c.device() == device }); i >= 0 {
				found.Name = adapters[i].name
			}
			group = append(group, found)
		}
		if len(adapters) > 0 {
			// Those chosen are in the order chosen; else the more capable first.
			if !named {
				byCodecs(group)
			}
			byAdapter := map[int]*fractalv1.Accelerator{}
			for _, f := range group {
				n, _ := amdAdapter(f.Device)
				index, _ := strconv.Atoi(n)
				byAdapter[index] = f
			}
			logAdapters(log, adapters, chosen, byAdapter)
		}
		out = append(out, group...)
	}
	return out
}

func tryEncode(ctx context.Context, tools Tools, a accelerator, device, encoder string) bool {
	args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error"}, a.setup(device)...)
	args = append(args, "-f", "lavfi", "-i", "color=black:s=640x360:r=25:d=0.2")
	if a.uploads(device) {
		args = append(args, "-vf", strings.Join(a.upload(device, false), ","))
	}
	args = append(args, "-c:v", encoder)
	// NVENC picks its device with an option of the encoder.
	if n := cudaDevice(device); a.backend == nvenc && n != "" {
		args = append(args, "-gpu", n)
	}
	args = append(args, "-f", "null", "-")
	_, err := output(ctx, tools.FFmpeg, args...)
	return err == nil
}

// tryDecode asks for frames left on the device and takes them off it, which
// fails if ffmpeg decoded them in software instead.
func tryDecode(ctx context.Context, tools Tools, a accelerator, device, file string) bool {
	args := append([]string{"-hide_banner", "-nostdin", "-loglevel", "error"}, a.setup(device)...)
	args = append(args, a.decode(device, true)...)
	args = append(args, "-i", file, "-vf", "hwdownload,format=nv12", "-f", "null", "-")
	_, err := output(ctx, tools.FFmpeg, args...)
	return err == nil
}
