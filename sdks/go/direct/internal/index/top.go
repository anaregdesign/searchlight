package index

import (
	"cmp"
	"container/heap"
	"slices"
	"strings"
)

func order(a, b Hit) int {
	if c := cmp.Compare(b.Score, a.Score); c != 0 {
		return c
	}
	return strings.Compare(a.ID, b.ID)
}

// Place the worst retained hit at the root, leaving an extra slot for lookahead.
type hitHeap []Hit

func (h hitHeap) Len() int           { return len(h) }
func (h hitHeap) Less(i, j int) bool { return order(h[i], h[j]) > 0 }
func (h hitHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *hitHeap) Push(x any)        { *h = append(*h, x.(Hit)) }
func (h *hitHeap) Pop() any          { n := len(*h) - 1; x := (*h)[n]; *h = (*h)[:n]; return x }

type Top struct {
	limit int
	after *Hit
	hits  hitHeap
}

func NewTop(q Query) *Top {
	return &Top{limit: q.Limit, after: q.After, hits: make(hitHeap, 0, q.Limit+1)}
}
func (t *Top) Add(h Hit) {
	if t.after != nil && order(h, *t.after) <= 0 {
		return
	}
	if len(t.hits) <= t.limit {
		heap.Push(&t.hits, h)
		return
	}
	if order(h, t.hits[0]) < 0 {
		t.hits[0] = h
		heap.Fix(&t.hits, 0)
	}
}
func (t *Top) Page(generations []uint64) Page {
	hits := slices.Clone(t.hits)
	slices.SortFunc(hits, order)
	return Page{Hits: hits[:min(t.limit, len(hits))], More: len(hits) > t.limit, Generations: generations}
}
