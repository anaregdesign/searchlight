package store

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/anaregdesign/searchlight/server/internal/index"
)

func (v *view) get(h head, id string) (index.Document, error) {
	for i := len(h.runs) - 1; i >= 0; i-- {
		r := h.runs[i]
		c := v.tree(h.p, r.run, documents, r.docs)
		b, e := c.lookup(id)
		if e != nil {
			return index.Document{}, e
		}
		if b != nil {
			return v.s.document(id, h.p, b)
		}
	}
	return index.Document{}, index.ErrMissing
}

func (s *Store) Get(ctx context.Context, id string) (index.Document, error) {
	if err := index.ValidateID(id); err != nil {
		return index.Document{}, err
	}
	for range 3 {
		heads, e := s.heads(ctx, []byte{partition(id, s.cfg.Partitions)})
		if e != nil {
			return index.Document{}, e
		}
		v := s.view(ctx)
		doc, e := v.get(heads[0], id)
		v.release()
		if !errors.Is(e, restart) {
			return doc, e
		}
	}
	return index.Document{}, index.ErrAborted
}

func (s *Store) Search(ctx context.Context, q index.Query) (index.Page, error) {
	if q.Limit < 1 || q.Limit > 100 || q.Mode > index.Phrase || len(q.Atoms) == 0 {
		return index.Page{}, index.ErrInvalid
	}
	keys := make(map[string]bool)
	units := 0
	for _, a := range q.Atoms {
		if a.Width < 1 || a.Width > 64 || len(a.Terms) != max(1, a.Width-1) {
			return index.Page{}, index.ErrInvalid
		}
		units += a.Width
		if units > 64 {
			return index.Page{}, index.ErrLimit
		}
		for _, term := range a.Terms {
			if !validTerm(term) {
				return index.Page{}, index.ErrInvalid
			}
			keys[term] = true
		}
	}
	terms := slices.Sorted(maps.Keys(keys))
	for range 3 {
		page, e := s.view(ctx).search(q, terms)
		if !errors.Is(e, restart) {
			return page, e
		}
	}
	return index.Page{}, index.ErrAborted
}

type termLists struct {
	term  string
	freq  int64
	lists []postingList
}

// Read only lexicons in the first pass. A term's descriptors retain no
// block buffers, only a reference or <=256 bytes of inline postings.
func (v *view) lexicons(h head, terms []string) ([]termLists, error) {
	var roots []location
	for _, r := range h.runs {
		if r.terms.kind != 0 {
			roots = append(roots, location{h.p, r.run, r.terms})
		}
	}
	if e := v.fetch(roots); e != nil {
		return nil, e
	}
	result := make([]termLists, len(terms))
	for i, t := range terms {
		l := termLists{term: t}
		for _, r := range h.runs {
			c := v.tree(h.p, r.run, lexicon, r.terms)
			b, e := c.lookup(t)
			if e != nil {
				return nil, e
			}
			if b == nil {
				continue
			}
			list, e := decodeList(r.run, b)
			if e != nil {
				return nil, e
			}
			l.freq += list.delta
			if l.freq < 0 || l.freq > int64(h.retained) {
				return nil, corrupt
			}
			l.lists = append(l.lists, list)
		}
		if l.freq > int64(h.live) {
			return nil, corrupt
		}
		result[i] = l
	}
	return result, nil
}

func (v *view) search(q index.Query, terms []string) (index.Page, error) {
	defer v.release()
	hs, e := v.s.heads(v.ctx, v.s.partitions())
	if e != nil {
		return index.Page{}, e
	}
	gens := make([]uint64, len(hs))
	var n, sum uint64
	for i, h := range hs {
		gens[i] = h.gen
		n += h.live
		sum += h.length
	}
	if q.Generations != nil && !slices.Equal(gens, q.Generations) {
		v.s.stats.rejected.Add(1)
		return index.Page{}, index.ErrStale
	}
	top := index.NewTop(q)
	if n == 0 || sum == 0 {
		return top.Page(gens), nil
	}
	df := make(map[string]uint64, len(terms))
	plans := make([][]termLists, len(hs))
	if err := v.s.metrics.phase("search_lexicon", func() error {
		for i, h := range hs {
			plans[i], e = v.lexicons(h, terms)
			if e != nil {
				return e
			}
			for _, l := range plans[i] {
				df[l.term] += uint64(l.freq)
			}
		}

		return nil
	}); err != nil {
		return index.Page{}, err
	}
	var page index.Page
	err := v.s.metrics.phase("search_rank", func() error {
		scorer, e := index.NewScorer(q, n, sum, df)
		if e != nil {
			return e
		}
		for i, h := range hs {
			if e = v.rank(h, plans[i], scorer, top); e != nil {
				return e
			}
		}

		page = top.Page(gens)
		return nil
	})
	return page, err
}

type termStream struct {
	ss   streams
	key  string
	seen int64
}

func (v *view) rank(h head, plan []termLists, scorer *index.Scorer, top *index.Top) error {
	it := make([]termStream, len(plan))
	total := 0
	for _, l := range plan {
		total += len(l.lists)
	}
	all := make(streams, 0, total)
	for i, l := range plan {
		start := len(all)
		for _, list := range l.lists {
			all = append(all, list.cursor(v, h.p))
		}
		it[i].ss = all[start:len(all):len(all)]
	}
	if e := v.startStreams(all); e != nil {
		return e
	}
	for i := range it {
		it[i].key = it[i].ss.first()
	}
	// Count distinct resolved candidates once, before predicate and cursor
	// filtering. Publish at most one counter update per partition.
	var candidates uint64
	if m := v.s.metrics; m != nil {
		defer func() { m.candidates.Add(float64(candidates)) }()
	}
	current := make(map[string]index.Posting, len(plan))
	for {
		if e := v.ctx.Err(); e != nil {
			return e
		}
		var id string
		for i := range it {
			if key := it[i].key; key != "" && (id == "" || key < id) {
				id = key
			}
		}
		if id == "" {
			break
		}
		clear(current)
		var version uint64
		var length uint32
		for i := range it {
			t := &it[i]
			if t.key != id {
				continue
			}
			b, e := t.ss.take(id)
			if e != nil {
				return e
			}
			t.key = t.ss.first()
			p, e := v.s.posting(id, h.p, b)
			if e != nil {
				return e
			}
			if p.Removed {
				continue
			}
			if version != 0 && (version != p.Version || length != p.Length) {
				return corrupt
			}
			if uint64(p.Length) > h.length {
				return corrupt
			}
			version, length = p.Version, p.Length
			current[plan[i].term] = p
			t.seen++
		}
		if len(current) == 0 {
			continue
		}
		candidates++
		score, matched, e := scorer.Score(current)
		if e != nil {
			return e
		}
		if matched {
			top.Add(index.Hit{ID: id, Version: version, Score: score})
		}
	}
	for i, t := range it {
		if t.seen != plan[i].freq {
			return corrupt
		}
	}
	return nil
}
