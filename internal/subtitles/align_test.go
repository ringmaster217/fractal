package subtitles

import (
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

var vocabulary = strings.Fields(`the a to and you of it is that in was for we on have with this be not are they but what
	from she him her there been one all would when which more if out so up said about into than them can only other new
	some could time these two may then do first any now such like our over man me even most made after also did many
	before must through back years where much your way well down should because each just those people mister how too
	little state good very make world still own see men work long get here between both life being under never day same
	another know while last might great old year off come since against go came right used take three himself few house
	use during without again place american around however home small found thought went say part once general high upon
	school every don't does got united left number course war until always away something fact water though less public
	put think almost hand enough far took head yet government system better set told nothing night end why called didn't
	eyes find going look asked later knew point next program city business give group toward young let room president`)

// film makes a transcript of so many sentences over a film, and the cues a
// subtitler would have written for it.
func film(seed uint64, sentences int) (*fractalv1.TranscriptContent, []Cue) {
	r := rand.New(rand.NewPCG(seed, 1))
	content := &fractalv1.TranscriptContent{LanguageCode: "en"}
	var cues []Cue
	at := 20 * time.Second
	for range sentences {
		n := 3 + r.IntN(9)
		segment := &fractalv1.TranscriptContent_Segment{StartTime: durationpb.New(at)}
		var text []string
		start := at
		for range n {
			w := vocabulary[r.IntN(len(vocabulary))]
			length := time.Duration(150+r.IntN(300)) * time.Millisecond
			segment.Words = append(segment.Words, &fractalv1.TranscriptContent_Word{
				Text: w, StartTime: durationpb.New(at), EndTime: durationpb.New(at + length),
			})
			text = append(text, w)
			at += length
		}
		segment.Text, segment.EndTime = strings.Join(text, " "), durationpb.New(at)
		content.Segments = append(content.Segments, segment)
		cues = append(cues, Cue{Start: start, End: at, Text: segment.Text})
		at += time.Duration(500+r.IntN(5000)) * time.Millisecond
	}
	return content, cues
}

// authored are cues as a track has them that needs rate and offset to be right,
// written by someone who heard a little differently.
func authored(seed uint64, cues []Cue, rate float64, offset time.Duration) []Cue {
	r := rand.New(rand.NewPCG(seed, 2))
	out := slices.Clone(cues)
	for i := range out {
		jitter := time.Duration(r.IntN(300)-150) * time.Millisecond
		undo := func(t time.Duration) time.Duration { return time.Duration(float64(t+jitter-offset) / rate) }
		out[i].Start, out[i].End = undo(out[i].Start), undo(out[i].End)
		fields := strings.Fields(out[i].Text)
		for j := range fields {
			if r.IntN(8) == 0 {
				fields[j] = vocabulary[r.IntN(len(vocabulary))]
			}
		}
		out[i].Text = "<i>" + strings.ToUpper(fields[0][:1]) + strings.Join(fields, " ")[1:] + ".</i>"
		if i%11 == 0 {
			out[i].Text = "[door slams]\nWALTER: " + out[i].Text
		}
		if i%13 == 0 {
			out = append(out, Cue{Start: out[i].End, End: out[i].End + time.Second, Text: "(sighs)"})
		}
	}
	return out
}

func TestAlign(t *testing.T) {
	const window = 10 * time.Minute
	content, cues := film(1, 400)
	heard := HeardIn(content)
	drift := 25 / (24000.0 / 1001)
	for _, c := range []struct {
		name   string
		rate   float64
		offset time.Duration
		adjust bool
	}{
		{"in step", 1, 0, false},
		{"late", 1, -2400 * time.Millisecond, false},
		{"early, rate allowed", 1, 37 * time.Second, true},
		{"25 to 23.976 frames", drift, 0, true},
		{"drifted and moved", drift, -2400 * time.Millisecond, true},
		{"an odd rate", 1.013, 5 * time.Second, true},
	} {
		got := Align(authored(3, cues, c.rate, c.offset), heard, window, c.adjust)
		if got.Confidence < 0.75 || math.Abs(got.RateFactor-c.rate) > 0.0002 ||
			(got.Offset.AsDuration()-c.offset).Abs() > 400*time.Millisecond {
			t.Errorf("%s: %v, offset %v, want rate %.5f offset %v", c.name, got, got.Offset.AsDuration(), c.rate, c.offset)
		}
		if got.TotalCueCount != 400 || got.Method != fractalv1.AlignmentResult_CROSS_CORRELATION {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	// Drift that may not be corrected leaves little that fits.
	if got := Align(authored(3, cues, drift, 0), heard, window, false); got.Confidence > 0.3 || got.RateFactor != 1 {
		t.Errorf("drift without rate: %v", got)
	}
	// Another film, in the same words.
	_, other := film(99, 400)
	for _, adjust := range []bool{false, true} {
		if got := Align(other, heard, window, adjust); got.Confidence > 0.3 {
			t.Errorf("unrelated (rate %v): %v", adjust, got)
		}
	}
	// Another language.
	foreign := []Cue{{Start: time.Second, End: 2 * time.Second, Text: "Bonjour à tous"}, {Start: 3 * time.Second, End: 4 * time.Second, Text: "Au revoir"}}
	if got := Align(foreign, heard, window, true); got.Confidence != 0 || got.MatchedCueCount != 0 {
		t.Errorf("foreign: %v", got)
	}
	// Too little to be sure of.
	if got := Align(cues[:2], heard, window, false); got.Confidence > 0.5 || got.MatchedCueCount != 2 {
		t.Errorf("two cues: %v", got)
	}
	if got := Align(nil, heard, window, true); got.Confidence != 0 || got.TotalCueCount != 0 {
		t.Errorf("no cues: %v", got)
	}
	// A shift beyond the window is not found.
	if got := Align(authored(3, cues, 1, time.Hour), heard, window, false); got.Confidence > 0.3 {
		t.Errorf("beyond the window: %v", got)
	}
}

func TestCuesFrom(t *testing.T) {
	say := func(text string, start, end float64) *fractalv1.TranscriptContent_Segment {
		s := func(v float64) *durationpb.Duration { return durationpb.New(time.Duration(v * float64(time.Second))) }
		return &fractalv1.TranscriptContent_Segment{Text: text, StartTime: s(start), EndTime: s(end)}
	}
	content := &fractalv1.TranscriptContent{Segments: []*fractalv1.TranscriptContent_Segment{
		say("It was the best of times, it was the worst of times, it was the age of wisdom, it was the age of foolishness.", 0, 8),
		say("Yes.", 12, 12.2),
		say("No & <never>.", 14, 15),
	}}
	cues := CuesFrom(content, 30, 2)
	var said []string
	for i, c := range cues {
		lines := strings.Split(c.Text, "\n")
		if len(lines) > 2 || c.End <= c.Start || i > 0 && c.Start < cues[i-1].End || c.End-c.Start > longestCue {
			t.Errorf("cue %d: %v", i, c)
		}
		for _, l := range lines {
			if len(l) > 30 && !strings.Contains(l, "&") {
				t.Errorf("line too long: %q", l)
			}
			said = append(said, strings.Fields(l)...)
		}
	}
	want := strings.Fields("It was the best of times, it was the worst of times, it was the age of wisdom, it was the age of foolishness. Yes. No &amp; &lt;never&gt;.")
	if !slices.Equal(said, want) {
		t.Errorf("words: %q", said)
	}
	// A pause ends a cue, which stays up long enough to be read.
	i := slices.IndexFunc(cues, func(c Cue) bool { return c.Text == "Yes." })
	if i < 0 || cues[i].Start != 12*time.Second || cues[i].End != 13*time.Second {
		t.Errorf("short cue: %v", cues)
	}
	// Two lines of about the same length.
	two := CuesFrom(&fractalv1.TranscriptContent{Segments: []*fractalv1.TranscriptContent_Segment{
		say("one two three four five six seven eight", 0, 3),
	}}, 30, 2)
	if len(two) != 1 || two[0].Text != "one two three four\nfive six seven eight" {
		t.Errorf("balanced: %q", two)
	}
}
