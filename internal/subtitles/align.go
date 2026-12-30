package subtitles

// Alignment of a subtitle track against what was heard (spec section 6.4). The
// words the two share say how far apart they are: each pair of them votes for
// an offset, at each rate tried, and the offset most of them agree on wins.

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Heard is a word of the transcript and when it was said.
type Heard struct {
	Word string
	At   time.Duration
}

// HeardIn lists the words of a transcript in the order they were said.
func HeardIn(t *fractalv1.TranscriptContent) []Heard {
	var out []Heard
	add := func(text string, start, end time.Duration) {
		tokens := tokenize(text)
		total := 0
		for _, t := range tokens {
			total += len(t)
		}
		done := 0
		for _, token := range tokens {
			out = append(out, Heard{token, start + time.Duration(float64(end-start)*float64(done)/float64(max(total, 1)))})
			done += len(token)
		}
	}
	for _, s := range t.GetSegments() {
		if len(s.Words) == 0 {
			add(s.Text, s.StartTime.AsDuration(), s.EndTime.AsDuration())
		}
		for _, w := range s.Words {
			add(w.Text, w.StartTime.AsDuration(), w.EndTime.AsDuration())
		}
	}
	slices.SortStableFunc(out, func(a, b Heard) int { return cmp.Compare(a.At, b.At) })
	return out
}

var (
	// What a cue shows that nobody says: markup, sounds described in brackets
	// and the names of speakers.
	markup  = regexp.MustCompile(`<[^<>]*>|\{[^{}]*\}`)
	aside   = regexp.MustCompile(`\[[^\[\]]*\]|\([^()]*\)|（[^（）]*）`)
	speaker = regexp.MustCompile(`(?m)^[\s\-–—]*\p{Lu}[\p{Lu}\d .']{0,30}:`)
	entity4 = strings.NewReplacer("&lt;", " ", "&gt;", " ", "&amp;", " ", "&nbsp;", " ", "&lrm;", "", "&rlm;", "")
)

// tokenize splits text into the words that are compared: lower case, without
// marks. In scripts written without spaces, each character is a word.
func tokenize(text string) []string {
	var (
		out  []string
		word strings.Builder
	)
	end := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Thai):
			end()
			out = append(out, string(r))
		case unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			word.WriteRune(unicode.ToLower(r))
		case r == '\'' || r == '’':
		default:
			end()
		}
	}
	end()
	return out
}

// said is what a cue has of spoken words.
type said struct {
	tokens []string
	at     []time.Duration // when each would be, spread over the cue
	start  time.Duration
	end    time.Duration
}

func saidIn(cues []Cue) []said {
	var out []said
	for _, c := range cues {
		text := entity4.Replace(markup.ReplaceAllString(c.Text, " "))
		if strings.ContainsRune(text, '♪') {
			continue // sung, which is rarely written down as sung
		}
		text = speaker.ReplaceAllString(aside.ReplaceAllString(text, " "), " ")
		tokens := tokenize(text)
		if len(tokens) == 0 {
			continue
		}
		total := 0
		for _, t := range tokens {
			total += len(t)
		}
		s := said{tokens: tokens, start: c.Start, end: c.End}
		done := 0
		for _, t := range tokens {
			s.at = append(s.at, c.Start+time.Duration(float64(c.End-c.Start)*float64(done)/float64(total)))
			done += len(t)
		}
		out = append(out, s)
	}
	return out
}

// vote is a pair of places where the track and the transcript seem to say the
// same, in seconds.
type vote struct{ written, heard, weight float64 }

// repeated is how often something may be heard and still say where one is.
const repeated = 8

func votes(cues []said, heard []Heard) []vote {
	pairs, words := map[[2]string][]int{}, map[string][]int{}
	for i, h := range heard {
		words[h.Word] = append(words[h.Word], i)
		if i+1 < len(heard) {
			key := [2]string{h.Word, heard[i+1].Word}
			pairs[key] = append(pairs[key], i)
		}
	}
	var out []vote
	add := func(at time.Duration, found []int, weight float64) {
		for _, i := range found {
			out = append(out, vote{at.Seconds(), heard[i].At.Seconds(), weight / float64(len(found))})
		}
	}
	for _, c := range cues {
		for i, t := range c.tokens {
			if i+1 < len(c.tokens) {
				if found := pairs[[2]string{t, c.tokens[i+1]}]; len(found) <= repeated {
					add(c.at[i], found, 1)
				}
			}
			if found := words[t]; len(t) >= 6 && len(found) <= 3 {
				add(c.at[i], found, 0.5)
			}
		}
	}
	return out
}

const (
	// agreement is how far apart two votes for one offset may be, and near how
	// far a word may be from where the fit puts it, in seconds.
	agreement = 1.0
	near      = 1.5
)

// peak is the offset within window that the most votes agree on at a rate, and
// the weight of those that do.
func peak(all []vote, rate, window float64, scratch []vote) (offset, weight float64) {
	scratch = scratch[:0]
	for _, v := range all {
		if d := v.heard - rate*v.written; math.Abs(d) <= window {
			scratch = append(scratch, vote{heard: d, weight: v.weight})
		}
	}
	slices.SortFunc(scratch, func(a, b vote) int { return cmp.Compare(a.heard, b.heard) })
	sum, from, best, to := 0.0, 0, 0, 0
	for i, v := range scratch {
		sum += v.weight
		for v.heard-scratch[from].heard > agreement {
			sum -= scratch[from].weight
			from++
		}
		if sum > weight {
			weight, best, to = sum, from, i+1
		}
	}
	if to == 0 {
		return 0, 0
	}
	half := weight / 2
	for _, v := range scratch[best:to] {
		if half -= v.weight; half <= 0 {
			return v.heard, weight
		}
	}
	return scratch[to-1].heard, weight
}

