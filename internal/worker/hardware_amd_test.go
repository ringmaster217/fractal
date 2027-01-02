package worker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/media"
)

func TestParseAdapter(t *testing.T) {
	for name, c := range map[string]struct {
		log  string
		want adapter
		ok   bool
	}{
		"discrete": {
			"[AVHWDeviceContext @ 000001f0a5d4c0c0] Using device 1002:7550 (AMD Radeon RX 9070 XT).\n",
			adapter{index: 3, vendor: amdVendor, name: "AMD Radeon RX 9070 XT"}, true,
		},
		"brackets in the name, Windows line ends, among other lines": {
			"ffmpeg version 9.1\r\n[AVHWDeviceContext @ 0x1] Using device 1002:13c0 (AMD Radeon(TM) Graphics).\r\nInput #0, lavfi\r\n",
			adapter{index: 3, vendor: amdVendor, name: "AMD Radeon(TM) Graphics"}, true,
		},
		"another make, capital letters": {
			"Using device 10DE:2684 (NVIDIA GeForce RTX 4090)\n",
			adapter{index: 3, vendor: 0x10de, name: "NVIDIA GeForce RTX 4090"}, true,
		},
		"no line":      {"Input #0, lavfi, from 'color=black'\n", adapter{}, false},
		"not a vendor": {"Using device zzzz:7550 (x).\n", adapter{}, false},
	} {
		got, ok := parseAdapter(3, c.log)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: %+v %v, want %+v %v", name, got, ok, c.want, c.ok)
		}
	}
}

