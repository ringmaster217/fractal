package delivery

// As much of ISO BMFF as a manifest needs: the codec of an initialization
// segment, and where the segments of a single file are.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"strings"
)

var errBadMP4 = errors.New("delivery: not an MP4 file that can be read")

type box struct {
	kind       string
	start, end int64 // of the whole box
	body       int64 // where its contents start
}

// readBox reads the header of the box at off, which must end by limit.
func readBox(r io.ReaderAt, off, limit int64) (box, error) {
	var h [16]byte
	if limit-off < 8 {
		return box{}, errBadMP4
	}
	if _, err := r.ReadAt(h[:8], off); err != nil {
		return box{}, err
	}
	b := box{kind: string(h[4:8]), start: off, body: off + 8}
	size := int64(binary.BigEndian.Uint32(h[:4]))
	switch size {
	case 0:
		size = limit - off
	case 1:
		if limit-off < 16 {
			return box{}, errBadMP4
		}
		if _, err := r.ReadAt(h[8:], off+8); err != nil {
			return box{}, err
		}
		size, b.body = int64(binary.BigEndian.Uint64(h[8:])), off+16 //nolint:gosec // Checked below.
	}
	b.end = off + size
	if size < b.body-off || size > limit-off {
		return box{}, errBadMP4
	}
	return b, nil
}

// find returns the first box of a kind among those from off to limit.
func find(r io.ReaderAt, off, limit int64, kind string) (box, bool, error) {
	for off < limit {
		b, err := readBox(r, off, limit)
		if err != nil || b.kind == kind {
			return b, err == nil, err
		}
		off = b.end
	}
	return box{}, false, nil
}

// maxPayload is the most of a configuration box that is read.
const maxPayload = 4096

func payload(r io.ReaderAt, b box) ([]byte, error) {
	p := make([]byte, min(b.end-b.body, maxPayload))
	_, err := r.ReadAt(p, b.body)
	return p, err
}

// trackCodec is what a track is encoded with.
type trackCodec struct {
	// name is the RFC 6381 string.
	name string
	// For Dolby Vision over a base layer other players understand: its own
	// string, and the compatibility of the layer.
	dolby         string
	compatibility int
}

// codecOf reads the codec of the first track of a file of size bytes.
func codecOf(r io.ReaderAt, size int64) (trackCodec, error) {
	at := box{body: 0, end: size}
	for _, kind := range []string{"moov", "trak", "mdia", "minf", "stbl", "stsd"} {
		b, ok, err := find(r, at.body, at.end, kind)
		if err != nil {
			return trackCodec{}, err
		}
		if !ok {
			return trackCodec{}, errBadMP4
		}
		at = b
	}
	// After the version and the count of entries.
	entry, err := readBox(r, at.body+8, at.end)
	if err != nil {
		return trackCodec{}, err
	}
	// The fixed fields of a visual and of an audio sample entry.
	const visual, audio = 78, 28
	child := func(fixed int64, kind string) ([]byte, error) {
		b, ok, err := find(r, entry.body+fixed, entry.end, kind)
		if err != nil || !ok {
			return nil, errors.Join(errBadMP4, err)
		}
		return payload(r, b)
	}
	switch entry.kind {
	case "avc1", "avc3":
		p, err := child(visual, "avcC")
		if err != nil || len(p) < 4 {
			return trackCodec{}, errors.Join(errBadMP4, err)
		}
		return trackCodec{name: fmt.Sprintf("%s.%02x%02x%02x", entry.kind, p[1], p[2], p[3])}, nil
	case "hvc1", "hev1", "dvh1", "dvhe":
		return hevc(r, entry, visual)
	case "av01":
		p, err := child(visual, "av1C")
		if err != nil || len(p) < 4 {
			return trackCodec{}, errors.Join(errBadMP4, err)
		}
		profile, level, tier, depth := p[1]>>5, p[1]&0x1f, "M", 8
		if p[2]&0x80 != 0 {
			tier = "H"
		}
		if p[2]&0x40 != 0 {
			depth = 10
			if profile == 2 && p[2]&0x20 != 0 {
				depth = 12
			}
		}
		return trackCodec{name: fmt.Sprintf("av01.%d.%02d%s.%02d", profile, level, tier, depth)}, nil
	case "mp4a":
		p, err := child(audio, "esds")
		if err != nil {
			return trackCodec{}, err
		}
		return aac(p)
	case "Opus":
		return trackCodec{name: "opus"}, nil
	}
	return trackCodec{}, fmt.Errorf("%w: a track of %q", errBadMP4, entry.kind)
}

