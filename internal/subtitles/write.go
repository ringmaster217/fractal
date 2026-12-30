package subtitles

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
)

// Timing moves cues (spec section 6.1). The zero value changes nothing.
type Timing struct {
	Offset time.Duration
	// Rate corrects drift; 0 is 1.
	Rate float64
	// Anchor is the time that Rate leaves where it is.
	Anchor time.Duration
}

// At is when something written for t is to show.
func (m Timing) At(t time.Duration) time.Duration {
	rate := m.Rate
	if rate == 0 || rate == 1 {
		return t + m.Offset
	}
	return m.Anchor + time.Duration(math.Round(float64(t-m.Anchor)*rate)) + m.Offset
}

// apply moves cues, and drops those moved to before the film starts.
func (m Timing) apply(cues []Cue) []Cue {
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		c.Start, c.End = m.At(c.Start), m.At(c.End)
		if c.End <= 0 {
			continue
		}
		c.Start = max(c.Start, 0)
		out = append(out, c)
	}
	return out
}

func stamp(t time.Duration, separator string) string {
	ms := t.Round(time.Millisecond).Milliseconds()
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3_600_000, ms/60_000%60, ms/1000%60, separator, ms%1000)
}

var (
	// keptTag matches what WebVTT cue text may hold as markup.
	keptTag = regexp.MustCompile(`</?(?:[ibu]|ruby|rt|v|c|lang)(?:[ .][^<>]*)?>|<\d\d:[\d:.]+>`)
	entity  = regexp.MustCompile(`^&(?:amp|lt|gt|nbsp|lrm|rlm|#\d+|#x[0-9a-fA-F]+);`)
	// vttTag matches the markup SRT players do not know.
	vttTag = regexp.MustCompile(`</?(?:ruby|rt|v|c|lang)(?:[ .][^<>]*)?>|<\d\d:[\d:.]+>`)
)

// escape makes text safe as WebVTT cue text, keeping the markup it may have.
func escape(text string) string {
	literal := func(s string) string {
		var b strings.Builder
		for i := 0; i < len(s); i++ {
			switch {
			case s[i] == '&' && !entity.MatchString(s[i:]):
				b.WriteString("&amp;")
			case s[i] == '<':
				b.WriteString("&lt;")
			case s[i] == '>':
				b.WriteString("&gt;")
			default:
				b.WriteByte(s[i])
			}
		}
		return b.String()
	}
	var out strings.Builder
	at := 0
	for _, m := range keptTag.FindAllStringIndex(text, -1) {
		out.WriteString(literal(text[at:m[0]]))
		out.WriteString(text[m[0]:m[1]])
		at = m[1]
	}
	out.WriteString(literal(text[at:]))
	return out.String()
}

// WebVTT writes cues with their timing applied.
func WebVTT(cues []Cue, timing Timing) []byte {
	var b strings.Builder
	b.WriteString("WEBVTT\n")
	for _, c := range timing.apply(cues) {
		b.WriteString("\n" + stamp(c.Start, ".") + " --> " + stamp(c.End, "."))
		if c.Settings != "" {
			b.WriteString(" " + c.Settings)
		}
		b.WriteString("\n" + escape(noBlankLines(c.Text)) + "\n")
	}
	return []byte(b.String())
}

// SRT writes cues with their timing applied.
func SRT(cues []Cue, timing Timing) []byte {
	var b strings.Builder
	plain := strings.NewReplacer("&lt;", "<", "&gt;", ">", "&nbsp;", " ", "&lrm;", "", "&rlm;", "", "&amp;", "&")
	for i, c := range timing.apply(cues) {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n", i+1, stamp(c.Start, ","), stamp(c.End, ","),
			plain.Replace(vttTag.ReplaceAllString(noBlankLines(c.Text), "")))
	}
	return []byte(b.String())
}

// noBlankLines keeps a cue's text from ending it early.
func noBlankLines(text string) string {
	for strings.Contains(text, "\n\n") {
		text = strings.ReplaceAll(text, "\n\n", "\n")
	}
	return text
}
