package subtitles

import (
	"slices"
	"strings"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// parseASS reads SubStation Alpha, both kinds. Styling and positioning are
// lost, apart from italics, bold and underline.
func parseASS(lines []string) ([]Cue, fractalv1.SubtitleTrack_Format, error) {
	format := fractalv1.SubtitleTrack_ASS
	var (
		cues    []Cue
		columns []string
		events  bool
	)
	for i, line := range lines {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		switch {
		case strings.HasPrefix(line, "["):
			events = lower == "[events]"
			if lower == "[v4 styles]" {
				format = fractalv1.SubtitleTrack_SSA
			}
		case strings.HasPrefix(lower, "scripttype:") && strings.TrimSpace(lower[len("scripttype:"):]) == "v4.00":
			format = fractalv1.SubtitleTrack_SSA
		case events && strings.HasPrefix(lower, "format:"):
			columns = nil
			for _, c := range strings.Split(line[len("format:"):], ",") {
				columns = append(columns, strings.ToLower(strings.TrimSpace(c)))
			}
		case events && strings.HasPrefix(lower, "dialogue:"):
			start, end, text := slices.Index(columns, "start"), slices.Index(columns, "end"), slices.Index(columns, "text")
			if start < 0 || end < 0 || text != len(columns)-1 {
				return nil, format, badLine(i+1, "no Format line names Start, End and, last, Text")
			}
			// The text is last, as it may hold commas.
			fields := strings.SplitN(line[len("dialogue:"):], ",", len(columns))
			if len(fields) != len(columns) {
				return nil, format, badLine(i+1, "the event has too few fields")
			}
			from, err1 := clock(fields[start])
			to, err2 := clock(fields[end])
			switch {
			case err1 != nil || err2 != nil:
				return nil, format, badLine(i+1, "the event's times cannot be read")
			case to < from:
				return nil, format, badLine(i+1, "the cue ends before it starts")
			}
			if body := assText(fields[text]); body != "" {
				cues = append(cues, Cue{Start: from, End: to, Text: body})
			}
		}
	}
	return cues, format, nil
}

// assText turns an event's text into WebVTT cue text.
func assText(s string) string {
	var out strings.Builder
	open := map[byte]bool{}
	drawing := false
	for len(s) > 0 {
		if s[0] == '{' {
			if end := strings.IndexByte(s, '}'); end > 0 {
				for _, tag := range strings.Split(s[1:end], `\`)[1:] {
					switch {
					case len(tag) > 1 && tag[0] == 'p' && strings.Trim(tag[1:], "0123456789") == "":
						// What follows in drawing mode is coordinates.
						drawing = tag[1:] != "0"
					case len(tag) >= 2 && strings.IndexByte("ibu", tag[0]) >= 0 && strings.Trim(tag[1:], "0123456789") == "":
						on := tag[1:] != "0"
						if on != open[tag[0]] {
							open[tag[0]] = on
							if on {
								out.WriteString("<" + tag[:1] + ">")
							} else {
								out.WriteString("</" + tag[:1] + ">")
							}
						}
					}
				}
				s = s[end+1:]
				continue
			}
		}
		next := strings.IndexByte(s[1:], '{') + 1
		if next == 0 {
			next = len(s)
		}
		if !drawing {
			out.WriteString(strings.NewReplacer(`\N`, "\n", `\n`, "\n", `\h`, " ").Replace(s[:next]))
		}
		s = s[next:]
	}
	for _, tag := range []byte("ubi") {
		if open[tag] {
			out.WriteString("</" + string(tag) + ">")
		}
	}
	return strings.TrimSpace(out.String())
}
