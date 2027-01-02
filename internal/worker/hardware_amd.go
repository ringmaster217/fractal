package worker

// AMD adapters on Windows. AMF encodes on the adapter that Direct3D 11 gives
// it, and a machine may have two: a Radeon card and the integrated graphics of
// its processor, which do not encode the same codecs. Left to itself ffmpeg uses
// the default adapter, which is not the same one for every session, so each AMD
// adapter is named: by its number as DXGI counts it, which is also the number
// of ffmpeg's "-init_hw_device d3d11va=dx:N". The Accelerator's device is
// "amd:N" to tell it from the CUDA device of that number.

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// amdPrefix starts the device of an AMD adapter: "amd:1".
const amdPrefix = "amd:"

// amdVendor is the PCI vendor of AMD's GPUs.
const amdVendor = 0x1002

// maxAdapters bounds the search for adapters.
const maxAdapters = 16

// direct3D is whether there are Direct3D adapters to ask about; tests replace it.
var direct3D = runtime.GOOS == "windows"

// amdAdapter is the number of the adapter a device names, if it names one.
func amdAdapter(device string) (string, bool) {
	n, ok := strings.CutPrefix(device, amdPrefix)
	if !ok {
		return "", false
	}
	if _, err := strconv.ParseUint(n, 10, 8); err != nil {
		return "", false
	}
	return n, true
}

// adapter is a Direct3D adapter.
type adapter struct {
	index  int
	vendor int
	name   string
}

// device is the adapter's name for the Accelerator and --gpu-devices.
func (a adapter) device() string { return amdPrefix + strconv.Itoa(a.index) }

// usingDevice matches what ffmpeg says of the adapter it opened, as
// "Using device 1002:7550 (AMD Radeon RX 9070 XT)."
var usingDevice = regexp.MustCompile(`(?m)Using device ([0-9A-Fa-f]{4}):[0-9A-Fa-f]{4} \((.*)\)\.?\r?$`)

// parseAdapter reads the number of the vendor and the name of adapter index
// from the log of an ffmpeg that opened it.
func parseAdapter(index int, log string) (adapter, bool) {
	m := usingDevice.FindStringSubmatch(log)
	if m == nil {
		return adapter{}, false
	}
	vendor, err := strconv.ParseInt(m[1], 16, 32)
	if err != nil {
		return adapter{}, false
	}
	return adapter{index: index, vendor: int(vendor), name: strings.TrimSpace(m[2])}, true
}

// listAdapters finds the Direct3D adapters by opening each in turn with run
// (ffmpeg's arguments to its log) until one will not open.
func listAdapters(ctx context.Context, run func(ctx context.Context, args ...string) (string, error)) []adapter {
	var out []adapter
	for i := range maxAdapters {
		log, err := run(ctx, "-hide_banner", "-nostdin", "-loglevel", "verbose",
			"-init_hw_device", "d3d11va=dx:"+strconv.Itoa(i),
			"-f", "lavfi", "-i", "color=black:s=64x64:r=25:d=0.04", "-frames:v", "1", "-f", "null", "-")
		if err != nil || ctx.Err() != nil {
			break
		}
		a, ok := parseAdapter(i, log)
		if !ok {
			a = adapter{index: i, name: "unknown"}
		}
		out = append(out, a)
	}
	return out
}

// outputAll runs a program and returns what it wrote to both its outputs,
// which is where ffmpeg logs.
func outputAll(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, program, args...).CombinedOutput() //nolint:gosec // The worker's own tools.
	return string(out), err
}

// chooseAdapters are the AMD adapters to use, in order: those the configuration
// names as amd:N, in its order, or without any of those, every one. named says
// that the configuration chose them, which is also their order.
func chooseAdapters(all []adapter, configured string) (chosen []adapter, named bool) {
	for _, d := range deviceList(configured) {
		n, ok := amdAdapter(d)
		if !ok {
			continue
		}
		named = true
		index, _ := strconv.Atoi(n)
		if i := slices.IndexFunc(all, func(a adapter) bool { return a.index == index && a.vendor == amdVendor }); i >= 0 {
			chosen = append(chosen, all[i])
		}
	}
	if named {
		return chosen, true
	}
	for _, a := range all {
		if a.vendor == amdVendor {
			chosen = append(chosen, a)
		}
	}
	return chosen, false
}

// byCodecs puts the accelerators that encode more codecs first, those that
// encode alike as they were: a discrete card before integrated graphics.
func byCodecs(found []*fractalv1.Accelerator) {
	slices.SortStableFunc(found, func(a, b *fractalv1.Accelerator) int {
		return cmp.Compare(len(b.EncodeCodecs), len(a.EncodeCodecs))
	})
}

// logAdapters tells what was found of each adapter, so that what a service sees
// can be read from its log. found is by the adapter's number.
func logAdapters(log *slog.Logger, all, chosen []adapter, found map[int]*fractalv1.Accelerator) {
	for _, a := range all {
		vendor := fmt.Sprintf("%04x", a.vendor)
		switch f := found[a.index]; {
		case a.vendor != amdVendor:
			log.Info("graphics adapter is not AMD's, so AMF does not use it", "adapter", a.index, "name", a.name, "vendor", vendor)
		case !slices.ContainsFunc(chosen, func(c adapter) bool { return c.index == a.index }):
			log.Info("AMD adapter is not among those chosen with --gpu-devices", "adapter", a.index, "name", a.name)
		case f == nil:
			log.Warn("AMD adapter cannot encode with AMF", "adapter", a.index, "name", a.name, "vendor", vendor)
		default:
			log.Info("AMD adapter found", "adapter", a.index, "name", a.name, "encodes", f.EncodeCodecs)
		}
	}
}
