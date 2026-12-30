package subtitles

// Cues written from a transcript (spec section 6.5): as much at a time as can
// be read, broken where the speaker pauses or ends a sentence.

import (
	"strings"
	"time"
	"unicode/utf8"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	longestCue  = 7 * time.Second
	shortestCue = time.Second
	// pause is a silence that ends a cue.
	pause = 1200 * time.Millisecond
)

type timed struct {
	text       string
	start, end time.Duration
}

// words are the words of a transcript with the times they are said, spread
// over their segment where it has none of its own.
func words(t *fractalv1.TranscriptContent) []timed {
	var out []timed
	for _, s := range t.GetSegments() {
		if len(s.Words) > 0 {
			for _, w := range s.Words {
				if text := strings.TrimSpace(w.Text); text != "" {
					out = append(out, timed{text, w.StartTime.AsDuration(), w.EndTime.AsDuration()})
				}
			}
			continue
		}
		fields := strings.Fields(s.Text)
		total := 0
		for _, f := range fields {
			total += utf8.RuneCountInString(f)
		}
		start, length, done := s.StartTime.AsDuration(), s.EndTime.AsDuration()-s.StartTime.AsDuration(), 0
		at := func(n int) time.Duration { return start + time.Duration(float64(length)*float64(n)/float64(total)) }
		for _, f := range fields {
			n := utf8.RuneCountInString(f)
			out = append(out, timed{f, at(done), at(done + n)})
			done += n
		}
	}
	return out
}

// wrap puts words on lines of at most width characters. A word longer than a
// line has one to itself.
func wrap(text []string, width int) []string {
	var lines []string
	line := ""
	for _, w := range text {
		switch {
		case line == "":
			line = w
		case utf8.RuneCountInString(line)+1+utf8.RuneCountInString(w) <= width:
			line += " " + w
		default:
			lines, line = append(lines, line), w
		}
	}
	return append(lines, line)
}

// balanced wraps words on as few lines as wrap does, of about equal length.
func balanced(text []string, width int) []string {
	lines := wrap(text, width)
	for w := width - 1; w > 0; w-- {
		narrower := wrap(text, w)
		if len(narrower) > len(lines) {
			break
		}
		lines = narrower
	}
	return lines
}

func endsSentence(s string) bool {
	return strings.ContainsAny(s[max(0, len(s)-4):], ".?!…") || strings.HasSuffix(s, "。") || strings.HasSuffix(s, "？") ||
		strings.HasSuffix(s, "！")
}

// CuesFrom writes the cues of a transcript: lines of at most width characters,
// at most lines of them at once.
func CuesFrom(t *fractalv1.TranscriptContent, width, lines int) []Cue {
	var (
		out  []Cue
		text []string
		cue  timed
	)
	end := func() {
		if len(text) == 0 {
			return
		}
		// The words are escaped: none of them is markup.
		body := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(strings.Join(balanced(text, width), "\n"))
		out = append(out, Cue{Start: cue.start, End: cue.end, Text: body})
		text = nil
	}
	for _, w := range words(t) {
		if len(text) > 0 {
			full := len(wrap(append(text[:len(text):len(text)], w.text), width)) > lines
			sentence := endsSentence(text[len(text)-1]) && cue.end-cue.start >= 2*shortestCue
			if full || sentence || w.start-cue.end > pause || w.end-cue.start > longestCue {
				end()
			}
		}
		if len(text) == 0 {
			cue.start, cue.end = w.start, w.end
		}
		text, cue.end = append(text, w.text), max(cue.end, w.end)
	}
	end()
	// A cue stays up long enough to be read, but not into the next.
	for i := range out {
		if out[i].End-out[i].Start < shortestCue {
			until := out[i].Start + shortestCue
			if i+1 < len(out) {
				until = min(until, out[i+1].Start)
			}
			out[i].End = max(out[i].End, until)
		}
	}
	return out
}
