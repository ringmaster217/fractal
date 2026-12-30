package catalog

import (
	"fmt"
	"testing"
)

func TestNextUp(t *testing.T) {
	// ep is an episode, "1x02"; flags: P played, R with a resume point. at is
	// when it was last played.
	ep := func(season, episode int32, flags string, at int64) progress {
		p := progress{id: fmt.Sprintf("%dx%02d", season, episode), season: season, episode: episode, lastPlayed: at}
		for _, f := range flags {
			switch f {
			case 'P':
				p.played = true
			case 'R':
				p.position = 1000
			}
		}
		return p
	}
	for name, test := range map[string]struct {
		episodes []progress
		want     string // "" = nothing
	}{
		"nothing watched":            {[]progress{ep(1, 1, "", 0), ep(1, 2, "", 0)}, "1x01"},
		"nothing watched, specials":  {[]progress{ep(0, 1, "", 0), ep(1, 1, "", 0)}, "1x01"},
		"only specials, unwatched":   {[]progress{ep(0, 1, "", 0)}, ""},
		"the one after":              {[]progress{ep(1, 1, "P", 1), ep(1, 2, "", 0), ep(1, 3, "", 0)}, "1x02"},
		"into the next season":       {[]progress{ep(1, 1, "P", 1), ep(2, 1, "", 0)}, "2x01"},
		"after the last, not a gap":  {[]progress{ep(1, 1, "", 0), ep(1, 2, "P", 2), ep(1, 3, "", 0)}, "1x03"},
		"a gap further on":           {[]progress{ep(1, 1, "P", 1), ep(1, 2, "", 0), ep(1, 3, "P", 2), ep(1, 4, "", 0)}, "1x04"},
		"numbers that skip":          {[]progress{ep(1, 1, "P", 1), ep(1, 4, "", 0)}, "1x04"},
		"finished":                   {[]progress{ep(1, 1, "P", 1), ep(1, 2, "P", 2)}, ""},
		"finished but for a gap":     {[]progress{ep(1, 1, "", 0), ep(1, 2, "P", 2)}, ""},
		"finished, specials left":    {[]progress{ep(0, 1, "", 0), ep(1, 1, "P", 1)}, ""},
		"under way":                  {[]progress{ep(1, 1, "", 0), ep(1, 2, "P", 9), ep(1, 3, "R", 1)}, "1x03"},
		"the latest under way":       {[]progress{ep(1, 1, "R", 2), ep(1, 2, "R", 5), ep(1, 3, "R", 3)}, "1x02"},
		"watching again":             {[]progress{ep(1, 1, "PR", 5), ep(1, 2, "P", 2), ep(1, 3, "", 0)}, "1x01"},
		"a special under way":        {[]progress{ep(0, 1, "R", 5), ep(1, 1, "P", 2), ep(1, 2, "", 0)}, "0x01"},
		"watching the specials":      {[]progress{ep(0, 1, "P", 5), ep(0, 2, "", 0), ep(1, 1, "P", 2), ep(1, 2, "", 0)}, "0x02"},
		"back to the story":          {[]progress{ep(0, 1, "P", 2), ep(0, 2, "", 0), ep(1, 1, "P", 5), ep(1, 2, "", 0)}, "1x02"},
		"the specials are done":      {[]progress{ep(0, 1, "P", 5), ep(1, 1, "P", 2), ep(1, 2, "", 0)}, "1x02"},
		"a special after nothing":    {[]progress{ep(0, 1, "P", 5), ep(1, 1, "", 0)}, "1x01"},
		"rewatched an early episode": {[]progress{ep(1, 1, "P", 9), ep(1, 2, "P", 2), ep(1, 3, "", 0)}, "1x03"},
	} {
		got, ok := nextUp(test.episodes)
		if !ok {
			got.id = ""
		}
		if got.id != test.want {
			t.Errorf("%s: %q, want %q", name, got.id, test.want)
		}
	}
}
