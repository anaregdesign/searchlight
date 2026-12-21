package store

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/index"
)

func (v *view) openTrees(p byte, runs []descriptor, kind byte) (streams, error) {
	var result streams
	var roots []location
	for _, r := range runs {
		ptr := r.docs
		if kind == lexicon {
			ptr = r.terms
		}
		if ptr.kind != 0 {
			result = append(result, v.tree(p, r.run, kind, ptr))
			roots = append(roots, location{p, r.run, ptr})
		}
	}
	if e := v.fetch(roots); e != nil {
		return nil, e
	}
	for i := range result {
		if e := result[i].seek("", false); e != nil {
			return nil, e
		}
	}
	return result, nil
}

// Walk is for operator-fenced rebuilds. The caller must discard staged
// output after any failure, including a changed head during traversal.
func (s *Store) Walk(ctx context.Context, yield func(index.Document) error) error {
	hs, e := s.heads(ctx, s.partitions())
	if e != nil {
		return e
	}
	v := s.view(ctx)
	for _, h := range hs {
		if e = v.walk(h, yield); e != nil {
			if errors.Is(e, restart) {
				return index.ErrAborted
			}
			return e
		}
	}
	end, e := s.heads(ctx, s.partitions())
	if e != nil {
		return e
	}
	for i, h := range hs {
		if !bytes.Equal(end[i].rev, h.rev) {
			return index.ErrAborted
		}
	}
	return nil
}

func (v *view) walk(h head, yield func(index.Document) error) error {
	ss, e := v.openTrees(h.p, h.runs, documents)
	if e != nil {
		return e
	}
	var live, retained, length uint64
	for id := ss.first(); id != ""; id = ss.first() {
		b, e := ss.take(id)
		if e != nil {
			return e
		}
		doc, e := v.s.document(id, h.p, b)
		if e != nil {
			return e
		}
		_, n, e := index.Index(v.s.cfg.Fields, doc)
		if e != nil {
			return corrupt
		}
		retained++
		if !doc.Deleted {
			live++
			length += uint64(n)
		}
		if e = yield(doc); e != nil {
			return e
		}
	}
	if h.live != live || h.retained != retained || h.length != length {
		return corrupt
	}
	return nil
}

// Choose four adjacent runs of similar generation width, favoring the
// oldest tie. Fall back to a prefix when no comparable group remains.
func mergeRange(runs []descriptor) (int, int) {
	if len(runs) == maxRuns {
		return 0, 4
	}
	for i := 0; i+4 <= len(runs); i++ {
		var low, high uint64 = math.MaxUint64, 0
		for _, r := range runs[i : i+4] {
			width := r.last - r.first + 1
			low = min(low, width)
			high = max(high, width)
		}
		if high-low <= low {
			return i, i + 4
		}
	}
	return 0, min(2, len(runs))
}