func TestListAdapters(t *testing.T) {
	logs := []string{
		"Using device 1002:7550 (AMD Radeon RX 9070 XT).",
		"Using device 1002:13c0 (AMD Radeon(TM) Graphics).",
		"Opened, but says nothing of itself",
	}
	var asked [][]string
	run := func(_ context.Context, args ...string) (string, error) {
		asked = append(asked, args)
		i := slices.Index(args, "-init_hw_device")
		n, err := strconv.Atoi(strings.TrimPrefix(args[i+1], "d3d11va=dx:"))
		if err != nil || n >= len(logs) {
			return "Failed to create Direct3D device", errors.New("exit status 1")
		}
		return logs[n], nil
	}
	got := listAdapters(t.Context(), run)
	want := []adapter{
		{0, amdVendor, "AMD Radeon RX 9070 XT"}, {1, amdVendor, "AMD Radeon(TM) Graphics"}, {2, 0, "unknown"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	// The next after the last is the one that failed.
	if len(asked) != 4 || !slices.Contains(asked[0], "verbose") || !slices.Contains(asked[3], "d3d11va=dx:3") {
		t.Errorf("asked %v", asked)
	}
	none := listAdapters(t.Context(), func(context.Context, ...string) (string, error) { return "", errors.New("no d3d11va") })
	if len(none) != 0 {
		t.Errorf("without Direct3D: %v", none)
	}
	// It stops somewhere for an ffmpeg that opens any number.
	every := listAdapters(t.Context(), func(context.Context, ...string) (string, error) { return logs[0], nil })
	if len(every) != maxAdapters {
		t.Errorf("unbounded: %d", len(every))
	}
}

func TestChooseAdapters(t *testing.T) {
	all := []adapter{
		{0, 0x8086, "Intel UHD"}, {1, amdVendor, "Radeon RX"}, {2, amdVendor, "Radeon Graphics"}, {3, 0x10de, "GeForce"},
	}
	for _, c := range []struct {
		configured string
		want       []int
		named      bool
	}{
		{"", []int{1, 2}, false},
		{"0,1,/dev/dri/renderD128", []int{1, 2}, false}, // NVIDIA's number and a render node
		{"amd:2,amd:1", []int{2, 1}, true},
		{"amd:2", []int{2}, true},
		{"1,amd:2,0", []int{2}, true},
		{" amd:2 , amd:2 ,amd:1", []int{2, 1}, true},
		{"amd:0", nil, true}, // not an AMD adapter
		{"amd:3", nil, true},
		{"amd:7", nil, true}, // not there
	} {
		chosen, named := chooseAdapters(all, c.configured)
		var got []int
		for _, a := range chosen {
			got = append(got, a.index)
		}
		if !slices.Equal(got, c.want) || named != c.named {
			t.Errorf("%q: %v %v, want %v %v", c.configured, got, named, c.want, c.named)
		}
	}
}

func TestAMDAdapterDevice(t *testing.T) {
	for device, want := range map[string]string{"amd:0": "0", "amd:12": "12", "": "", "0": "", "amd:": "", "amd:x": "", "/dev/amd:1": "", "AMD:1": ""} {
		if got, ok := amdAdapter(device); got != want || ok != (want != "") {
			t.Errorf("%q: %q %v", device, got, ok)
		}
	}
	if got := (adapter{index: 2}).device(); got != "amd:2" {
		t.Errorf("device %q", got)
	}
	// A device of AMD's is not one of CUDA's, and a number is not AMD's.
	if cudaDevice("amd:0") != "" || cudaDevice("0") != "0" {
		t.Error("cudaDevice")
	}
	if deviceID(nvenc, "0") == deviceID(amf, "amd:0") {
		t.Error("CUDA device 0 and AMD adapter 0 are one device")
	}
	// The numbers are read by the backends they belong to.
	for _, b := range []backend{nvenc, vaapi, qsv} {
		if got := devices(b, "amd:1"); b == nvenc && !slices.Equal(got, []string{""}) {
			t.Errorf("%v takes %v of amd:1", b, got)
		}
	}
}

func amdJob(codec fractalv1.VideoEncodeSpec_Codec, tenBit bool, crf *int32, have ...*fractalv1.Accelerator) (*Job, *fractalv1.ProfileSpec) {
	job, spec := hwJob(&hwSettings{Mode: required, HardwareDecode: true, HardwareEncode: true}, codec, "", have...)
	spec.Video.Crf = crf
	if tenBit {
		spec.Video.PixelFormat = "yuv420p10le"
	}
	return job, spec
}

// Each adapter is opened by its number, for the decoding and the encoding.
func TestAMDAdapterCommands(t *testing.T) {
	picture := &media.Picture{Width: 1920, Height: 1080, SampleAspect: 1, FrameRate: 24}
	const open = "-init_hw_device d3d11va=dx:1 -filter_hw_device dx "
	for _, c := range []struct {
		name   string
		codec  fractalv1.VideoEncodeSpec_Codec
		tenBit bool
		source string
		want   []string
	}{
		{"8 bits", fractalv1.VideoEncodeSpec_H264, false, "h264", []string{
			open + "-hwaccel d3d11va -hwaccel_device 1 -i IN -vf ", ",format=nv12,hwupload -c:v h264_amf",
		}},
		{"10 bits", fractalv1.VideoEncodeSpec_HEVC, true, "hevc", []string{
			open + "-hwaccel d3d11va -hwaccel_device 1 -i IN", ",format=p010le,hwupload -c:v hevc_amf", "-profile:v main10",
		}},
		{"a source it cannot decode", fractalv1.VideoEncodeSpec_HEVC, false, "mpeg4", []string{
			open + "-i IN -vf ", ",format=nv12,hwupload -c:v hevc_amf",
		}},
	} {
		a := at(amf, "amd:1", "h264", "hevc", "av1")
		job, spec := amdJob(c.codec, c.tenBit, nil, a)
		got := described(t, job, spec, c.source, picture, false)
		if len(got) == 0 {
			t.Fatalf("%s: nothing", c.name)
		}
		// The best first, then the same without decoding on the device.
		for _, want := range c.want {
			if !strings.Contains(command(got[0]), want) {
				t.Errorf("%s: %s\nhas no %q", c.name, command(got[0]), want)
			}
		}
		for _, p := range got {
			if strings.Contains(command(p), "-hwaccel auto") || !strings.Contains(command(p), "hwupload") {
				t.Errorf("%s: %s", c.name, command(p))
			}
		}
	}

	// Decoding alone, with the encoding left to software, needs no other setup.
	job, spec := hwJob(&hwSettings{Mode: required, HardwareDecode: true}, fractalv1.VideoEncodeSpec_H264, "", at(amf, "amd:1", "h264"))
	got := described(t, job, spec, "h264", picture, false)
	if len(got) == 0 || !strings.HasPrefix(command(got[0]), "-hwaccel d3d11va -hwaccel_device 1 -i IN") {
		t.Errorf("decode only: %v", names(got))
	}

	// An adapter that is not named is the default one, as before.
	job, spec = amdJob(fractalv1.VideoEncodeSpec_H264, false, nil, at(amf, "", "h264"))
	if got := command(described(t, job, spec, "h264", picture, false)[0]); !strings.HasPrefix(got, "-hwaccel auto -i IN") ||
		strings.Contains(got, "hwupload") || strings.Contains(got, "d3d11va") {
		t.Errorf("default adapter: %s", got)
	}
}

// The encoder's own probe names the adapter too.
func TestAMDProbeArguments(t *testing.T) {
	a := backendOf(amf)
	if got := strings.Join(a.setup("amd:2"), " "); got != "-init_hw_device d3d11va=dx:2 -filter_hw_device dx" {
		t.Errorf("setup %q", got)
	}
	if a.setup("") != nil || a.setup("0") != nil {
		t.Error("setup without an adapter")
	}
	if !a.uploads("amd:0") || a.uploads("") || !backendOf(vaapi).uploads("") || backendOf(nvenc).uploads("0") {
		t.Error("uploads")
	}
	if got := a.upload("amd:0", true); !slices.Equal(got, []string{"format=p010le", "hwupload"}) {
		t.Errorf("upload %v", got)
	}
	if got := a.upload("", false); !slices.Equal(got, []string{"format=nv12"}) {
		t.Errorf("upload without an adapter %v", got)
	}
}

// What AV1 of AMF calls quality runs to 255, as VAAPI's does.
func TestAMDQuantizer(t *testing.T) {
	picture := &media.Picture{Width: 1920, Height: 1080, SampleAspect: 1, FrameRate: 24}
	for _, c := range []struct {
		codec fractalv1.VideoEncodeSpec_Codec
		crf   int32
		want  string
	}{
		{fractalv1.VideoEncodeSpec_AV1, 23, "-rc cqp -qp_i 92 -qp_p 92"},
		{fractalv1.VideoEncodeSpec_AV1, 0, "-rc cqp -qp_i 1 -qp_p 1"},
		{fractalv1.VideoEncodeSpec_AV1, 63, "-rc cqp -qp_i 252 -qp_p 252"},
		{fractalv1.VideoEncodeSpec_AV1, 100, "-rc cqp -qp_i 255 -qp_p 255"},
		{fractalv1.VideoEncodeSpec_H264, 23, "-rc cqp -qp_i 23 -qp_p 23"},
		{fractalv1.VideoEncodeSpec_HEVC, 28, "-rc cqp -qp_i 28 -qp_p 28"},
		{fractalv1.VideoEncodeSpec_HEVC, 0, "-rc cqp -qp_i 0 -qp_p 0"},
	} {
		for _, device := range []string{"", "amd:0"} {
			job, spec := amdJob(c.codec, false, &c.crf, at(amf, device, "h264", "hevc", "av1"))
			got := command(described(t, job, spec, "h264", picture, false)[0])
			if !strings.Contains(got, " "+c.want+" ") {
				t.Errorf("%v crf %d on %q: %s\nhas no %q", c.codec, c.crf, device, got, c.want)
			}
		}
	}
}

// A machine with NVIDIA and AMD GPUs: a number is NVIDIA's, amd:N is AMD's, and
// each is chosen and ordered by the list.
func TestAMDWithNVIDIA(t *testing.T) {
	picture := &media.Picture{Width: 1920, Height: 1080, SampleAspect: 1, FrameRate: 24}
	src := &fractalv1.VideoStream{Codec: "h264", DynamicRange: fractalv1.VideoStream_SDR}
	job, spec := hwJob(&hwSettings{Mode: required, HardwareDecode: true, HardwareEncode: true}, fractalv1.VideoEncodeSpec_H264, "",
		at(nvenc, "0", "h264"), at(amf, "amd:0", "h264"), at(amf, "amd:1", "h264"))
	for configured, want := range map[string][]string{
		"":                 {"0", "amd:0", "amd:1"},
		"0":                {"0", "amd:0", "amd:1"},
		"amd:1":            {"amd:1", "0", "amd:0"},
		"amd:1,0,amd:0":    {"amd:1", "0", "amd:0"},
		"amd:0,amd:1,0":    {"amd:0", "amd:1", "0"},
		"1,amd:1":          {"amd:1", "0", "amd:0"},
		"/dev/dri/x,amd:1": {"amd:1", "0", "amd:0"},
	} {
		job.Tools.Device = configured
		found, err := waysOf(job, spec, src, picture, "libx264", false)
		if err != nil {
			t.Fatal(err)
		}
		var got, ids []string
		for _, d := range found.devices {
			got, ids = append(got, d.device), append(ids, d.id)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", configured, got, want)
		}
		if sorted := slices.Compact(slices.Sorted(slices.Values(ids))); len(sorted) != len(want) {
			t.Errorf("%q: the devices share an identity: %v", configured, ids)
		}
	}
	// Their sessions are counted apart.
	e := &encoders{}
	onNVIDIA := &onDevice{id: deviceID(nvenc, "0"), session: nvenc, limit: 1}
	onAMD := &onDevice{id: deviceID(amf, "amd:0"), session: amf, limit: 1}
	first, release, _ := e.claim(t.Context(), []*onDevice{onNVIDIA, onAMD}, false)
	second, _, _ := e.claim(t.Context(), []*onDevice{onNVIDIA, onAMD}, false)
	if first != onNVIDIA || second != onAMD {
		t.Errorf("claimed %v then %v", first, second)
	}
	release()
}

// fakeFFmpeg stands in for an ffmpeg on a Windows machine with integrated AMD
// graphics (adapter 0), an NVIDIA card (1) and a Radeon card (2). Asked to open
// an adapter, it says which it is; asked to encode on one, it succeeds for the
// codecs that one has. Without an adapter named, it encodes H.264 only.
func fakeFFmpeg(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stands a shell script in for ffmpeg")
	}
	program := filepath.Join(t.TempDir(), "ffmpeg")
	script := `#!/bin/sh
dev= enc= prev=
for a; do
  case "$prev" in
    -init_hw_device) dev=${a#d3d11va=dx:};;
    -c:v) enc=$a;;
  esac
  prev=$a
done
case "$dev" in
  0) id='1002:13c0 (AMD Radeon(TM) Graphics)'; ok='h264_amf hevc_amf';;
  1) id='10de:2684 (NVIDIA GeForce RTX 4090)'; ok='';;
  2) id='1002:7550 (AMD Radeon RX 9070 XT)'; ok='h264_amf hevc_amf av1_amf';;
  '') ok='h264_amf';;
  *) echo 'Failed to get adapter' >&2; exit 1;;
esac
if [ -z "$enc" ]; then
  [ -n "$FAIL_ENUM" ] && exit 1
  echo "[AVHWDeviceContext @ 0x1] Using device $id." >&2
  exit 0
fi
case " $ok " in *" $enc "*) exit 0;; esac
exit 1
`
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil { //nolint:gosec // It is to be run.
		t.Fatal(err)
	}
	return program
}

func TestDetectAMDAdapters(t *testing.T) {
	program := fakeFFmpeg(t)
	defer func(was bool) { direct3D = was }(direct3D)
	defer func(was string) { renderNodes = was }(renderNodes)
	renderNodes = filepath.Join(t.TempDir(), "none*")
	present := []string{"h264_amf", "hevc_amf", "av1_amf"}
	type found struct {
		device, name string
		codecs       string
	}
	detect := func(configured string) ([]found, string) {
		var logged bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
		var out []found
		for _, a := range detectAccelerators(t.Context(), Tools{FFmpeg: program, Device: configured}, present, log) {
			if a.Backend != amf {
				t.Errorf("found %v", a)
			}
			out = append(out, found{a.Device, a.Name, strings.Join(a.EncodeCodecs, ",")})
		}
		return out, logged.String()
	}
	radeon := found{"amd:2", "AMD Radeon RX 9070 XT", "h264,hevc,av1"}
	integrated := found{"amd:0", "AMD Radeon(TM) Graphics", "h264,hevc"}

	direct3D = true
	got, log := detect("")
	if !slices.Equal(got, []found{radeon, integrated}) {
		t.Errorf("by default: %v", got)
	}
	for _, want := range []string{
		"adapter=0 name=\"AMD Radeon(TM) Graphics\" encodes=\"[h264 hevc]\"",
		"adapter=2 name=\"AMD Radeon RX 9070 XT\" encodes=\"[h264 hevc av1]\"",
		"adapter=1 name=\"NVIDIA GeForce RTX 4090\" vendor=10de",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("the log has no %s:\n%s", want, log)
		}
	}
	for configured, want := range map[string][]found{
		"amd:0,amd:2":   {integrated, radeon},
		"amd:0":         {integrated},
		"amd:1":         nil,
		"amd:9":         nil,
		"0,1,amd:2":     {radeon},
		"0,1":           {radeon, integrated},
		"/dev/dri/x,1":  {radeon, integrated},
		"amd:2,amd:0,0": {radeon, integrated},
	} {
		if got, _ := detect(configured); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", configured, got, want)
		}
	}
	if _, log := detect("amd:0"); !strings.Contains(log, "not among those chosen") {
		t.Errorf("the log of a choice:\n%s", log)
	}

	// With no adapter to be found, or none asked for, the default one is used.
	t.Setenv("FAIL_ENUM", "1")
	for _, d3d := range []bool{true, false} {
		direct3D = d3d
		if got, _ := detect(""); !slices.Equal(got, []found{{"", "AMF", "h264"}}) {
			t.Errorf("Direct3D %v, enumeration failing: %v", d3d, got)
		}
	}
}

func TestDetectAMDAdaptersElsewhere(t *testing.T) {
	program := fakeFFmpeg(t)
	defer func(was bool) { direct3D = was }(direct3D)
	direct3D = false
	got := detectAccelerators(t.Context(), Tools{FFmpeg: program, Device: "amd:2"}, []string{"h264_amf", "av1_amf"}, slog.New(slog.DiscardHandler))
	if len(got) != 1 || got[0].Device != "" || got[0].Name != "AMF" || !slices.Equal(got[0].EncodeCodecs, []string{"h264"}) {
		t.Errorf("got %v", got)
	}
}
