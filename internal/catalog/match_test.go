package catalog

import "testing"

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
