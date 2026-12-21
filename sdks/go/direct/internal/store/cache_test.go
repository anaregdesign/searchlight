package store

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Replacing all 32 documents makes the same IDs advance in lockstep
// across five runs. Each list barely exceeds the 256-byte inline limit.
func TestSearchGroupsSmallPostingListsWithoutRefetch(t *testing.T) {
	s := newTestStore(t, 1)
	var terms []string
	for i := range 32 {
		terms = append(terms, fmt.Sprintf("w%02d", i))
	}
	text := strings.Join(terms, " ")
	for version := uint64(1); version <= 5; version++ {
		var docs []index.Document
		for i := range 32 {
			docs = append(docs, putDoc(fmt.Sprintf("d%03d", i), version, text))
		}
		writeDocs(t, s, docs...)
	}
	q := queryFor(t, text)
	m := s.kv.(*memorySpace)
	calls, blocks := 0, 0
	var peak uint64
	m.onBlocks = func(keys [][]byte) error {
		calls++
		blocks += len(keys)
		peak = max(peak, s.Stats()["cache_bytes"])
		if len(keys) > maxGroup {
			t.Fatalf("oversized read group: %d", len(keys))
		}
		return nil
	}
	p := hitsFor(t, s, q)
	if len(p.Hits) != 32 || p.Hits[0].Version != 5 {
		t.Fatal(p)
	}
	t.Logf("%d block calls for %d blocks", calls, blocks)
	// Five lexicons in one call, then 160 posting blocks in four.
	if calls > 5 || blocks != 165 {
		t.Fatalf("%d block calls, %d blocks", calls, blocks)
	}
	if peak == 0 || peak > cacheBudget || s.Stats()["cache_bytes"] < peak || s.Stats()["cache_bytes"] > cacheBudget {
		t.Fatal("cache accounting", peak, s.Stats())
	}
	calls = 0
	if p := hitsFor(t, s, q); len(p.Hits) != 32 || calls != 0 {
		t.Fatal("refetched warmed roots or postings", calls)
	}
	// A new Store must read and verify the same pages from scratch.
	s, err := open(t.Context(), m, s.Config(), false)
	if err != nil {
		t.Fatal(err)
	}
	m.onBlocks = func(keys [][]byte) error {
		calls++
		if calls == 2 {
			return sdk.ErrUnavailable
		}
		return nil
	}
	if _, e := s.Search(t.Context(), q); !errors.Is(e, sdk.ErrUnavailable) || calls != 2 || s.Stats()["cache_bytes"] > cacheBudget {
		t.Fatal("failed cold read", e, s.Stats())
	}
}

// Test cold misses, recency updates, and re-seeking an evicted page under
// the same identity. No storage record is mutable after it is fetched.
func TestBlockCacheByteBudgetAndEviction(t *testing.T) {
	s := newTestStore(t, 1)
	m := s.kv.(*memorySpace)
	v := s.view(t.Context())
	var first, second location
	for i := range 130 {
		at := location{p: 1, run: 1, ptr: ref{kind: documents, ordinal: uint32(i)}}
		key := at.ptr.key(at.p, at.run)
		n := node{}
		if ok, e := n.add("d", make([]byte, maxBlock-100)); !ok || e != nil {
			t.Fatal(e)
		}
		buf := append([]byte{format}, key...)
		buf = putData(binary.AppendUvarint(buf, n.count), n.body)
		at.ptr.digest = sha256.Sum256(buf)
		m.data[string(key)] = &sdk.Record{Key: key, Value: buf, Revision: []byte{1}}
		if _, e := v.page(at); e != nil {
			t.Fatal(e)
		}
		switch i {
		case 0:
			first = at
		case 1:
			second = at
		case 120:
			if _, e := v.page(first); e != nil {
				t.Fatal(e)
			}
		}
		if s.Stats()["cache_bytes"] > cacheBudget {
			t.Fatal("byte budget exceeded")
		}
	}
	if s.pages.get(first) == nil || s.pages.get(second) != nil {
		t.Fatal("wrong eviction")
	}
	if _, e := v.page(second); e != nil {
		t.Fatal(e)
	}
	v.release()
	stats := s.Stats()
	if stats["cache_bytes"] == 0 || stats["cache_bytes"] > cacheBudget || stats["cache_hits_total"] != 1 || stats["cache_misses_total"] != 131 {
		t.Fatal(stats)
	}
}