// hevc is the string of ISO/IEC 14496-15 annex E, with what Dolby Vision adds.
func hevc(r io.ReaderAt, entry box, fixed int64) (trackCodec, error) {
	var config, dolby []byte
	for off := entry.body + fixed; off < entry.end; {
		b, err := readBox(r, off, entry.end)
		if err != nil {
			return trackCodec{}, err
		}
		switch b.kind {
		case "hvcC":
			config, err = payload(r, b)
		case "dvcC", "dvvC":
			dolby, err = payload(r, b)
		}
		if err != nil {
			return trackCodec{}, err
		}
		off = b.end
	}
	if len(config) < 13 {
		return trackCodec{}, errBadMP4
	}
	tier := "L"
	if config[1]&0x20 != 0 {
		tier = "H"
	}
	name := fmt.Sprintf("%s.%s%d.%X.%s%d", entry.kind, []string{"", "A", "B", "C"}[config[1]>>6], config[1]&0x1f,
		bits.Reverse32(binary.BigEndian.Uint32(config[2:6])), tier, config[12])
	constraints := config[6:12]
	for len(constraints) > 0 && constraints[len(constraints)-1] == 0 {
		constraints = constraints[:len(constraints)-1]
	}
	for _, c := range constraints {
		name += fmt.Sprintf(".%X", c)
	}
	out := trackCodec{name: name}
	if len(dolby) >= 5 {
		profile, level := dolby[2]>>1, (dolby[2]&1)<<5|dolby[3]>>3
		out.compatibility = int(dolby[4] >> 4)
		out.dolby = fmt.Sprintf("dvh1.%02d.%02d", profile, level)
		if out.compatibility == 0 {
			// Nothing but a Dolby Vision decoder can show it.
			out.name, out.dolby = out.dolby, ""
			if strings.HasPrefix(entry.kind, "hev") || entry.kind == "dvhe" {
				out.name = "dvhe" + out.name[4:]
			}
		}
	}
	return out, nil
}

// descriptor returns the contents of the MPEG-4 descriptor of a tag among p.
func descriptor(p []byte, tag byte) ([]byte, bool) {
	for len(p) >= 2 {
		t, n, i := p[0], 0, 1
		for ; i < len(p) && i <= 4; i++ {
			n = n<<7 | int(p[i]&0x7f)
			if p[i]&0x80 == 0 {
				break
			}
		}
		i++
		if i > len(p) {
			break
		}
		body := p[i:min(i+n, len(p))]
		if t == tag {
			return body, true
		}
		p = p[i+len(body):]
	}
	return nil, false
}

// aac reads the object types out of an esds box.
func aac(p []byte) (trackCodec, error) {
	if len(p) < 4 {
		return trackCodec{}, errBadMP4
	}
	es, ok := descriptor(p[4:], 3)
	if !ok || len(es) < 3 {
		return trackCodec{}, errBadMP4
	}
	// After the ID, the flags and what they say follows.
	flags, rest := es[2], es[3:]
	if flags&0x80 != 0 && len(rest) >= 2 {
		rest = rest[2:]
	}
	if flags&0x40 != 0 && len(rest) >= 1 {
		rest = rest[min(1+int(rest[0]), len(rest)):]
	}
	if flags&0x20 != 0 && len(rest) >= 2 {
		rest = rest[2:]
	}
	config, ok := descriptor(rest, 4)
	if !ok || len(config) < 13 {
		return trackCodec{}, errBadMP4
	}
	name := fmt.Sprintf("mp4a.%02x", config[0])
	if specific, ok := descriptor(config[13:], 5); ok && len(specific) >= 2 {
		object := int(specific[0] >> 3)
		if object == 31 {
			object = 32 + int(specific[0]&7)<<3 | int(specific[1]>>5)
		}
		name += fmt.Sprintf(".%d", object)
	}
	return trackCodec{name: name}, nil
}

// byteRange is the first and last byte of a part of a file.
type byteRange struct{ first, last int64 }

// ranges finds the initialization segment and the media segments of a single
// file: the first ends with moov, each of the others with its mdat.
func ranges(r io.ReaderAt, size int64) (init byteRange, segments []byteRange, err error) {
	start := int64(0)
	for off := int64(0); off < size; {
		b, err := readBox(r, off, size)
		if err != nil {
			return init, nil, err
		}
		switch b.kind {
		case "moov":
			init, start = byteRange{0, b.end - 1}, b.end
		case "mdat":
			segments, start = append(segments, byteRange{start, b.end - 1}), b.end
		}
		off = b.end
	}
	if init.last == 0 {
		return init, nil, errBadMP4
	}
	return init, segments, nil
}
