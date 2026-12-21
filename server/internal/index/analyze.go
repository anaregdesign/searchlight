package index

import (
	"sort"
	"unicode/utf8"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/clipperhouse/uax29/v2/words"
)

const (
	queryUnits    = 64
	documentUnits = 8192
	termBytes     = 256
)

type runeRange struct{ lo, hi rune }

func contains(ranges []runeRange, r rune) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].hi >= r })
	return i < len(ranges) && ranges[i].lo <= r
}

func firstLetterNumber(s string) rune {
	for _, r := range s {
		if contains(lettersNumbers, r) {
			return r
		}
	}
	return 0
}

// Each retained unit remembers whether it belongs to a segmented sequence
// and whether there is a preceding cluster in that exact sequence.
type unit struct {
	text              string
	marked, continued bool
}

func units(text string, limit int) ([]unit, error) {
	if !utf8.ValidString(text) {
		return nil, ErrInvalid
	}
	text = normalize(text)
	var result []unit
	appendUnit := func(u unit) error {
		if len(result) >= limit || len(u.text) > termBytes ||
			(u.continued && len(result[len(result)-1].text)+len(u.text) > termBytes) {
			return ErrLimit
		}
		result = append(result, u)
		return nil
	}
	flushWords := func(span string) error {
		it := words.FromString(span)
		for it.Next() {
			if firstLetterNumber(it.Value()) != 0 {
				if err := appendUnit(unit{text: it.Value()}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	start := 0
	g := graphemes.FromString(text)
	for g.Next() {
		if !contains(segmented, firstLetterNumber(g.Value())) {
			continue
		}
		if err := flushWords(text[start:g.Start()]); err != nil {
			return nil, err
		}
		continued := start > 0 && start == g.Start()
		if err := appendUnit(unit{g.Value(), true, continued}); err != nil {
			return nil, err
		}
		start = g.End()
	}
	if err := flushWords(text[start:]); err != nil {
		return nil, err
	}
	return result, nil
}

// Analyze returns ordered query atoms with duplicates intact. A multi-cluster
// atom uses its overlapping bigrams exclusively, even for repeated clusters.
func Analyze(text string) ([]Atom, error) {
	if len(text) > 4<<10 {
		return nil, ErrLimit
	}
	tokens, err := units(text, queryUnits)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, ErrInvalid
	}
	var atoms []Atom
	for i, u := range tokens {
		switch {
		case !u.marked:
			atoms = append(atoms, Atom{Width: 1, Terms: []string{"W" + u.text}})
		case !u.continued:
			atoms = append(atoms, Atom{Width: 1, Terms: []string{"U" + u.text}})
		default:
			current := &atoms[len(atoms)-1]
			if current.Width == 1 {
				current.Terms = current.Terms[:0]
			}
			current.Width++
			current.Terms = append(current.Terms, "B"+tokens[i-1].text+u.text)
		}
	}
	return atoms, nil
}

// Index pools term frequencies across the document while keeping positions
// relative to each field. Callers supply the manifest's ordered schema.
func Index(fields []string, doc Document) (map[string]Posting, uint32, error) {
	postings := make(map[string]Posting)
	if doc.Deleted {
		return postings, 0, nil
	}
	add := func(term string, field, offset int) {
		p := postings[term]
		p.Positions = append(p.Positions, Position{Field: uint8(field), Offset: uint16(offset)})
		postings[term] = p
	}
	var length, size int
	for field, name := range fields {
		text := doc.Fields[name]
		size += len(text)
		if size > 48<<10 {
			return nil, 0, ErrLimit
		}
		tokens, err := units(text, documentUnits-length)
		if err != nil {
			return nil, 0, err
		}
		length += len(tokens)
		for i, u := range tokens {
			if !u.marked {
				add("W"+u.text, field, i)
				continue
			}
			add("U"+u.text, field, i)
			if u.continued {
				add("B"+tokens[i-1].text+u.text, field, i-1)
			}
		}
	}
	for term, p := range postings {
		p.ID, p.Version, p.Length = doc.ID, doc.Version, uint32(length)
		postings[term] = p
	}
	return postings, uint32(length), nil
}
