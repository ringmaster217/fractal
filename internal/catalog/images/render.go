package images

// Decoding, re-encoding, resizing and describing pictures.

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif" // accepted in uploads
	"image/jpeg"
	"image/png"
	"math"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // accepted in uploads
)

const (
	// maxPixels bounds what is decoded, which a small file can make huge.
	maxPixels = 40 << 20
	quality   = 90
)

// picture is an image ready to be stored.
type picture struct {
	data          []byte
	format        string // "jpg" or "png"
	width, height int
	blurhash      string
	color         string
}

func decode(data []byte) (image.Image, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("not an image that can be read: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPixels/cfg.Height {
		return nil, "", fmt.Errorf("the image is larger than %d megapixels", maxPixels>>20)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("not an image that can be read: %w", err)
	}
	return img, format, nil
}

func opaque(img image.Image) bool {
	o, ok := img.(interface{ Opaque() bool })
	return ok && o.Opaque()
}

// format is how a picture is stored: JPEG, or PNG where transparency matters.
func formatOf(img image.Image) string {
	if opaque(img) {
		return "jpg"
	}
	return "png"
}

func encode(img image.Image, format string) ([]byte, error) {
	var out bytes.Buffer
	var err error
	if format == "jpg" {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: quality})
	} else {
		err = png.Encode(&out, img)
	}
	return out.Bytes(), err
}

func scale(img image.Image, width int) image.Image {
	b := img.Bounds()
	height := max(1, int(math.Round(float64(b.Dy())*float64(width)/float64(b.Dx()))))
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	draw.CatmullRom.Scale(out, out.Bounds(), img, b, draw.Src, nil)
	return out
}

// prepare reads a downloaded or uploaded file. A downloaded JPEG or PNG is
// kept as it is; an upload is always encoded anew, which drops whatever else
// the file carried.
func prepare(data []byte, reencode bool, maxWidth int) (picture, error) {
	img, format, err := decode(data)
	if err != nil {
		return picture{}, err
	}
	b := img.Bounds()
	if maxWidth > 0 && b.Dx() > maxWidth {
		img, reencode = scale(img, maxWidth), true
		b = img.Bounds()
	}
	p := picture{data: data, width: b.Dx(), height: b.Dy()}
	switch {
	case !reencode && format == "jpeg":
		p.format = "jpg"
	case !reencode && format == "png":
		p.format = "png"
	default:
		p.format = formatOf(img)
		if p.data, err = encode(img, p.format); err != nil {
			return picture{}, err
		}
	}
	small := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	draw.ApproxBiLinear.Scale(small, small.Bounds(), img, b, draw.Src, nil)
	p.blurhash, p.color = blurhash(small, 4, 3), dominant(small)
	return p, nil
}

// dominant is the most common colour of an image, roughly, as "#rrggbb".
func dominant(img *image.NRGBA) string {
	type bucket struct{ n, r, g, b int }
	buckets := map[int]*bucket{}
	var best *bucket
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			c := img.NRGBAAt(x, y)
			if c.A < 128 {
				continue
			}
			key := int(c.R>>5)<<6 | int(c.G>>5)<<3 | int(c.B>>5)
			k := buckets[key]
			if k == nil {
				k = &bucket{}
				buckets[key] = k
			}
			k.n, k.r, k.g, k.b = k.n+1, k.r+int(c.R), k.g+int(c.G), k.b+int(c.B)
			if best == nil || k.n > best.n {
				best = k
			}
		}
	}
	if best == nil {
		return "#000000"
	}
	return fmt.Sprintf("#%02x%02x%02x", best.r/best.n, best.g/best.n, best.b/best.n)
}

// Blurhash (https://blurha.sh): a few cosine components of the image, in
// base 83.

const base83 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"

func encode83(value, length int) string {
	out := make([]byte, length)
	for i := length - 1; i >= 0; i-- {
		out[i] = base83[value%83]
		value /= 83
	}
	return string(out)
}

func linear(v uint8) float64 {
	f := float64(v) / 255
	if f <= 0.04045 {
		return f / 12.92
	}
	return math.Pow((f+0.055)/1.055, 2.4)
}

func srgb(f float64) int {
	f = max(0, min(1, f))
	if f <= 0.0031308 {
		return int(f*12.92*255 + 0.5)
	}
	return int((1.055*math.Pow(f, 1/2.4)-0.055)*255 + 0.5)
}

func signPow(v, p float64) float64 { return math.Copysign(math.Pow(math.Abs(v), p), v) }

func blurhash(img *image.NRGBA, nx, ny int) string {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	factors := make([][3]float64, 0, nx*ny)
	for j := range ny {
		for i := range nx {
			var sum [3]float64
			for y := range h {
				for x := range w {
					basis := math.Cos(math.Pi*float64(i)*float64(x)/float64(w)) * math.Cos(math.Pi*float64(j)*float64(y)/float64(h))
					c := img.NRGBAAt(x, y)
					sum[0] += basis * linear(c.R)
					sum[1] += basis * linear(c.G)
					sum[2] += basis * linear(c.B)
				}
			}
			norm := 2.0
			if i == 0 && j == 0 {
				norm = 1
			}
			for k := range sum {
				sum[k] *= norm / float64(w*h)
			}
			factors = append(factors, sum)
		}
	}
	var out strings.Builder
	out.WriteString(encode83((nx-1)+(ny-1)*9, 1))
	dc, ac := factors[0], factors[1:]
	largest := 0.0
	for _, f := range ac {
		for _, v := range f {
			largest = max(largest, math.Abs(v))
		}
	}
	quantised := max(0, min(82, int(math.Floor(largest*166-0.5))))
	ceiling := float64(quantised+1) / 166
	out.WriteString(encode83(quantised, 1))
	out.WriteString(encode83(srgb(dc[0])<<16+srgb(dc[1])<<8+srgb(dc[2]), 4))
	for _, f := range ac {
		value := 0
		for _, v := range f {
			value = value*19 + max(0, min(18, int(math.Floor(signPow(v/ceiling, 0.5)*9+9.5))))
		}
		out.WriteString(encode83(value, 2))
	}
	return out.String()
}
