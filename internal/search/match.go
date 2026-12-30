package search

// Matching and ranking (spec section 4.6). Results are in three tiers: exact
// matches, where the query is the whole of a title or name; matches of words
// and beginnings of words; and matches of words spelt a little otherwise.
// Within a tier, what matched counts.

import (
	"cmp"
	"math/bits"
	"slices"
	"strings"
	"unicode"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

const (
	classFuzzy  = 1
	classPrefix = 2
	classExact  = 3
)

// MaxTerms is how many words of a query count.
const MaxTerms = 16

// options is how a query is to be matched.
type options struct {
	terms     []string
	types     map[resultType]bool // nil: all
	visible   func(library string) bool
	fuzzy     int  // the most letters a word may be out by; 0 for none
	substring bool // words may match inside words
	own       bool // only titles and names: no prose and no credits
}

// word is how well a word of the index matches a term.
type word struct {
	class   int
	quality float64
}

// fuzzyBudget is how many letters a term may be out by.
func fuzzyBudget(term string, most int) int {
	n := len([]rune(term))
	if n < 4 || !strings.ContainsFunc(term, unicode.IsLetter) {
		return 0
	}
	if n <= 7 {
		return min(1, most)
	}
	return min(2, most)
}

// distance is the Damerau-Levenshtein distance of a and b (a transposition of
// two letters is one edit), or more than limit.
func distance(a, b []rune, limit int) int {
	if len(a)-len(b) > limit || len(b)-len(a) > limit {
		return limit + 1
	}
	before, last, row := make([]int, len(b)+1), make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row[0] = i
		lowest := i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			row[j] = min(last[j]+1, row[j-1]+1, last[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
			lowest = min(lowest, row[j])
		}
		if lowest > limit {
			return limit + 1
		}
		before, last, row = last, row, before
	}
	return last[len(b)]
}

// unspaced reports whether a term is in a script written without spaces, where
// a word may be found inside what is indexed as one.
func unspaced(term string) bool {
	return strings.ContainsFunc(term, func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai, unicode.Hangul)
	})
}

// expand is the words of x that match a term.
func expand(x *inverted, term string, o options) map[string]word {
	out := map[string]word{}
	for _, w := range x.withPrefix(term) {
		if w == term {
			out[w] = word{classPrefix, 1}
		} else {
			out[w] = word{classPrefix, 0.8}
		}
	}
	if o.substring || unspaced(term) {
		for _, w := range x.sorted {
			if _, found := out[w]; !found && strings.Contains(w, term) {
				out[w] = word{classPrefix, 0.6}
			}
		}
	}
	budget := fuzzyBudget(term, o.fuzzy)
	if budget == 0 || x.trigrams == nil {
		return out
	}
	t := []rune(term)
	seen := map[string]bool{}
	for _, g := range trigrams(term) {
		for w := range x.trigrams[g] {
			if seen[w] {
				continue
			}
			seen[w] = true
			if _, found := out[w]; found {
				continue
			}
			if d := distance(t, []rune(w), budget); d <= budget {
				out[w] = word{classFuzzy, 0.8 - 0.2*float64(d)}
			}
		}
	}
	return out
}

// hit is the best match of a term in a document.
type hit struct {
	class int
	value float64 // weight and quality
	kind  fieldKind
}

func (h hit) better(than hit) bool {
	return h.class > than.class || (h.class == than.class && h.value > than.value)
}

// ranked is a result and why it is one.
type ranked struct {
	doc     *document
	score   float64
	popular int
	tier    int
	reasons uint16 // a bit for each MatchReason
	kinds   uint16 // the fields of its own that matched
	fuzzy   int    // terms that only matched misspelt
}

// matchReasons is the reasons whose bits are set, in order.
func (r ranked) matchReasons() []matchReason {
	var out []matchReason
	for v := r.reasons; v != 0; v &= v - 1 {
		out = append(out, matchReason(bits.TrailingZeros16(v)))
	}
	return out
}