func TestSharedCacheKeepsHeadsAuthoritative(t *testing.T) {
	s, kv := workload(t, 8)
	for i := range 6 {
		writeDocs(t, s, corpus(32*i, 32, 1)...)
	}
	q := queryFor(t, "article0123")
	kv.resetCounts()
	before := s.Stats()
	cold := hitsFor(t, s, q)
	stats := s.Stats()
	if len(cold.Hits) != 1 || kv.calls != 2 || kv.blocks != 48 || stats["cache_misses_total"]-before["cache_misses_total"] != 48 {
		t.Fatal("expected one head and one grouped lexicon read", kv.calls, kv.blocks, cold, before, stats)
	}
	kv.resetCounts()
	warm := hitsFor(t, s, q)
	if !reflect.DeepEqual(warm, cold) || kv.calls != 1 || kv.blocks != 0 || s.Stats()["cache_misses_total"] != stats["cache_misses_total"] {
		t.Fatal("expected exactly one fresh head read", kv.calls, kv.blocks, warm, s.Stats())
	}
	// Another server publishes into the same Keyspace. Only the new
	// lexicon is fetched. The obsolete posting is masked immediately.
	other, err := registered(t.Context(), kv, s.Config(), false, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	writeDocs(t, other, deleteDoc("article0123", 2))
	kv.resetCounts()
	if page := hitsFor(t, s, q); len(page.Hits) != 0 || kv.calls != 2 || kv.blocks != 1 {
		t.Fatal("wrong cut or refetched unchanged roots", page, kv.calls, kv.blocks)
	}
	q.Generations = cold.Generations
	if _, err = s.Search(t.Context(), q); !errors.Is(err, index.ErrStale) {
		t.Fatal("accepted a retired cursor", err)
	}
}

func TestImpossibleConjunctionSkipsOnlyUnneededPostingReads(t *testing.T) {
	s := newTestStore(t, 1)
	writeDocs(t, s, corpus(0, 32, 1)...)
	m := s.kv.(*memorySpace)
	reads := 0
	m.onBlocks = func(keys [][]byte) error {
		for _, key := range keys {
			if key[10] == postings {
				reads++
				return sdk.ErrUnavailable
			}
		}
		return nil
	}
	q := queryFor(t, "searchlight nosuchroute")
	for _, mode := range []index.Mode{index.All, index.Phrase} {
		q.Mode = mode
		if page := hitsFor(t, s, q); len(page.Hits) != 0 || reads != 0 {
			t.Fatal(page, reads)
		}
	}
	q.Mode = index.Any
	if _, err := s.Search(t.Context(), q); !errors.Is(err, sdk.ErrUnavailable) || reads != 1 {
		t.Fatal("required posting read suppressed", err, reads)
	}
}

func TestSharedCacheIsolationAndCancellation(t *testing.T) {
	s := newTestStore(t, 1)
	writeDocs(t, s, putDoc("x", 1, "one"))
	h := oneHead(t, s)
	at := location{1, h.runs[0].run, h.runs[0].docs}
	if d, e := s.Get(t.Context(), "x"); e != nil || d.Fields["body"] != "one" {
		t.Fatal(d, e)
	}
	// Simulate reuse of a backend response buffer. Verified pages own
	// their bytes and a changed digest must miss, even at the same key.
	m := s.kv.(*memorySpace)
	raw := m.data[string(at.ptr.key(at.p, at.run))].Value
	raw[len(raw)-1] ^= 1
	if d, e := s.Get(t.Context(), "x"); e != nil || d.Fields["body"] != "one" {
		t.Fatal("retained backend bytes", d, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	v := s.view(ctx)
	defer v.release()
	changed := at
	changed.ptr.digest[0] ^= 1
	if _, e := v.page(changed); !errors.Is(e, index.ErrCorrupt) {
		t.Fatal("wrong digest hit", e)
	}
	if _, e := v.page(at); e != nil {
		t.Fatal(e)
	}
	cancel()
	if _, e := v.page(at); !errors.Is(e, context.Canceled) {
		t.Fatal("served canceled hot read", e)
	}
	if e := v.fetch([]location{at}); !errors.Is(e, context.Canceled) {
		t.Fatal("served canceled prefetch", e)
	}
}

func TestConcurrentCacheFill(t *testing.T) {
	s := newTestStore(t, 1)
	writeDocs(t, s, putDoc("x", 1, "one"))
	q := queryFor(t, "one")
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			for range 30 {
				if p, e := s.Search(t.Context(), q); e != nil || len(p.Hits) != 1 {
					t.Errorf("shared query: %+v %v", p, e)
					return
				}
			}
		})
	}
	wg.Wait()
	if s.pages.lru.Len() != 1 || s.pages.used != s.pages.lru.Front().Value.(*page).charge {
		t.Fatal("charged the same identity twice")
	}
}

func TestWriteGroupsHeadAllocatorAndDocumentReads(t *testing.T) {
	s, kv := workload(t, 8)
	writeDocs(t, s, corpus(0, 32, 1)...)
	kv.resetCounts()
	writeDocs(t, s, corpus(0, 32, 2)...)
	// One head read, one grouped document read, one independent
	// allocator read. No incidental conflicts or extra block charges.
	if kv.calls-kv.applies != 3 || kv.blocks != 8 || s.Stats()["blocks_read_total"] != 8 || kv.applies != 3*8+1 {
		t.Fatal(kv.calls, kv.blocks, kv.applies)
	}
}

func TestWriteRetriesChangedAllocatorRevision(t *testing.T) {
	s := newTestStore(t, 1)
	m := s.kv.(*memorySpace)
	m.before = func(req *sdk.ApplyRequest) error {
		if !mutates(req, allocatorTag) {
			t.Fatal("expected a reservation")
		}
		m.before = nil
		_, e := s.reserve(t.Context(), head{p: 1})
		return e
	}
	writeDocs(t, s, putDoc("a", 1, "hello"))
	h := oneHead(t, s)
	if s.Stats()["write_conflicts_total"] != 1 || h.gen != 1 || len(h.runs) != 1 || h.runs[0].run != 2 {
		t.Fatal("reused stale reservation", h)
	}
}
