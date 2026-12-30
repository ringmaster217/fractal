package catalog

// Which of a provider's search results a parsed name means. A wrong match
// misleads, so the title has to be all but the same and the year within one.
// For a show no other result may then be nearly as good. A movie has a file
// with a running time, which with how well known a film is can settle between
// several.

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
)

const (
	matchThreshold = 0.85
	matchMargin    = 0.05

	// A film runs as long as a file if they differ by no more than this, or
	// this share of the film: 4% is the speed-up of a PAL release.
	runtimeSlack = 3 * time.Minute
	runtimeShare = 0.05
	// maxCompared is how many films have their running times fetched.
	maxCompared = 5
	// A film is far better known than another with this many times its votes,
	// and at least minVotes of them.
	voteLead = 5
	minVotes = 50
)

// candidate is a search result and the titles it goes by.
type candidate struct {
	id     int64
	titles []string
	year   int
	votes  int
}

func toCandidate(c tmdb.Candidate) candidate {
	date := c.ReleaseDate + c.FirstAirDate // a result has one of the two
	year := 0
	if len(date) >= 4 {
		year, _ = strconv.Atoi(date[:4])
	}
	return candidate{id: c.ID, titles: []string{c.Title, c.OriginalTitle, c.Name, c.OriginalName}, year: year, votes: c.VoteCount}
}

// similarity is 1 for two equal strings and 0 for two that share nothing, by
// edit distance.
func similarity(a, b string) float64 {
	x, y := []rune(a), []rune(b)
	if len(x) == 0 || len(y) == 0 {
		return 0
	}
	prev := make([]int, len(y)+1)
	cur := make([]int, len(y)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(x); i++ {
		cur[0] = i
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return 1 - float64(prev[len(y)])/float64(max(len(x), len(y)))
}

func score(c candidate, title string, year int) float64 {
	want := Key(title, 0)
	best := 0.0
	for _, t := range c.titles {
		if t != "" {
			best = max(best, similarity(want, Key(t, 0)))
		}
	}
	switch {
	case year == 0:
	case c.year == 0:
		best -= 0.2
	case c.year == year:
	case c.year == year-1 || c.year == year+1:
		best -= 0.1
	default:
		best -= 0.4
	}
	return best
}

// pick returns the candidate that the name clearly means, or 0.
func pick(candidates []candidate, title string, year int) int64 {
	var id int64
	best, second := -1.0, -1.0
	seen := map[int64]bool{}
	for _, c := range candidates {
		if seen[c.id] {
			continue
		}
		seen[c.id] = true
		switch s := score(c, title, year); {
		case s > best:
			id, best, second = c.id, s, best
		case s > second:
			second = s
		}
	}
	if best < matchThreshold || best-second < matchMargin {
		return 0
	}
	return id
}

// closest returns the candidates that fit the name and year best, or none if
// none fits well enough.
func closest(candidates []candidate, title string, year int) []candidate {
	best := matchThreshold
	var out []candidate
	seen := map[int64]bool{}
	for _, c := range candidates {
		if seen[c.id] {
			continue
		}
		seen[c.id] = true
		switch s := score(c, title, year); {
		case s > best:
			best, out = s, []candidate{c}
		case s == best:
			out = append(out, c)
		}
	}
	return out
}

// chooseMovie returns the movie that a file most likely is, or 0 if nothing
// tells. The name and year come first. Between movies that they fit equally
// well, one that alone runs as long as the file wins, and failing that one far
// better known than the others. runtime returns 0 for a film with none known.
func chooseMovie(candidates []candidate, title string, year int, length time.Duration,
	runtime func(id int64) (time.Duration, error),
) (int64, error) {
	tied := closest(candidates, title, year)
	switch len(tied) {
	case 0:
		return 0, nil
	case 1:
		return tied[0].id, nil
	}
	slices.SortStableFunc(tied, func(a, b candidate) int { return cmp.Compare(b.votes, a.votes) })
	if length > 0 {
		var fitting []candidate
		for _, c := range tied[:min(len(tied), maxCompared)] {
			r, err := runtime(c.id)
			if err != nil {
				return 0, err
			}
			if r > 0 && (r-length).Abs() <= max(runtimeSlack, time.Duration(runtimeShare*float64(r))) {
				fitting = append(fitting, c)
			}
		}
		switch len(fitting) {
		case 0: // an extended cut, say: go by how well known they are
		case 1:
			return fitting[0].id, nil
		default:
			tied = fitting
		}
	}
	if tied[0].votes >= minVotes && tied[0].votes >= voteLead*tied[1].votes {
		return tied[0].id, nil
	}
	return 0, nil
}
