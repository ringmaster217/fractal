package catalog

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestChooseMovie(t *testing.T) {
	c := func(id int64, title string, year, votes int) candidate {
		return candidate{id: id, titles: []string{title}, year: year, votes: votes}
	}
	minutes := map[int64]int{1: 110, 2: 80, 3: 108}
	illusionists := []candidate{c(2, "The Illusionist", 2010, 700), c(1, "The Illusionist", 2006, 6000)}
	for _, test := range []struct {
		name   string
		title  string
		year   int
		length int // of the file, in minutes
		in     []candidate
		want   int64
	}{
		{"the running time", "The Illusionist", 0, 109, illusionists, 1},
		{"over the votes", "The Illusionist", 0, 80, illusionists, 2},
		{"a PAL file", "The Illusionist", 0, 106, illusionists, 1},
		{"no running time fits", "The Illusionist", 0, 140, illusionists, 1},
		{"no length", "The Illusionist", 0, 0, illusionists, 1},
		{"two fit, one well known", "X", 0, 109, []candidate{c(3, "X", 2001, 4), c(1, "X", 2006, 900)}, 1},
		{"two fit, both well known", "X", 0, 109, []candidate{c(3, "X", 2001, 500), c(1, "X", 2006, 900)}, 0},
		{"the votes are only among those that fit", "X", 0, 109,
			[]candidate{c(2, "X", 1990, 9000), c(3, "X", 2001, 4), c(1, "X", 2006, 900)}, 1},
		{"neither known", "X", 0, 0, []candidate{c(1, "X", 2006, 40), c(2, "X", 2010, 1)}, 0},
		{"the name before the votes", "Dune Part 1 of the whole long story", 0, 0, []candidate{
			c(1, "Dune Part 1 of the whole long story", 2020, 1), c(2, "Dune Part 2 of the whole long story", 2024, 9000),
		}, 1},
		{"the year before the running time", "X", 2010, 110, []candidate{c(1, "X", 2006, 900), c(2, "X", 2010, 1)}, 2},
		{"something else", "Heat", 0, 110, []candidate{c(1, "Heathers", 1988, 900)}, 0},
	} {
		got, err := chooseMovie(test.in, test.title, test.year, time.Duration(test.length)*time.Minute,
			func(id int64) (time.Duration, error) { return time.Duration(minutes[id]) * time.Minute, nil })
		if err != nil || got != test.want {
			t.Errorf("%s: %d, %v, want %d", test.name, got, err, test.want)
		}
	}
}

func TestLogNoMatch(t *testing.T) {
	var log bytes.Buffer
	s := &Service{log: slog.New(slog.NewTextHandler(&log, nil))}
	s.logNoMatch("Dune", 0, []candidate{{id: 1, titles: []string{"Dune", "", "", ""}, year: 1984, votes: 7}})
	for _, want := range []string{"no clear metadata match", "Dune (1984) tmdb 1, 7 votes"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log %q does not say %q", log.String(), want)
		}
	}
}

func TestPick(t *testing.T) {
	c := func(id int64, title string, year int) candidate {
		return candidate{id: id, titles: []string{title}, year: year}
	}
	for _, test := range []struct {
		name  string
		title string
		year  int
		in    []candidate
		want  int64
	}{
		{"exact", "Heat", 1995, []candidate{c(1, "Heat", 1995), c(2, "The Heat", 2013)}, 1},
		{"punctuation", "Alien 3", 1992, []candidate{c(1, "Alien³", 1992), c(2, "Alien: 3", 1992)}, 2},
		{"the next year", "Arrival", 2016, []candidate{c(1, "Arrival", 2017)}, 1},
		{"a remake", "Dune", 2021, []candidate{c(1, "Dune", 1984), c(2, "Dune", 2021)}, 2},
		{"no year, two of them", "Dune", 0, []candidate{c(1, "Dune", 1984), c(2, "Dune", 2021)}, 0},
		{"two alike in a year", "Home", 2015, []candidate{c(1, "Home", 2015), c(2, "Home", 2015)}, 0},
		{"one result twice", "Home", 2015, []candidate{c(1, "Home", 2015), c(1, "Home", 2015)}, 1},
		{"something else", "Heat", 1995, []candidate{c(1, "Heathers", 1988)}, 0},
		{"wrong year", "Heat", 1995, []candidate{c(1, "Heat", 1986)}, 0},
		{"nothing", "Heat", 1995, nil, 0},
	} {
		if got := pick(test.in, test.title, test.year); got != test.want {
			t.Errorf("%s: %d, want %d", test.name, got, test.want)
		}
	}
}
