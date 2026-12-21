package index

import (
	"slices"
	"strings"
	"unicode/utf8"
)

//go:generate python3 generate_unicode.py

// The Unicode version is part of mixed-1, independent of the Go toolchain.
// Use the pinned UCD for folding, decomposition and composition. NFKC here
// must not insert a stream-safe joiner in long runs of combining marks.
func normalize(text string) string {
	text = nfkc(text)
	var b strings.Builder
	for _, r := range text {
		if folded, ok := folding[r]; ok {
			b.WriteString(folded)
		} else {
			b.WriteRune(r)
		}
	}
	return nfkc(b.String())
}

// Hangul syllables decompose algorithmically (Unicode §3.12).
const (
	sBase  = 0xac00
	lBase  = 0x1100
	vBase  = 0x1161
	tBase  = 0x11a7
	lCount = 19
	vCount = 21
	tCount = 28
	nCount = vCount * tCount
	sCount = lCount * nCount
)

func compose(a, b rune) rune {
	if lBase <= a && a < lBase+lCount && vBase <= b && b < vBase+vCount {
		return sBase + (a-lBase)*nCount + (b-vBase)*tCount
	}
	if sBase <= a && a < sBase+sCount && (a-sBase)%tCount == 0 && tBase < b && b < tBase+tCount {
		return a + b - tBase
	}
	return composition[[2]rune{a, b}]
}

func nfkc(s string) string {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return composeOrdered(decompose(s))
		}
	}
	return s
}

func decompose(s string) []rune {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case sBase <= r && r < sBase+sCount:
			index := r - sBase
			out = append(out, lBase+index/nCount, vBase+index%nCount/tCount)
			if t := index % tCount; t != 0 {
				out = append(out, tBase+t)
			}
		case decomposition[r] != "":
			// The generated table already expands recursive mappings.
			for _, d := range decomposition[r] {
				out = append(out, d)
			}
		default:
			out = append(out, r)
		}
	}
	// Stable ordering preserves equal classes. Sorting entire runs avoids
	// quadratic insertion on long sequences of out-of-order marks.
	for i := 0; i < len(out); {
		if combiningClass[out[i]] == 0 {
			i++
			continue
		}
		start := i
		for i < len(out) && combiningClass[out[i]] != 0 {
			i++
		}
		slices.SortStableFunc(out[start:i], func(a, b rune) int {
			return int(combiningClass[a]) - int(combiningClass[b])
		})
	}
	return out
}

func composeOrdered(in []rune) string {
	out := in[:0]
	starter := -1
	var last uint8
	for _, r := range in {
		cc := combiningClass[r]
		if starter >= 0 && (last == 0 || last < cc) {
			if composite := compose(out[starter], r); composite != 0 {
				out[starter] = composite
				continue
			}
		}
		if cc == 0 {
			starter = len(out)
		}
		out = append(out, r)
		last = cc
	}
	return string(out)
}
