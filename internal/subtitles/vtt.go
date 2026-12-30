package subtitles

import "strings"

// parseVTT reads WebVTT. Styles, regions and notes are left out.
func parseVTT(lines []string) ([]Cue, error) {
	var cues []Cue
	i := 0
	// The header runs to the first blank line.
	for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
		i++
	}
	for i < len(lines) {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}
		start := i
		for i < len(lines) && strings.TrimSpace(lines[i]) != "" {
			i++
		}
		block := lines[start:i]
		switch word, _, _ := strings.Cut(strings.TrimSpace(block[0]), " "); word {
		case "NOTE", "STYLE", "REGION":
			continue
		}
		// An identifier may come before the timing.
		at := 0
		if !strings.Contains(block[0], "-->") && len(block) > 1 {
			at = 1
		}
		cue, err := timing(block[at], start+at+1)
		if err != nil {
			return nil, err
		}
		cue.Text = strings.TrimSpace(strings.Join(block[at+1:], "\n"))
		cues = append(cues, cue)
	}
	return nonEmpty(cues), nil
}
