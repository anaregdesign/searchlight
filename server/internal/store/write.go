package store

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/index"
)

// Delta counts changes in document membership, independent of term frequency.
func Delta(before, after bool) int64 {
	switch {
	case before == after:
		return 0
	case after:
		return 1
	default:
		return -1
	}
}

type change struct {
	old, doc index.Document
}

func (s *Store) Write(ctx context.Context, docs []index.Document) error {
	var ps []byte
	if e := s.metrics.phase("write_analysis", func() error {
		if e := index.ValidateBatch(s.cfg, docs); e != nil {
			return e
		}
		for _, doc := range docs {
			if e := ctx.Err(); e != nil {
				return e
			}
			if _, _, e := index.Index(s.cfg.Fields, doc); e != nil {
				return e
			}
			p := partition(doc.ID, s.cfg.Partitions)
			if !slices.Contains(ps, p) {
				ps = append(ps, p)
			}
		}
		slices.Sort(ps)
		return nil
	}); e != nil {
		return e
	}
	for range 3 {
		e := s.view(ctx).write(ps, docs)
		// A lost private staging response cannot be a lost publication.
		if errors.Is(e, sdk.ErrUnknownCommit) && !errors.Is(e, index.ErrUnknown) {
			return sdk.ErrUnavailable
		}
		if !errors.Is(e, restart) && !errors.Is(e, index.ErrAborted) {
			return e
		}
		s.stats.conflicts.Add(1)
	}
	return index.ErrAborted
}

func (v *view) write(ps []byte, docs []index.Document) error {
	defer v.release()
	hs, e := v.s.heads(v.ctx, ps)
	if e != nil {
		return e
	}
	changes := make(map[byte][]change)
	for _, doc := range docs {
		p := partition(doc.ID, v.s.cfg.Partitions)
		i, _ := slices.BinarySearch(ps, p)
		old, e := v.get(hs[i], doc.ID)
		if e != nil && !errors.Is(e, index.ErrMissing) {
			return e
		}
		switch {
		case old.Version > doc.Version:
			v.s.stats.rejected.Add(1)
			return index.ErrStale
		case old.Version == doc.Version:
			if old.Deleted != doc.Deleted || !maps.Equal(old.Fields, doc.Fields) {
				return index.ErrExists
			}
		default:
			changes[p] = append(changes[p], change{old, doc})
		}
	}
	if len(changes) == 0 {
		return nil
	}
	// Avoid staging orphaned data in earlier partitions if a later
	// partition cannot accept a new run at the common read point.
	for _, h := range hs {
		if len(changes[h.p]) != 0 && (len(h.runs) >= maxRuns || h.gen == math.MaxUint64) {
			return index.ErrLimit
		}
	}
	var a sdk.ApplyRequest
	for _, h := range hs {
		a.Checks = append(a.Checks, sdk.CheckRevision(h.key(), h.rev))
		if len(changes[h.p]) == 0 {
			continue
		}
		b, e := v.s.reserve(v.ctx, h.p)
		if e != nil {
			return e
		}
		if e = v.s.metrics.phase("write_build", func() error { return b.buildWrite(&h, changes[h.p]) }); e != nil {
			return e
		}
		if err := b.publish(&a, h); err != nil {
			return err
		}
	}
	return v.s.metrics.phase("publish", func() error {
		_, e := v.s.apply(v.ctx, &a)
		if errors.Is(e, sdk.ErrUnknownCommit) || errors.Is(e, context.Canceled) || errors.Is(e, context.DeadlineExceeded) {
			v.s.stats.uncertain.Add(1)
			return errors.Join(index.ErrUnknown, e)
		}
		return e
	})
}

// Keep at most one compact encoded row per changed (term, ID).
// Sort once per bounded Write. Large merges use the streaming path.
type row struct {
	term, id string
	delta    int64
	data     []byte
}

func (b *builder) buildWrite(h *head, changes []change) error {
	slices.SortFunc(changes, func(a, b change) int { return strings.Compare(a.doc.ID, b.doc.ID) })
	docs := treeWriter{build: b, kind: documents}
	terms := treeWriter{build: b, kind: lexicon}
	var rows []row
	for _, c := range changes {
		if e := b.ctx.Err(); e != nil {
			return e
		}
		doc := c.doc
		if e := docs.add(doc.ID, encodeDocument(b.s.cfg.Fields, doc)); e != nil {
			return e
		}
		before, oldLen, e := index.Index(b.s.cfg.Fields, c.old)
		if e != nil {
			return corrupt
		}
		after, newLen, e := index.Index(b.s.cfg.Fields, doc)
		if e != nil {
			return e
		}
		if c.old.Version == 0 {
			if h.retained == math.MaxUint32 {
				return index.ErrLimit
			}
			h.retained++
		} else if !c.old.Deleted {
			if h.live == 0 || h.length < uint64(oldLen) {
				return corrupt
			}
			h.live--
			h.length -= uint64(oldLen)
		}
		if !doc.Deleted {
			h.live++
			h.length += uint64(newLen)
		}
		for t, p := range after {
			_, present := before[t]
			rows = append(rows, row{t, doc.ID, Delta(present, true), encodePosting(p)})
		}
		for t := range before {
			if _, kept := after[t]; !kept {
				rows = append(rows, row{t, doc.ID, Delta(true, false), []byte{0}})
			}
		}
	}
	if h.live > h.retained || h.length > 8192*h.live {
		return corrupt
	}
	slices.SortFunc(rows, func(a, b row) int {
		if x := strings.Compare(a.term, b.term); x != 0 {
			return x
		}
		return strings.Compare(a.id, b.id)
	})
	for len(rows) > 0 {
		t := rows[0].term
		list := treeWriter{build: b, kind: postings}
		var delta int64
		for len(rows) > 0 && rows[0].term == t {
			r := rows[0]
			delta += r.delta
			if e := list.add(r.id, r.data); e != nil {
				return e
			}
			rows = rows[1:]
		}
		value, e := list.finishList(delta)
		if e != nil {
			return e
		}
		if e = terms.add(t, value); e != nil {
			return e
		}
	}
	t, e := terms.finish()
	if e != nil {
		return e
	}
	d, e := docs.finish()
	if e != nil {
		return e
	}
	h.gen++
	if e = b.seal(h.gen, h.gen, t, d); e != nil {
		return e
	}
	h.runs = append(h.runs, b.state.desc)
	return nil
}
