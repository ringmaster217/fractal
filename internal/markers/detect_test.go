package markers

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

func noise(seed uint64, n int) []uint32 {
	r := rand.New(rand.NewPCG(seed, 11))
	out := make([]uint32, n)
	for i := range out {
		out[i] = r.Uint32()
	}
	return out
}

// flip changes a few bits of each item, as encoding does.
func flip(seed uint64, items []uint32) []uint32 {
	r := rand.New(rand.NewPCG(seed, 12))
	out := slices.Clone(items)
	for i := range out {
		if r.IntN(2) == 0 {
			out[i] ^= 1 << r.IntN(32)
		}
	}
	return out
}

func TestCorrelate(t *testing.T) {
	spec := &fractalv1.MarkerDetectionSpec{
		MinIntroDuration: durationpb.New(10 * time.Second), MaxIntroDuration: durationpb.New(300 * time.Second),
	}
	sting, theme := noise(1, 60), noise(2, 400)
	// "Previously on", a recap of its own, the theme and the episode.
	episode := func(seed uint64, recap int) []uint32 {
		return slices.Concat(flip(seed, sting), noise(seed, recap), flip(seed+1, theme), noise(seed+2, 900))
	}
	seconds := func(item int) float64 { return (time.Duration(item) * step).Seconds() }
	describe := func(c []candidate) string {
		if len(c) == 0 {
			return ""
		}
		return fmt.Sprintf("%.0f-%.0f", c[0].start.Seconds(), c[0].end.Seconds())
	}
	others := []print{{head: episode(10, 300)}, {head: episode(20, 500)}, {head: noise(99, 2000)}}
	intro, recap := correlate(episode(30, 200), others, spec)
	wantIntro := fmt.Sprintf("%.0f-%.0f", seconds(260)+0.5, seconds(659)+1.4)
	wantRecap := fmt.Sprintf("0-%.0f", seconds(260)+0.5)
	if describe(intro) != wantIntro || describe(recap) != wantRecap {
		t.Errorf("intro %s recap %s, want %s and %s", describe(intro), describe(recap), wantIntro, wantRecap)
	}
	// Silence and a hum are shared by everything and say nothing.
	quiet := make([]uint32, 1000)
	if intro, _ := correlate(quiet, []print{{head: quiet}}, spec); intro != nil {
		t.Errorf("silence: %v", intro)
	}
	if intro, _ := correlate(noise(5, 1000), []print{{head: noise(6, 1000)}}, spec); intro != nil {
		t.Errorf("unrelated: %v", intro)
	}
	if intro, _ := correlate(episode(30, 200), nil, spec); intro != nil {
		t.Errorf("alone: %v", intro)
	}
}

func TestFromChapters(t *testing.T) {
	chapter := func(title string, start, end int) *fractalv1.Chapter {
		return &fractalv1.Chapter{
			Title: title, StartTime: durationpb.New(time.Duration(start) * time.Second), EndTime: durationpb.New(time.Duration(end) * time.Second),
		}
	}
	got := fromChapters(&fractalv1.MediaSource{
		Duration: durationpb.New(1400 * time.Second),
		Chapters: []*fractalv1.Chapter{
			chapter("Previously on Lost", 0, 40), chapter("OP", 40, 130), chapter("The Introduction of Bob", 130, 600),
			chapter("introduction", 130, 900), chapter(" End   Credits ", 1300, 1390), chapter("Next Time", 1390, 1500),
		},
	}, &fractalv1.MarkerSettings{MaxIntroDuration: durationpb.New(300 * time.Second)})
	var out []string
	for _, kind := range chapterTypes {
		for _, c := range got[kind] {
			out = append(out, fmt.Sprintf("%s %v-%v", kind, c.start.Seconds(), c.end.Seconds()))
		}
	}
	if want := "[INTRO 40-130 RECAP 0-40 CREDITS 1300-1390 PREVIEW 1390-1400]"; fmt.Sprint(out) != want {
		t.Errorf("chapters: %v, want %s", out, want)
	}
}
