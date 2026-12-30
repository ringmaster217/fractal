package search

// Snippets with what matched marked (spec section 4.6). All text is escaped;
// <em> is the only markup.

import (
	"html"
	"slices"
	"strings"
	"unicode/utf8"
)

// snippetRunes is about how long a snippet of prose is.
const snippetRunes = 160

// highlight marks the words of text that matched, or returns "" if none did.
func highlight(text string, matched map[string]bool, long bool) string {
	tokens := tokenize(text)
	var spans [][2]int
	for i := 0; i < len(tokens); {
		j, joined := i, ""
		for ; j < len(tokens) && tokens[j].group == tokens[i].group; j++ {
			joined += tokens[j].word
		}
		if j-i > 1 && matched[joined] {
			spans = append(spans, [2]int{tokens[i].start, tokens[j-1].end})
		} else {
			for _, t := range tokens[i:j] {
				if matched[t.word] {
					spans = append(spans, [2]int{t.start, t.end})
				}
			}
		}
		i = j
	}
	if len(spans) == 0 {
		return ""
	}
	from, to := 0, len(text)
	if long && utf8.RuneCountInString(text) > snippetRunes {
		from, to = window(text, spans[0][0])
		spans = slices.DeleteFunc(spans, func(s [2]int) bool { return s[0] < from || s[1] > to })
	}
	var b strings.Builder
	if from > 0 {
		b.WriteString("… ")
	}
	at := from
	for _, s := range spans {
		b.WriteString(html.EscapeString(text[at:s[0]]))
		b.WriteString("<em>" + html.EscapeString(text[s[0]:s[1]]) + "</em>")
		at = s[1]
	}
	b.WriteString(html.EscapeString(text[at:to]))
	if to < len(text) {
		b.WriteString(" …")
	}
	return b.String()
}

// window is the part of text around a match, cut at spaces.
func window(text string, match int) (from, to int) {
	from = match
	for n := 0; from > 0 && n < snippetRunes/4; n++ {
		_, size := utf8.DecodeLastRuneInString(text[:from])
		from -= size
	}
	if from > 0 {
		if i := strings.IndexByte(text[from:match], ' '); i >= 0 {
			from += i + 1
		}
	}
	to = from
	for n := 0; to < len(text) && n < snippetRunes; n++ {
		_, size := utf8.DecodeRuneInString(text[to:])
		to += size
	}
	if to < len(text) {
		if i := strings.LastIndexByte(text[match:to], ' '); i > 0 {
			to = match + i
		}
	}
	return from, to
}
