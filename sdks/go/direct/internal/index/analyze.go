package index

import (
	"sort"
	"unicode/utf8"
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
		for _, word := range words(span) {
			if firstLetterNumber(word) != 0 {
				if err := appendUnit(unit{text: word}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	start := 0
	for offset, cluster := range graphemes(text) {
		if !contains(segmented, firstLetterNumber(cluster)) {
			continue
		}
		if err := flushWords(text[start:offset]); err != nil {
			return nil, err
		}
		continued := start > 0 && start == offset
		if err := appendUnit(unit{cluster, true, continued}); err != nil {
			return nil, err
		}
		start = offset + len(cluster)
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
