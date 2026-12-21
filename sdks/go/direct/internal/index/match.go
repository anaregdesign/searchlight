package index

// Scorer compiles once at a single read point. Each distinct query term
// has one bit, so repeated atoms can reuse positions without scoring twice.
type Scorer struct {
	n, sum uint64
	mode   Mode
	terms  []string
	df     []uint64
	idf    []uint64
	atoms  []pattern
}

type needle struct {
	term   int
	offset int
}

type pattern struct {
	sequence []needle
	mask     uint64
}

// NewScorer uses whole-index statistics including zero-length documents.
// Missing terms in df have document frequency zero.
func NewScorer(q Query, n, sum uint64, df map[string]uint64) (*Scorer, error) {
	if q.Mode > Phrase || len(q.Atoms) == 0 {
		return nil, ErrInvalid
	}
	if n > 16*(1<<32-1) || sum > n*documentUnits {
		return nil, ErrCorrupt
	}
	s := &Scorer{mode: q.Mode, n: n, sum: sum}
	slots := make(map[string]int)
	weights := make(map[uint64]uint64)
	var singles, pairs uint64
	width := 0
	for _, atom := range q.Atoms {
		if atom.Width <= 0 || len(atom.Terms) != max(1, atom.Width-1) {
			return nil, ErrInvalid
		}
		if atom.Width > queryUnits-width {
			return nil, ErrLimit
		}
		base := 0
		if q.Mode != Phrase || len(s.atoms) == 0 {
			s.atoms = append(s.atoms, pattern{})
		} else {
			base = width
		}
		width += atom.Width
		p := &s.atoms[len(s.atoms)-1]
		for i, term := range atom.Terms {
			if len(term) < 2 || (atom.Width == 1 && term[0] != 'W' && term[0] != 'U') ||
				(atom.Width > 1 && term[0] != 'B') {
				return nil, ErrInvalid
			}
			slot, seen := slots[term]
			if !seen {
				slot = len(s.terms)
				slots[term] = slot
				s.terms = append(s.terms, term)
				frequency := df[term]
				if frequency > n || frequency > sum || term[0] == 'B' && frequency > sum/2 {
					return nil, ErrCorrupt
				}
				if term[0] == 'B' {
					pairs += frequency
				} else {
					singles += frequency
				}
				if _, ok := weights[frequency]; !ok && frequency != 0 {
					weights[frequency] = logWeight(n, frequency)
				}
				s.df = append(s.df, frequency)
				s.idf = append(s.idf, weights[frequency])
			}
			p.sequence = append(p.sequence, needle{slot, base + i})
			p.mask |= 1 << slot
		}
	}
	// A unit contributes one W or U, plus at most one B. The final
	// unit of every nonempty document starts no bigram.
	if singles > sum || pairs > sum-(sum+documentUnits-1)/documentUnits {
		return nil, ErrCorrupt
	}
	return s, nil
}

// Score evaluates a document's resolved postings. A zero score can still
// be a match. Partial atoms never contribute additional terms under ANY.
func (s *Scorer) Score(postings map[string]Posting) (score uint64, matched bool, err error) {
	var lists [queryUnits][]Position
	var present, selected uint64
	var id string
	var version, length, singles, pairs uint64
	var fieldLengths [16]uint16
	for i, term := range s.terms {
		p, ok := postings[term]
		if !ok {
			continue
		}
		if present == 0 {
			id, version, length = p.ID, p.Version, uint64(p.Length)
			if id == "" || version == 0 || length == 0 || length > documentUnits ||
				length > s.sum || s.sum-length > (s.n-1)*documentUnits {
				return 0, false, ErrCorrupt
			}
		}
		span := uint64(1)
		if term[0] == 'B' {
			span = 2
			pairs += uint64(len(p.Positions))
		} else {
			singles += uint64(len(p.Positions))
		}
		if s.df[i] == 0 || (s.df[i]-1)*span > s.sum-length || singles > length || pairs >= length ||
			p.ID != id || p.Version != version || uint64(p.Length) != length || p.Removed ||
			!validPositions(p.Positions, length, uint16(span), &fieldLengths) {
			return 0, false, ErrCorrupt
		}
		present |= 1 << i
		lists[i] = p.Positions
	}
	// Each field has its own offset origin. Even if individual offsets
	// are plausible, their minimum combined length may exceed dl.
	var minimum uint64
	for _, n := range fieldLengths {
		minimum += uint64(n)
	}
	if minimum > length {
		return 0, false, ErrCorrupt
	}
	for _, p := range s.atoms {
		if present&p.mask == p.mask && p.matches(&lists) {
			selected |= p.mask
		} else if s.mode != Any {
			return 0, false, nil
		}
	}
	for i := range s.terms {
		if selected&(1<<i) != 0 {
			score += contribution(s.idf[i], uint64(len(lists[i])), length, s.n, s.sum)
		}
	}
	return score, selected != 0, nil
}

func validPositions(positions []Position, length uint64, span uint16, lengths *[16]uint16) bool {
	if len(positions) == 0 || uint64(len(positions)) > length {
		return false
	}
	var previous Position
	for i, pos := range positions {
		if pos.Field >= 16 || uint64(pos.Offset) >= length || i > 0 &&
			(pos.Field < previous.Field || pos.Field == previous.Field && pos.Offset <= previous.Offset) {
			return false
		}
		lengths[pos.Field] = max(lengths[pos.Field], pos.Offset+span)
		previous = pos
	}
	return true
}

// The candidates for each needle advance monotonically. A repeated term
// has separate cursors for each query offset (e.g. "go go" or "山山山").
func (p pattern) matches(lists *[queryUnits][]Position) bool {
	if len(p.sequence) == 1 {
		return true
	}
	var cursors [queryUnits]int
nextStart:
	for _, start := range lists[p.sequence[0].term] {
		for i, n := range p.sequence[1:] {
			want := start.Offset + uint16(n.offset)
			list := lists[n.term]
			for cursors[i] < len(list) {
				pos := list[cursors[i]]
				if pos.Field > start.Field || pos.Field == start.Field && pos.Offset >= want {
					break
				}
				cursors[i]++
			}
			if cursors[i] == len(list) {
				return false
			}
			pos := list[cursors[i]]
			if pos.Field != start.Field || pos.Offset != want {
				continue nextStart
			}
		}
		return true
	}
	return false
}