// before orders results: by score, and among equals the more watched, then the
// newer, then by title.
func before(a, b ranked) int {
	return cmp.Or(
		cmp.Compare(b.score, a.score),
		cmp.Compare(b.popular, a.popular),
		cmp.Compare(b.doc.date, a.doc.date),
		cmp.Compare(a.doc.sortText, b.doc.sortText),
		cmp.Compare(a.doc.key, b.doc.key),
	)
}

type matcher struct {
	ix      *index
	o       options
	phrase  string
	matched map[string]bool // the words that matched, for highlights
	// The documents that matched a term, and their best matches: one for each
	// term, at[d.n]-1 telling where those of d are.
	found []*document
	at    []int32
	hits  []hit
}

// of is the matches of a document, or nil if no term matched it.
func (m *matcher) of(d *document) []hit {
	if i := int(m.at[d.n]); i > 0 {
		return m.hits[i-1 : i-1+len(m.o.terms)]
	}
	return nil
}

// collect finds in x the documents that hold a word matching a term.
func (m *matcher) collect(x *inverted, i int, term string) {
	n := len(m.o.terms)
	for w, q := range expand(x, term, m.o) {
		for d, mask := range x.words[w] {
			for ; mask != 0; mask &= mask - 1 {
				kind := fieldKind(bits.TrailingZeros16(mask))
				if q.class == classFuzzy && fieldInfo[kind].long {
					continue
				}
				h := hit{class: q.class, value: fieldInfo[kind].weight * q.quality, kind: kind}
				at := int(m.at[d.n])
				if at == 0 {
					at = len(m.hits) + 1
					m.at[d.n] = int32(at)
					m.hits = append(m.hits, make([]hit, n)...)
					m.found = append(m.found, d)
				}
				if h.better(m.hits[at-1+i]) {
					m.hits[at-1+i] = h
				}
			}
		}
		m.matched[w] = true
	}
}

// visible reports whether the viewer may see a document: a person is seen
// through their titles.
func (m *matcher) visible(d *document) bool {
	if d.kind != typePerson {
		return d.present && m.o.visible(d.library)
	}
	for library := range m.ix.shown[d.key] {
		if m.o.visible(library) {
			return true
		}
	}
	return false
}

// saysSomething reports whether a document's own match is more than its show's
// title said already: the name of the show in the path or the description of
// each of its episodes does not make them all results.
func saysSomething(own, show []hit) bool {
	for i, h := range own {
		if h.class > 0 && (!fieldInfo[h.kind].long || show == nil || show[i].class == 0 || show[i].kind > fSortTitle) {
			return true
		}
	}
	return false
}

// assess matches a document against every term, with the help of the name of
// one person credited on it, whose matches are credited (nil for none).
func (m *matcher) assess(d *document, own, show, credited []hit, via matchReason) (ranked, bool) {
	r := ranked{doc: d, tier: classExact}
	total := 0.0
	for i := range m.o.terms {
		var h hit
		var reason matchReason
		if own != nil {
			h = own[i]
		}
		if show != nil && show[i].class > 0 && show[i].kind <= fSortTitle {
			c := show[i]
			c.value *= showWeight / fieldInfo[c.kind].weight
			if c.better(h) {
				h, reason = c, fractalv1.SearchResult_TITLE
			}
		}
		if credited != nil && credited[i].class > 0 {
			c := credited[i]
			c.value *= creditWeight
			if c.better(h) {
				h, reason = c, via
			}
		}
		if h.class == 0 {
			return r, false
		}
		if reason == 0 {
			reason = fieldInfo[h.kind].reason
			r.kinds |= 1 << h.kind
		}
		r.reasons |= 1 << reason
		r.tier = min(r.tier, h.class)
		if h.class == classFuzzy {
			r.fuzzy++
		}
		total += h.value
	}
	value := total / float64(len(m.o.terms))
	// The query as the whole, or the beginning, of a title or name. Only the
	// whole makes a result exact.
	exact := false
	for _, f := range d.fields {
		info := fieldInfo[f.kind]
		if info.long {
			continue
		}
		short := withoutArticle(f.phrase)
		switch {
		case f.phrase == m.phrase || short == m.phrase:
			if !exact || info.weight > value {
				exact, r.tier, value = true, classExact, info.weight
				r.kinds |= 1 << f.kind
				r.reasons |= 1 << info.reason
			}
		case r.tier == classPrefix && (strings.HasPrefix(f.phrase, m.phrase) || strings.HasPrefix(short, m.phrase)):
			value = max(value, value+0.05*float64(len(m.phrase))/float64(len(f.phrase)))
		}
	}
	if !exact {
		r.tier = min(r.tier, classPrefix)
	}
	r.score = float64(r.tier-1)/3 + min(value, 1)/3
	return r, true
}

