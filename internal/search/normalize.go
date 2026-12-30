package search

// How text is taken apart and folded (spec section 4.6): case, diacritics and
// punctuation do not count.

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var special = strings.NewReplacer("ø", "o", "đ", "d", "ð", "d", "ł", "l", "æ", "ae", "œ", "oe", "ß", "ss", "ı", "i", "þ", "th")

// fold is a word in the form in which it is compared.
func fold(word string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(word) {
		// The marks of Latin, Greek and Cyrillic letters. Others, such as those
		// of kana, make another letter.
		if (r >= 0x300 && r <= 0x36f) || apostrophe(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return norm.NFC.String(special.Replace(b.String()))
}

func apostrophe(r rune) bool { return r == '\'' || r == '’' || r == 'ʼ' }

func wordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) }

// token is a word of a text and where it is in it.
type token struct {
	word       string // folded
	start, end int    // bytes
	group      int    // which run of text without spaces it is part of
}

func tokenize(s string) []token {
	var out []token
	start, group := -1, 0
	flush := func(end int) {
		if start < 0 {
			return
		}
		if w := fold(s[start:end]); w != "" {
			out = append(out, token{word: w, start: start, end: end, group: group})
		}
		start = -1
	}
	for i, r := range s {
		switch {
		case wordRune(r):
			if start < 0 {
				start = i
			}
		case apostrophe(r) && start >= 0:
			next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
			if !wordRune(next) {
				flush(i)
			}
		default:
			flush(i)
			if unicode.IsSpace(r) {
				group++
			} else if r == '&' {
				out = append(out, token{word: "and", start: i, end: i + 1, group: group})
			}
		}
	}
	flush(len(s))
	return out
}

// words are what a text is indexed by: its words, and those written together
// with punctuation also as one, so that "spiderman" finds "Spider-Man".
func words(s string) []string {
	tokens := tokenize(s)
	out := make([]string, 0, len(tokens))
	for i := 0; i < len(tokens); {
		j := i
		joined := ""
		for ; j < len(tokens) && tokens[j].group == tokens[i].group; j++ {
			out = append(out, tokens[j].word)
			joined += tokens[j].word
		}
		if j-i > 1 {
			out = append(out, joined)
		}
		i = j
	}
	return out
}

// phrase is the words of a text with a space between them.
func phrase(s string) string {
	tokens := tokenize(s)
	out := make([]string, len(tokens))
	for i, t := range tokens {
		out[i] = t.word
	}
	return strings.Join(out, " ")
}

// withoutArticle is a phrase without its leading article.
func withoutArticle(p string) string {
	for _, article := range []string{"the ", "a ", "an "} {
		if rest, ok := strings.CutPrefix(p, article); ok {
			return rest
		}
	}
	return p
}
