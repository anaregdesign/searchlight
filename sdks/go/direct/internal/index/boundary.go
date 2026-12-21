package index

import (
	"iter"
	"sort"
	"unicode/utf8"
)

// Unicode 17.0.0, UAX #29 revision 47. Callers pass valid UTF-8. Both
// iterators return the byte offset and a slice of the original input.
// https://www.unicode.org/reports/tr29/tr29-47.html
type breakClass uint8

type classRange struct {
	lo, hi rune
	value  breakClass
}

func property(table []classRange, r rune) breakClass {
	i := sort.Search(len(table), func(i int) bool { return table[i].hi >= r })
	if i < len(table) && table[i].lo <= r {
		return table[i].value
	}
	return breakOther
}

type graphemeState struct {
	prev              breakClass
	consonant, linked bool // GB9c: consonant suffix, then at least one linker
	picture, joined   bool // GB11: pictograph Extend*, then ZWJ
	oddRI             bool
}

func control(c breakClass) bool {
	return c == gbControl || c == gbCR || c == gbLF
}

func (s graphemeState) boundary(b, conjunct breakClass, picture bool) bool {
	a := s.prev
	switch {
	case a == gbCR && b == gbLF: // GB3
		return false
	case control(a) || control(b): // GB4, GB5
		return true
	case a == gbL && (b == gbL || b == gbV || b == gbLV || b == gbLVT),
		(a == gbLV || a == gbV) && (b == gbV || b == gbT),
		(a == gbLVT || a == gbT) && b == gbT: // GB6–8
		return false
	case b == gbExtend || b == gbZWJ || b == gbSpacingMark || a == gbPrepend: // GB9–9b
		return false
	case s.linked && conjunct == incbConsonant: // GB9c
		return false
	case s.joined && picture: // GB11
		return false
	case s.oddRI && b == gbRegionalIndicator: // GB12, GB13
		return false
	}
	return true
}

func (s *graphemeState) advance(b, conjunct breakClass, picture bool) {
	switch conjunct {
	case incbExtend:
	case incbLinker:
		s.linked = s.consonant
	default:
		s.consonant, s.linked = conjunct == incbConsonant, false
	}
	s.joined = s.picture && b == gbZWJ
	s.picture = picture || (s.picture && b == gbExtend)
	s.oddRI = b == gbRegionalIndicator && !s.oddRI
	s.prev = b
}

func graphemes(text string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		var s graphemeState
		start := 0
		for offset, r := range text {
			b := property(graphemeClasses, r)
			conjunct := property(conjunctClasses, r)
			picture := contains(extendedPictographic, r)
			if offset > 0 && s.boundary(b, conjunct, picture) {
				if !yield(start, text[start:offset]) {
					return
				}
				start = offset
			}
			s.advance(b, conjunct, picture)
		}
		if start < len(text) {
			yield(start, text[start:])
		}
	}
}

func newline(c breakClass) bool {
	return c == wbCR || c == wbLF || c == wbNewline
}

func ignored(c breakClass) bool {
	return c == wbExtend || c == wbFormat || c == wbZWJ
}

func letter(c breakClass) bool {
	return c == wbALetter || c == wbHebrewLetter
}

func alphanumeric(c breakClass) bool {
	return letter(c) || c == wbNumeric
}

func extendee(c breakClass) bool {
	return alphanumeric(c) || c == wbKatakana || c == wbExtendNumLet
}

func punctuation(c breakClass) bool {
	return c == wbMidLetter || c == wbMidNum || c == wbMidNumLet || c == wbSingleQuote || c == wbDoubleQuote
}

// WB6, WB7, WB7b, WB7c, WB11 and WB12 join both sides of a valid triple.
func bridge(left, mid, right breakClass) bool {
	switch {
	case letter(left) && letter(right):
		return mid == wbMidLetter || mid == wbMidNumLet || mid == wbSingleQuote ||
			(mid == wbDoubleQuote && left == wbHebrewLetter && right == wbHebrewLetter)
	case left == wbNumeric && right == wbNumeric:
		return mid == wbMidNum || mid == wbMidNumLet || mid == wbSingleQuote
	}
	return false
}

type wordState struct {
	raw, prev, before breakClass // immediate predecessor, then two significant classes
	oddRI             bool
}

// Only punctuation requires lookahead. A run of ignored characters is
// scanned at most twice, even in an arbitrarily long combining sequence.
func nextSignificant(rest string) breakClass {
	for _, r := range rest {
		if c := property(wordClasses, r); !ignored(c) {
			return c
		}
	}
	return breakOther
}

func (s wordState) boundary(b breakClass, r rune, rest string) bool {
	a := s.prev
	switch {
	case s.raw == wbCR && b == wbLF: // WB3
		return false
	case newline(s.raw) || newline(b): // WB3a, WB3b
		return true
	case s.raw == wbZWJ && contains(extendedPictographic, r): // WB3c
		return false
	case s.raw == wbWSegSpace && b == wbWSegSpace: // WB3d
		return false
	case ignored(b): // WB4
		return false
	case alphanumeric(a) && alphanumeric(b): // WB5, WB8–10
		return false
	case a == wbHebrewLetter && b == wbSingleQuote: // WB7a
		return false
	case punctuation(b) && bridge(a, b, nextSignificant(rest)), bridge(s.before, a, b):
		return false
	case a == wbKatakana && b == wbKatakana: // WB13
		return false
	case extendee(a) && b == wbExtendNumLet, a == wbExtendNumLet && extendee(b): // WB13a, WB13b
		return false
	case s.oddRI && b == wbRegionalIndicator: // WB15, WB16
		return false
	}
	return true
}

func words(text string) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		var s wordState
		start := 0
		for offset, r := range text {
			b := property(wordClasses, r)
			if offset > 0 && s.boundary(b, r, text[offset+utf8.RuneLen(r):]) {
				if !yield(start, text[start:offset]) {
					return
				}
				start = offset
			}
			// The first ignored scalar at start or after a newline stands
			// alone as a base. Later ignored scalars attach to that base.
			if !ignored(b) || offset == 0 || newline(s.raw) {
				s.oddRI = b == wbRegionalIndicator && !s.oddRI
				s.before, s.prev = s.prev, b
			}
			s.raw = b
		}
		if start < len(text) {
			yield(start, text[start:])
		}
	}
}