// The ratios of the frame rates subtitles are written for.
var frameRates = []float64{
	25 / (24000.0 / 1001), (24000.0 / 1001) / 25, 24 / (24000.0 / 1001), (24000.0 / 1001) / 24, 25.0 / 24, 24.0 / 25,
}

// fit finds the rate and offset that put the most of the track where it was
// heard.
func fit(all []vote, window float64, adjustRate bool) (rate, offset float64) {
	scratch := make([]vote, 0, len(all))
	rate = 1
	offset, score := peak(all, 1, window, scratch)
	if !adjustRate {
		return rate, offset
	}
	bestRate, bestOffset, best := 1.0, offset, 0.0
	try := func(r, atLeast float64) {
		if o, w := peak(all, r, window, scratch); w > atLeast {
			bestRate, bestOffset, best = r, o, w
		}
	}
	for i := -120; i <= 120; i++ {
		try(1+float64(i)*0.0005, best)
	}
	// A frame rate's ratio is the likelier of two that do about as well.
	for _, r := range frameRates {
		try(r, best*0.95)
	}
	// Drift has to explain clearly more than no drift does.
	if best <= score*1.1 {
		return rate, offset
	}
	rate, offset = bestRate, bestOffset

	// Refine by least squares over the votes that agree.
	for range 3 {
		var n, x, y, xx, xy float64
		for _, v := range all {
			if math.Abs(v.heard-(rate*v.written+offset)) <= near {
				n, x, y = n+v.weight, x+v.weight*v.written, y+v.weight*v.heard
				xx, xy = xx+v.weight*v.written*v.written, xy+v.weight*v.written*v.heard
			}
		}
		if d := n*xx - x*x; n >= 3 && d > 0 {
			if a := (n*xy - x*y) / d; a >= 0.9 && a <= 1.1 {
				rate, offset = a, (y-a*x)/n
			}
		}
	}
	for _, r := range frameRates {
		if math.Abs(rate-r) < 0.0004 {
			var shifts []vote
			for _, v := range all {
				if math.Abs(v.heard-(rate*v.written+offset)) <= near {
					shifts = append(shifts, v)
				}
			}
			if o, w := peak(shifts, r, window, scratch); w > 0 {
				rate, offset = r, o
			}
		}
	}
	return rate, offset
}

// common is the length of the longest run of words, not necessarily
// neighbours, that a and b have in the same order.
func common(a []string, b []Heard) int {
	row := make([]int, len(b)+1)
	for _, x := range a {
		diagonal := 0
		for j := range b {
			above := row[j+1]
			if x == b[j].Word {
				row[j+1] = diagonal + 1
			} else {
				row[j+1] = max(row[j+1], row[j])
			}
			diagonal = above
		}
	}
	return row[len(b)]
}

// matched counts the cues whose words are heard where the fit puts them.
func matched(cues []said, heard []Heard, rate, offset float64) int {
	at := func(t time.Duration) time.Duration {
		return time.Duration((rate*t.Seconds() + offset) * float64(time.Second))
	}
	search := func(t time.Duration) int {
		i, _ := slices.BinarySearchFunc(heard, t, func(h Heard, t time.Duration) int { return cmp.Compare(h.At, t) })
		return i
	}
	slack := time.Duration(near * float64(time.Second))
	n := 0
	for _, c := range cues {
		around := heard[search(at(c.start)-slack):search(at(c.end)+slack)]
		if len(around) > 200 {
			around = around[:200]
		}
		tokens := c.tokens[:min(len(c.tokens), 60)]
		found := common(tokens, around)
		// Most of its words, and more than one of them unless it has only one.
		if found*5 >= len(tokens)*3 && (found >= 2 || len(tokens) == 1 && len(tokens[0]) >= 4) {
			n++
		}
	}
	return n
}

// How many matched cues it takes to be sure of an offset, and of a rate too.
const (
	sureOffset = 5
	sureRate   = 10
)

// Align finds how the cues of a track have to move to be where they were
// heard: a cue at t is said at rate × t + offset. window bounds the offset. The
// confidence of the result is the share of the track's cues that are then
// found, less when there are too few of them to tell.
func Align(cues []Cue, heard []Heard, window time.Duration, adjustRate bool) *fractalv1.AlignmentResult {
	spoken := saidIn(cues)
	out := &fractalv1.AlignmentResult{
		RateFactor: 1, Method: fractalv1.AlignmentResult_CROSS_CORRELATION, TotalCueCount: int32(len(spoken)),
	}
	if len(spoken) == 0 || len(heard) == 0 {
		out.Offset = micros(0)
		return out
	}
	rate, offset := fit(votes(spoken, heard), window.Seconds(), adjustRate)
	n := matched(spoken, heard, rate, offset)
	sure := sureOffset
	if rate != 1 {
		sure = sureRate
	}
	confidence := float64(n) / float64(len(spoken)) * min(1, float64(n)/float64(sure))
	out.Offset = micros(int64(math.Round(offset*1000)) * 1000)
	out.RateFactor = math.Round(rate*1e6) / 1e6
	out.Confidence = math.Round(confidence*1000) / 1000
	out.MatchedCueCount = int32(n)
	return out
}
