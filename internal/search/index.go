package search

// The index: what there is to find, and by which words.

import (
	"maps"
	"slices"
	"strings"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

type (
	resultType  = fractalv1.SearchResult_ResultType
	matchReason = fractalv1.SearchResult_MatchReason
)

const (
	typeMovie   = fractalv1.SearchResult_MOVIE
	typeShow    = fractalv1.SearchResult_TV_SHOW
	typeSeason  = fractalv1.SearchResult_SEASON
	typeEpisode = fractalv1.SearchResult_EPISODE
	typePerson  = fractalv1.SearchResult_PERSON
)

// fieldKind is which part of a document a text is.
type fieldKind uint8

const (
	fTitle fieldKind = iota
	fOriginal
	fAlternate
	fSortTitle
	fName
	fEpisodeTitle
	fSeasonTitle
	fTagline
	fOverview
	fPath
	fieldKinds
)

var fieldInfo = [fieldKinds]struct {
	weight    float64
	reason    matchReason
	highlight string // the key in SearchResult.highlights; "" is not highlighted
	long      bool   // prose and paths: never fuzzy, never the whole of a query
}{
	fTitle:        {1, fractalv1.SearchResult_TITLE, "title", false},
	fOriginal:     {0.85, fractalv1.SearchResult_ORIGINAL_TITLE, "originalTitle", false},
	fAlternate:    {0.85, fractalv1.SearchResult_ALTERNATE_TITLE, "alternateTitle", false},
	fSortTitle:    {0.85, fractalv1.SearchResult_SORT_TITLE, "", false},
	fName:         {0.75, fractalv1.SearchResult_PERSON_NAME, "name", false},
	fEpisodeTitle: {0.65, fractalv1.SearchResult_EPISODE_TITLE, "title", false},
	fSeasonTitle:  {0.6, fractalv1.SearchResult_TITLE, "title", false},
	fTagline:      {0.3, fractalv1.SearchResult_TAGLINE, "tagline", true},
	fOverview:     {0.3, fractalv1.SearchResult_OVERVIEW, "overview", true},
	fPath:         {0.15, fractalv1.SearchResult_FILE_PATH, "filePath", true},
}

// What a match counts for when it is not of the document itself: the title of
// its show, or the name of someone in it.
const (
	showWeight   = 0.4
	creditWeight = 0.6 // of the name's
)

type field struct {
	kind   fieldKind
	text   string
	phrase string
}

type credit struct {
	person     string
	cast, crew bool
}

// document is one thing that can be found: a movie, show, season, episode or
// person.
type document struct {
	n        int    // its number in the index, for tables while matching
	key      string // its ID, or "{show}/{season}"
	kind     resultType
	library  string
	show     string // the key of a season's or episode's show
	present  bool   // a file of it is there
	fields   []field
	credits  []credit
	sortText string
	date     string // YYYY-MM-DD, or ""
	// What a suggestion says.
	title, subtitle, image string
}

func (d *document) add(kind fieldKind, text string) {
	if p := phrase(text); p != "" {
		d.fields = append(d.fields, field{kind, text, p})
	}
}

// inverted says which documents a word is in, and in which of their fields.
type inverted struct {
	words  map[string]map[*document]uint16
	sorted []string // of words, for prefixes
	// trigrams names the words that hold three letters, for words spelt a
	// little otherwise. Nil for prose.
	trigrams map[string]map[string]struct{}
	changed  bool // sorted is out of date
}

func newInverted(fuzzy bool) *inverted {
	x := &inverted{words: map[string]map[*document]uint16{}}
	if fuzzy {
		x.trigrams = map[string]map[string]struct{}{}
	}
	return x
}

func trigrams(word string) []string {
	r := []rune("$$" + word + "$")
	out := make([]string, 0, len(r)-2)
	for i := range len(r) - 2 {
		out = append(out, string(r[i:i+3]))
	}
	return out
}

func (x *inverted) add(word string, d *document, kind fieldKind) {
	docs := x.words[word]
	if docs == nil {
		docs = map[*document]uint16{}
		x.words[word] = docs
		x.changed = true
		if x.trigrams != nil {
			for _, g := range trigrams(word) {
				if x.trigrams[g] == nil {
					x.trigrams[g] = map[string]struct{}{}
				}
				x.trigrams[g][word] = struct{}{}
			}
		}
	}
	docs[d] |= 1 << kind
}

func (x *inverted) remove(word string, d *document) {
	docs := x.words[word]
	if docs == nil {
		return
	}
	delete(docs, d)
	if len(docs) > 0 {
		return
	}
	delete(x.words, word)
	x.changed = true
	if x.trigrams != nil {
		for _, g := range trigrams(word) {
			delete(x.trigrams[g], word)
			if len(x.trigrams[g]) == 0 {
				delete(x.trigrams, g)
			}
		}
	}
}

func (x *inverted) sort() {
	if x.changed {
		x.sorted = slices.Sorted(maps.Keys(x.words))
		x.changed = false
	}
}

// withPrefix is the words that start with prefix.
func (x *inverted) withPrefix(prefix string) []string {
	from, _ := slices.BinarySearch(x.sorted, prefix)
	to := from
	for to < len(x.sorted) && strings.HasPrefix(x.sorted[to], prefix) {
		to++
	}
	return x.sorted[from:to]
}

// index is the documents and the ways to them. It is not safe for use while it
// is being changed.
type index struct {
	docs     map[string]*document
	names    *inverted                  // titles and names
	prose    *inverted                  // taglines, overviews and paths
	children map[string]map[string]bool // a show's seasons and episodes
	credited map[string]map[string]bool // what a person is credited on
	// shown counts, by library, the titles there are of a person's: who may see
	// one of those libraries may see the person.
	shown map[string]map[string]int
	next  int   // the lowest number never given to a document
	free  []int // numbers given back
}

func newIndex() *index {
	return &index{
		docs: map[string]*document{}, names: newInverted(true), prose: newInverted(false),
		children: map[string]map[string]bool{}, credited: map[string]map[string]bool{},
		shown: map[string]map[string]int{},
	}
}

func (ix *index) of(kind fieldKind) *inverted {
	if fieldInfo[kind].long {
		return ix.prose
	}
	return ix.names
}

func link(m map[string]map[string]bool, from, to string) {
	if m[from] == nil {
		m[from] = map[string]bool{}
	}
	m[from][to] = true
}

func unlink(m map[string]map[string]bool, from, to string) {
	delete(m[from], to)
	if len(m[from]) == 0 {
		delete(m, from)
	}
}

func (ix *index) remove(key string) {
	d := ix.docs[key]
	if d == nil {
		return
	}
	for _, f := range d.fields {
		for _, w := range words(f.text) {
			ix.of(f.kind).remove(w, d)
		}
	}
	for _, c := range d.credits {
		unlink(ix.credited, c.person, key)
		if d.present {
			if ix.shown[c.person][d.library]--; ix.shown[c.person][d.library] == 0 {
				delete(ix.shown[c.person], d.library)
				if len(ix.shown[c.person]) == 0 {
					delete(ix.shown, c.person)
				}
			}
		}
	}
	if d.show != "" {
		unlink(ix.children, d.show, key)
	}
	delete(ix.docs, key)
	ix.free = append(ix.free, d.n)
}

func (ix *index) put(d *document) {
	ix.remove(d.key)
	ix.docs[d.key] = d
	if last := len(ix.free) - 1; last >= 0 {
		d.n, ix.free = ix.free[last], ix.free[:last]
	} else {
		d.n = ix.next
		ix.next++
	}
	for _, f := range d.fields {
		for _, w := range words(f.text) {
			ix.of(f.kind).add(w, d, f.kind)
		}
	}
	for _, c := range d.credits {
		link(ix.credited, c.person, d.key)
		if d.present {
			if ix.shown[c.person] == nil {
				ix.shown[c.person] = map[string]int{}
			}
			ix.shown[c.person][d.library]++
		}
	}
	if d.show != "" {
		link(ix.children, d.show, d.key)
	}
}

// settle makes the index ready to be searched after changes to it.
func (ix *index) settle() {
	ix.names.sort()
	ix.prose.sort()
}
