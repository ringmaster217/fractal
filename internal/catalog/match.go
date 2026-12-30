package catalog

// Which of a provider's search results a parsed name means. A wrong match
// misleads for good, so only a clear one is taken: the title has to be all but
// the same, the year within one, and no other result nearly as good.

import (
	"strconv"

	"github.com/ringmaster217/fractal/internal/catalog/tmdb"
)

const (
	matchThreshold = 0.85
	matchMargin    = 0.05
)

// candidate is a search result and the titles it goes by.
type candidate struct {
	id     int64
	titles []string
	year   int
}

func toCandidate(c tmdb.Candidate) candidate {
	date := c.ReleaseDate + c.FirstAirDate // a result has one of the two
	year := 0
	if len(date) >= 4 {
		year, _ = strconv.Atoi(date[:4])
	}
	return candidate{id: c.ID, titles: []string{c.Title, c.OriginalTitle, c.Name, c.OriginalName}, year: year}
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
