package worker

import (
	"fmt"
	"strings"
	"testing"
	"time"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func TestParseDetections(t *testing.T) {
	log := `[silencedetect @ 0x1] silence_start: -0.01
[blackdetect @ 0x2] black_start:2 black_end:4.5 black_duration:2.5
[silencedetect @ 0x1] silence_end: 3 | silence_duration: 3.01
[silencedetect @ 0x1] silence_start: 9`
	black, silent := parseDetections([]byte(log), 100*time.Second, 120*time.Second)
	if got := fmt.Sprint(black, silent); got != "[{102000000000 104500000000}] [{100000000000 103000000000} {109000000000 120000000000}]" {
		t.Errorf("parsed: %s", got)
	}
}

func TestDetectCredits(t *testing.T) {
	const duration = 1000 * time.Second
	s := func(a, b int) interval {
		return interval{time.Duration(a) * time.Second, time.Duration(b) * time.Second}
	}
	describe := func(markers []*fractalv1.Marker) string {
		var out []string
		for _, m := range markers {
			out = append(out, fmt.Sprintf("%s %v-%v %.2f", m.Type, m.StartTime.AsDuration(), m.EndTime.AsDuration(), m.Confidence))
		}
		return strings.Join(out, "; ")
	}
	for _, c := range []struct {
		name          string
		black, silent []interval
		episode       bool
		want          string
	}{
		{"nothing", nil, nil, false, ""},
		{"a fade", []interval{s(900, 902)}, nil, false, ""},
		{"to the end", []interval{s(880, 999)}, nil, false, "CREDITS 14m40s-16m40s 0.95"},
		{"after quiet, across a logo", []interval{s(940, 960), s(963, 1000)}, []interval{s(939, 941)}, false, "CREDITS 15m40s-16m40s 1.00"},
		{"with a scene after", []interval{s(800, 860)}, nil, false, "CREDITS 13m20s-14m20s 0.70"},
		{"then a preview", []interval{s(900, 960)}, nil, true, "CREDITS 15m0s-16m0s 0.70; PREVIEW 16m0s-16m40s 0.70"},
		{"over the picture", []interval{s(900, 901)}, []interval{s(899, 902)}, false, "CREDITS 15m1s-16m40s 0.50"},
	} {
		if got := describe(detectCredits(c.black, c.silent, duration, c.episode)); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
