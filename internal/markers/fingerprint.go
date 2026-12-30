package markers

// Finding what two files sound alike in, from their chromaprint fingerprints:
// items that are equal say how far apart the two are, and along that shift the
// items that differ in few bits make up the common stretches.

import (
	"cmp"
	"encoding/binary"
	"math/bits"
	"slices"
	"time"
)

const (
	// step is how far apart the items of a fingerprint are: 1365 samples at
	// 11025 Hz. An item describes the sound of the couple of seconds after it,
	// so a stretch of matching items begins and ends a little later than they do.
	step        = time.Second * 1365 / 11025
	startsAfter = 500 * time.Millisecond
	endsAfter   = 1400 * time.Millisecond

	alike    = 6   // differing bits out of 32 that still match
	gap      = 28  // items that may differ within a stretch: 3.5 s
	density  = 0.6 // the share of a stretch that must match
	minItems = 8   // the shortest stretch: about 3 s of sound
	// At each edge of a stretch, edgeMatches items out of edge must match.
	edge, edgeMatches = 12, 9
	// common values, such as that of silence, say nothing of where one is.
	tooCommon = 16
	shifts    = 12
)

// stretch is something two files share: where it is in the first, and where it
// begins in the second, and how sure that is.
type stretch struct {
	start, end, other time.Duration
	confidence        float64
}

func items(data []byte) []uint32 {
	out := make([]uint32, len(data)/4)
	for i := range out {
		out[i] = binary.LittleEndian.Uint32(data[4*i:])
	}
	return out
}

// shared finds the stretches that sound alike in two fingerprints, longest
// first. None overlaps another in the first.
func shared(a, b []uint32) []stretch {
	at := map[uint32][]int{}
	for j, v := range b {
		at[v] = append(at[v], j)
	}
	votes := map[int]int{}
	for i, v := range a {
		if found := at[v]; len(found) <= tooCommon {
			for _, j := range found {
				votes[j-i]++
			}
		}
	}
	type vote struct{ shift, n int }
	var best []vote
	for shift, n := range votes {
		if n >= 4 {
			best = append(best, vote{shift, n})
		}
	}
	slices.SortFunc(best, func(x, y vote) int { return cmp.Or(cmp.Compare(y.n, x.n), cmp.Compare(x.shift, y.shift)) })

	var out []stretch
	tried := map[int]bool{}
	for _, v := range best {
		if len(tried) >= shifts {
			break
		}
		if tried[v.shift-1] || tried[v.shift+1] {
			continue // the same alignment, an item off
		}
		tried[v.shift] = true
		out = append(out, along(a, b, v.shift)...)
	}
	slices.SortStableFunc(out, func(x, y stretch) int { return cmp.Compare(y.end-y.start, x.end-x.start) })
	var apart []stretch
	for _, s := range out {
		if !slices.ContainsFunc(apart, func(k stretch) bool { return s.start < k.end && k.start < s.end }) {
			apart = append(apart, s)
		}
	}
	return apart
}

// along returns the stretches of a that match b shifted by shift items.
func along(a, b []uint32, shift int) []stretch {
	var (
		out []stretch
		run []int // the matching items of the stretch being gathered
	)
	bitsAt := func(i int) int { return bits.OnesCount32(a[i] ^ b[i+shift]) }
	end := func() {
		// A match here and there, as happens by chance, is not where a stretch
		// begins or ends: most of the items at each edge must match.
		from, to := 0, len(run)
		for from < to && (from+edgeMatches > to || run[from+edgeMatches-1]-run[from] >= edge) {
			from++
		}
		for to > from && (to-edgeMatches < from || run[to-1]-run[to-edgeMatches] >= edge) {
			to--
		}
		matched := run[from:to]
		run = run[:0]
		if len(matched) == 0 {
			return
		}
		first, last := matched[0], matched[len(matched)-1]
		length := last - first + 1
		if length < minItems || float64(len(matched)) < density*float64(length) {
			return
		}
		// Sound that does not change, such as a hum, matches any of its like.
		distinct := slices.Clone(a[first : last+1])
		slices.Sort(distinct)
		if len(slices.Compact(distinct))*4 < length {
			return
		}
		differing := 0
		for _, i := range matched {
			differing += bitsAt(i)
		}
		confidence := float64(len(matched)) / float64(length) * (1 - float64(differing)/float64(len(matched))/32)
		out = append(out, stretch{
			start: time.Duration(first)*step + startsAfter, end: time.Duration(last)*step + endsAfter,
			other: time.Duration(first+shift)*step + startsAfter, confidence: confidence,
		})
	}
	for i := max(0, -shift); i < len(a) && i+shift < len(b); i++ {
		if bitsAt(i) > alike {
			continue
		}
		if len(run) > 0 && i-run[len(run)-1] > gap {
			end()
		}
		run = append(run, i)
	}
	end()
	return out
}