func (v *view) merge(h head, start, end int) error {
	runs := h.runs[start:end]
	keys := make([][]byte, len(runs))
	a := &sdk.ApplyRequest{}
	for i, r := range runs {
		keys[i] = stageKey(h.p, r.run)
	}
	rs, e := v.s.batch(v.ctx, keys)
	if e != nil {
		return e
	}
	for i, r := range runs {
		st, err := decodeStage(rs[i].GetValue())
		if err != nil || st.state != published || st.desc != r {
			// A second maintenance worker can have replaced these stages.
			hs, err := v.s.heads(v.ctx, []byte{h.p})
			if err != nil {
				return err
			}
			if !bytes.Equal(hs[0].rev, h.rev) {
				return restart
			}
			return corrupt
		}
		st.state = retired
		a.Checks = append(a.Checks, sdk.CheckRevision(keys[i], rs[i].Revision))
		a.Mutations = append(a.Mutations, sdk.PutMutation(keys[i], st.encode()))
	}
	b, e := v.s.reserve(v.ctx, h.p)
	if e != nil {
		return e
	}
	docRoot, e := v.mergeDocuments(b, runs)
	if e != nil {
		return e
	}
	termRoot, e := v.mergeTerms(b, runs, start == 0)
	if e != nil {
		return e
	}
	if e = b.seal(runs[0].first, runs[len(runs)-1].last, termRoot, docRoot); e != nil {
		return e
	}
	// Concurrent appends leave the input interval intact. Reuse the sealed
	// output only after validating that precise interval against a fresh head.
	for range 3 {
		next := h
		next.runs = append(append(h.runs[:start:start], b.state.desc), h.runs[end:]...)
		req := &sdk.ApplyRequest{Checks: slices.Clone(a.Checks), Mutations: slices.Clone(a.Mutations)}
		req.Checks = append(req.Checks, sdk.CheckRevision(h.key(), h.rev))
		if err := b.publish(req, next); err != nil {
			return err
		}
		if _, e = v.s.apply(v.ctx, req); !errors.Is(e, index.ErrAborted) {
			return e
		}
		hs, err := v.s.heads(v.ctx, []byte{h.p})
		if err != nil {
			return err
		}
		h = hs[0]
		start = slices.Index(h.runs, runs[0])
		end = start + len(runs)
		if start < 0 || end > len(h.runs) || !slices.Equal(h.runs[start:end], runs) {
			return restart
		}
	}
	return index.ErrAborted
}

func (v *view) mergeDocuments(b *builder, runs []descriptor) (ref, error) {
	ss, e := v.openTrees(b.p, runs, documents)
	if e != nil {
		return ref{}, e
	}
	w := treeWriter{build: b, kind: documents}
	for id := ss.first(); id != ""; id = ss.first() {
		data, e := ss.take(id)
		if e != nil {
			return ref{}, e
		}
		if _, e = v.s.document(id, b.p, data); e != nil {
			return ref{}, e
		}
		if e = w.add(id, data); e != nil {
			return ref{}, e
		}
	}
	return w.finish()
}

func (v *view) mergeTerms(b *builder, runs []descriptor, prefix bool) (ref, error) {
	ss, e := v.openTrees(b.p, runs, lexicon)
	if e != nil {
		return ref{}, e
	}
	w := treeWriter{build: b, kind: lexicon}
	for t := ss.first(); t != ""; t = ss.first() {
		if !validTerm(t) {
			return ref{}, corrupt
		}
		data, e := v.mergeList(b, ss, t, prefix)
		if e != nil {
			return ref{}, e
		}
		if data != nil {
			if e = w.add(t, data); e != nil {
				return ref{}, e
			}
		}
	}
	return w.finish()
}

// Fold all signed changes but keep only the newest posting for each ID.
// A non-prefix must preserve even a zero-delta removal.
func (v *view) mergeList(b *builder, terms streams, t string, prefix bool) ([]byte, error) {
	var delta, live int64
	var ss streams
	for i := range terms {
		c := &terms[i]
		if c.key != t {
			continue
		}
		data, e := c.value()
		if e != nil {
			return nil, e
		}
		l, e := decodeList(c.run, data)
		if e != nil {
			return nil, e
		}
		delta += l.delta
		it, e := l.iter(v, b.p)
		if e != nil {
			return nil, e
		}
		ss = append(ss, it)
		if e = c.next(); e != nil {
			return nil, e
		}
	}
	w := treeWriter{build: b, kind: postings}
	for id := ss.first(); id != ""; id = ss.first() {
		data, e := ss.take(id)
		if e != nil {
			return nil, e
		}
		post, e := v.s.posting(id, b.p, data)
		if e != nil {
			return nil, e
		}
		if post.Removed && prefix {
			continue
		}
		if !post.Removed {
			live++
		}
		if e = w.add(id, data); e != nil {
			return nil, e
		}
	}
	if prefix && live != delta || delta > math.MaxUint32 || delta < -math.MaxUint32 {
		return nil, corrupt
	}
	return w.finishList(delta)
}
