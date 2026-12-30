package subtitles

import (
	"regexp"
	"strings"
)

// Tags that mean nothing outside the player they were written for.
var (
	srtFontTags = regexp.MustCompile(`(?i)</?font[^>]*>`)
	assOverride = regexp.MustCompile(`\{\\[^}]*\}`)
)

func isIndex(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// parseSRT reads SubRip. A blank line within a cue's text, which many files
// have, does not end it: a cue ends where the next one's timing is.
func parseSRT(lines []string) ([]Cue, error) {
	var (
		cues []Cue
		text []string
	)
	finish := func() {
		if len(cues) == 0 {
			return
		}
		body := strings.TrimSpace(strings.Join(text, "\n"))
		body = assOverride.ReplaceAllString(srtFontTags.ReplaceAllString(body, ""), "")
		cues[len(cues)-1].Text = body
		text = nil
	}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		next := ""
		if i+1 < len(lines) {
			next = lines[i+1]
		}
		switch {
		// The number before a timing belongs to neither cue.
		case isIndex(line) && strings.Contains(next, "-->"):
		case strings.Contains(line, "-->"):
			finish()
			cue, err := timing(line, i+1)
			if err != nil {
				return nil, err
			}
			// Some put coordinates after the time, which WebVTT has no use for.
			cue.Settings = ""
			cues = append(cues, cue)
		case len(cues) == 0:
			if line != "" {
				return nil, badLine(i+1, "expected a cue number or a time range")
			}
		default:
			if line != "" {
				text = append(text, line)
			}
		}
	}
	finish()
	return nonEmpty(cues), nil
}

func nonEmpty(cues []Cue) []Cue {
	out := cues[:0]
	for _, c := range cues {
		if c.Text != "" {
			out = append(out, c)
		}
	}
	return out
}
