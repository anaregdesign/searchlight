package store

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// MaintenanceTopic has a single partition in each participating Keyspace.
const MaintenanceTopic = "searchlight-maintenance"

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
	after    map[string]index.Posting
	length   uint32
}

// Reuse validated incoming postings across publication attempts. The old
// state still comes from the heads observed by each individual attempt.
func (s *Store) analyze(doc index.Document) (change, error) {
	after, length, err := index.Index(s.cfg.Fields, doc)
	return change{doc: doc, after: after, length: length}, err
}

func (s *Store) Write(ctx context.Context, docs []index.Document) error {
	var ps []byte
	var incoming []change
	if e := s.metrics.phase("write_analysis", func() error {
		if e := index.ValidateBatch(s.cfg, docs); e != nil {
			return e
		}
		incoming = make([]change, len(docs))
		for i, doc := range docs {
			if e := ctx.Err(); e != nil {
				return e
			}
			c, e := s.analyze(doc)
			if e != nil {
				return e
			}
			incoming[i] = c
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
		e := s.view(ctx).write(ps, incoming)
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

func (v *view) write(ps []byte, incoming []change) error {
	defer v.release()
	// Only heads need a common read point. Including allocators in a
	// cross-shard read can leave validation intents on the very records
	// we need to reserve next. Each reservation checks its own revision.
	keys := make([][]byte, 0, len(ps)+1)
	for _, p := range ps {
		keys = append(keys, []byte{p, headTag})
	}
	if len(ps) == 1 {
		keys = append(keys, []byte{ps[0], allocatorTag})
	}
	rs, e := v.s.batch(v.ctx, keys)
	if e != nil {
		return e
	}
	hs, e := v.s.parseHeads(ps, rs[:len(ps)])
	if e != nil {
		return e
	}
	if len(hs) > 1 {
		// The newest document root is needed for every touched partition.
		// Older runs stay on demand for IDs absent in the latest run.
		var roots []location
		for _, h := range hs {
			if len(h.runs) == 0 {
				continue
			}
			r := h.runs[len(h.runs)-1]
			if r.docs.kind != 0 {
				roots = append(roots, location{h.p, r.run, r.docs})
			}
		}
		if e := v.fetch(roots); e != nil {
			return e
		}
	}
	changes := make(map[byte][]change)
	for _, c := range incoming {
		doc := c.doc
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
			c.old = old
			changes[p] = append(changes[p], c)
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
	allocators := rs[len(ps):]
	if len(ps) > 1 {
		for i, p := range ps {
			keys[i] = []byte{p, allocatorTag}
		}
		allocators, e = v.s.independent(v.ctx, keys)
		if e != nil {
			return e
		}
	}
	var a sdk.ApplyRequest
	for i, h := range hs {
		a.Checks = append(a.Checks, sdk.CheckRevision(h.key(), h.rev))
		if len(changes[h.p]) == 0 {
			continue
		}
		b, e := v.s.reserveFrom(v.ctx, h, allocators[i])
		if errors.Is(e, index.ErrAborted) {
			// A competing reservation changes no visible data. Refresh
			// just this allocator once on confirmed conflict, otherwise
			// two writers can consume all retries before publication.
			// Every original head check still guards the final Apply.
			v.s.stats.conflicts.Add(1)
			b, e = v.s.reserve(v.ctx, h)
		}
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
	// A changed batch has at least one head Put. One marker on its first
	// key shares the entire commit decision, even across shards. A merge
	// never enters this path. Do not retry an uncertain Apply without it.
	if v.s.notify {
		var revision uint64
		if v.s.topic != nil {
			revision = v.s.topic.Revision
		}
		a.Publications = []*sdk.Publication{{RoutingRevision: revision, TopicId: MaintenanceTopic, Key: a.Mutations[0].Key, Payload: v.s.marker()}}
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
			h.length += uint64(c.length)
		}
		for t, p := range c.after {
			_, present := before[t]
			rows = append(rows, row{t, doc.ID, Delta(present, true), encodePosting(p)})
		}
		for t := range before {
			if _, kept := c.after[t]; !kept {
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
