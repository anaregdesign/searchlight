package store

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/index"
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
	if peak == 0 || peak > 8<<20 || s.Stats()["cache_bytes"] != 0 {
		t.Fatal("cache accounting", peak, s.Stats())
	}
	calls = 0
	m.onBlocks = func(keys [][]byte) error {
		calls++
		if calls == 2 {
			return sdk.ErrUnavailable
		}
		return nil
	}
	if _, e := s.Search(t.Context(), q); !errors.Is(e, sdk.ErrUnavailable) || s.Stats()["cache_bytes"] != 0 {
		t.Fatal("failed read leaked cache", e, s.Stats())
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
	if v.cache[first] == nil || v.cache[second] != nil {
		t.Fatal("wrong eviction")
	}
	if _, e := v.page(second); e != nil {
		t.Fatal(e)
	}
	v.release()
	stats := s.Stats()
	if stats["cache_bytes"] != 0 || stats["cache_hits_total"] != 1 || stats["cache_misses_total"] != 131 {
		t.Fatal(stats)
	}
}
