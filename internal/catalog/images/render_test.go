package images

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func pngOf(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPrepare(t *testing.T) {
	p, err := prepare(pngOf(t, 40, 60, color.NRGBA{R: 255, A: 255}), true, 0)
	if err != nil || p.format != "jpg" || p.width != 40 || p.height != 60 || p.color[:3] != "#fe" && p.color[:3] != "#ff" {
		t.Errorf("opaque: %+v %v", p.format+p.color, err)
	}
	// 4x3 components give a 28-character hash; a flat red has a known average.
	if len(p.blurhash) != 28 || p.blurhash[0] != 'L' {
		t.Errorf("blurhash %q", p.blurhash)
	}
	p, err = prepare(pngOf(t, 40, 20, color.NRGBA{G: 255, A: 10}), true, 10)
	if err != nil || p.format != "png" || p.width != 10 || p.height != 5 {
		t.Errorf("transparent, shrunk: %dx%d %s %v", p.width, p.height, p.format, err)
	}
	if _, err := prepare([]byte("not a picture"), true, 0); err == nil {
		t.Error("junk was accepted")
	}
	if _, err := prepare(pngOf(t, 1, 1, color.White)[:20], true, 0); err == nil {
		t.Error("a truncated file was accepted")
	}
}