// evaluate is the best way in which a document matches, if it does. A term may
// be met by the document's own fields, by the title of its show or by the name
// of one person credited on it; at least one has to be met by the document
// itself or by the person.
func (m *matcher) evaluate(d *document) (ranked, bool) {
	own := m.of(d)
	var show []hit
	if d.show != "" {
		if s := m.ix.docs[d.show]; s != nil {
			show = m.of(s)
		}
	}
	var best ranked
	found := false
	if saysSomething(own, show) {
		best, found = m.assess(d, own, show, nil, 0)
	}
	if m.o.own {
		return best, found
	}
	for _, c := range d.credits {
		p := m.ix.docs[c.person]
		if p == nil {
			continue
		}
		hits := m.of(p)
		// Someone credited on the show is not listed again for each episode.
		if hits == nil || (d.show != "" && m.ix.credited[c.person][d.show]) {
			continue
		}
		via := fractalv1.SearchResult_CAST_CREDIT
		if !c.cast {
			via = fractalv1.SearchResult_CREW_CREDIT
		}
		if r, ok := m.assess(d, own, show, hits, via); ok && (!found || r.score > best.score) {
			best, found = r, true
		}
	}
	return best, found
}

// match ranks what matches, best first, and says which words did. A limit
// above 0 asks for no more than so many.
func (ix *index) match(o options, popularity map[string]int, limit int) ([]ranked, map[string]bool) {
	m := &matcher{
		ix: ix, o: o, phrase: strings.Join(o.terms, " "),
		matched: map[string]bool{}, at: make([]int32, ix.next),
	}
	if len(o.terms) == 0 {
		return nil, m.matched
	}
	for i, term := range o.terms {
		m.collect(ix.names, i, term)
		if !o.own {
			m.collect(ix.prose, i, term)
		}
	}
	var out []ranked
	trim := func() {
		slices.SortFunc(out, before)
		out = out[:min(len(out), limit)]
	}
	consider := func(d *document) {
		if (o.types != nil && !o.types[d.kind]) || !m.visible(d) {
			return
		}
		r, ok := m.evaluate(d)
		if !ok {
			return
		}
		if d.kind == typePerson {
			r.popular = len(ix.credited[d.key])
		} else {
			r.popular = popularity[d.key]
		}
		// With a limit, what cannot make it is not held on to.
		if limit > 0 && len(out) >= limit && before(r, out[limit-1]) >= 0 {
			return
		}
		out = append(out, r)
		if limit > 0 && len(out) >= 2*limit {
			trim()
		} else if limit > 0 && len(out) == limit {
			slices.SortFunc(out, before)
		}
	}
	// What matched itself, and what a person who matched is credited on.
	for _, d := range m.found {
		consider(d)
	}
	if !o.own {
		further := map[*document]bool{}
		for _, d := range m.found {
			if d.kind != typePerson {
				continue
			}
			for key := range ix.credited[d.key] {
				if t := ix.docs[key]; t != nil && m.of(t) == nil {
					further[t] = true
				}
			}
		}
		for d := range further {
			consider(d)
		}
	}
	if limit > 0 {
		trim()
	} else {
		slices.SortFunc(out, before)
	}
	return out, m.matched
}
