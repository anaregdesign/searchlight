package store

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/index"
)

func mutates(a *sdk.ApplyRequest, tag byte) bool {
	for _, m := range a.Mutations {
		if len(m.Key) > 1 && m.Key[1] == tag {
			return true
		}
	}
	return false
}

func TestEveryInterruptedApplyIsInvisibleOrWhole(t *testing.T) {
	for _, after := range []bool{false, true} {
		for n := 1; n <= 4; n++ {
			t.Run(fmt.Sprintf("after=%v/step=%d", after, n), func(t *testing.T) {
				s := newTestStore(t, 1)
				m := s.kv.(*memorySpace)
				steps := 0
				fail := func(*sdk.ApplyRequest) error {
					steps++
					if steps == n {
						return sdk.ErrUnknownCommit
					}
					return nil
				}
				if after {
					m.after = fail
				} else {
					m.before = fail
				}
				doc := putDoc("x", 1, "東京駅")
				err := s.Write(t.Context(), []index.Document{doc})
				// A lost staging response can be certified by reading the
				// progress record and matching the exact persisted bytes.
				if (err == nil) != (after && n == 2) {
					t.Fatal("outcome", err)
				}
				if n == 4 && !errors.Is(err, index.ErrUnknown) {
					t.Fatal("missing unknown outcome", err)
				}
				m.before, m.after = nil, nil
				q := queryFor(t, "京")
				p := hitsFor(t, s, q)
				if (len(p.Hits) == 1) != (after && (n == 2 || n == 4)) {
					t.Fatal("partial visibility", p)
				}
				again, e := open(t.Context(), m, s.Config(), false)
				if e != nil {
					t.Fatal(e)
				}
				writeDocs(t, again, doc)
				if h := oneHead(t, s); h.gen != 1 || h.length != 3 || h.live != 1 {
					t.Fatal(h)
				}
				if after && n == 1 {
					st, e := decodeStage(m.data[string(stageKey(1, 1))].Value)
					if e != nil || st.state != building || st.progress != 0 {
						t.Fatal("unconfirmed ownership", st, e)
					}
				}
			})
		}
	}
}

func TestCompetingPublicationsIncludeNoOpMembers(t *testing.T) {
	s := newTestStore(t, 2)
	a, b := putDoc("a", 1, "old"), putDoc("b", 1, "old")
	if partition("a", 2) == partition("b", 2) {
		t.Fatal("fixture")
	}
	writeDocs(t, s, a, b)
	m := s.kv.(*memorySpace)
	m.before = func(req *sdk.ApplyRequest) error {
		if mutates(req, headTag) {
			m.before = nil
			writeDocs(t, s, putDoc("b", 2, "other"))
		}
		return nil
	}
	err := s.Write(t.Context(), []index.Document{putDoc("a", 2, "new"), b})
	if !errors.Is(err, index.ErrStale) {
		t.Fatal(err)
	}
	if d, e := s.Get(t.Context(), "a"); e != nil || d.Version != 1 {
		t.Fatal("partial write", d, e)
	}
}

func TestRaceOnSameVersionAndCrossPartitionVisibility(t *testing.T) {
	s := newTestStore(t, 2)
	m := s.kv.(*memorySpace)
	var count atomic.Int32
	release := make(chan struct{})
	m.before = func(a *sdk.ApplyRequest) error {
		if mutates(a, headTag) {
			switch count.Add(1) {
			case 1:
				<-release
			case 2:
				close(release)
			}
		}
		return nil
	}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, text := range []string{"red", "blue"} {
		wg.Go(func() { errs <- s.Write(t.Context(), []index.Document{putDoc("a", 1, text), putDoc("b", 1, text)}) })
	}
	wg.Wait()
	first, second := <-errs, <-errs
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, index.ErrExists) {
		t.Fatal(first, second)
	}
	for _, term := range []string{"red", "blue"} {
		n := len(hitsFor(t, s, queryFor(t, term)).Hits)
		if n != 0 && n != 2 {
			t.Fatalf("partial results: %d", n)
		}
	}
}

func TestReclaimedReadRestartsAndCorruptionFailsClosed(t *testing.T) {
	s := newTestStore(t, 1)
	for i := range 8 {
		writeDocs(t, s, putDoc(fmt.Sprint(i), 1, "hello"))
	}
	m := s.kv.(*memorySpace)
	m.onBlocks = func(_ [][]byte) error {
		m.onBlocks = nil
		return s.Maintain(t.Context())
	}
	q := queryFor(t, "hello")
	if p := hitsFor(t, s, q); len(p.Hits) != 8 {
		t.Fatal(p)
	}
	m.onBlocks = func(_ [][]byte) error { return sdk.ErrUnavailable }
	if p, e := s.Search(t.Context(), q); !errors.Is(e, sdk.ErrUnavailable) || p.Hits != nil {
		t.Fatal(p, e)
	}
	m.onBlocks = nil
	h := oneHead(t, s)
	r := h.runs[0]
	key := string(r.terms.key(h.p, r.run))
	m.data[key].Value[0] ^= 1
	if p, e := s.Search(t.Context(), q); !errors.Is(e, index.ErrCorrupt) || len(p.Hits) != 0 {
		t.Fatal(p, e)
	}
	delete(m.data, key)
	if p, e := s.Search(t.Context(), q); !errors.Is(e, index.ErrCorrupt) || len(p.Hits) != 0 {
		t.Fatal(p, e)
	}
}

func TestMergeRevalidatesAppendedTail(t *testing.T) {
	s := newTestStore(t, 1)
	for i := range 8 {
		writeDocs(t, s, putDoc("a", uint64(i+1), "one"))
	}
	m := s.kv.(*memorySpace)
	m.before = func(req *sdk.ApplyRequest) error {
		if mutates(req, headTag) {
			m.before = nil
			writeDocs(t, s, putDoc("a", 9, "two"))
		}
		return nil
	}
	if e := s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	if h := oneHead(t, s); h.gen != 9 || len(h.runs) != 6 || h.runs[0].run != 9 || h.runs[5].run != 10 {
		t.Fatal(h)
	}
	if p := hitsFor(t, s, queryFor(t, "two")); len(p.Hits) != 1 || p.Hits[0].Version != 9 {
		t.Fatal(p)
	}
}

func TestRevokeBoundsLateWritesAndInterruptedCleanup(t *testing.T) {
	s := newTestStore(t, 1)
	m := s.kv.(*memorySpace)
	m.emptyFirst = true
	b, e := s.reserve(t.Context(), 1)
	if e != nil {
		t.Fatal(e)
	}
	data := make([]byte, maxBlock)
	for i := range maxGroup + 1 {
		if e = b.queue(ref{kind: postings, ordinal: uint32(i)}.key(1, b.run), data); e != nil {
			t.Fatal(e)
		}
	}
	if e = b.flush(); e != nil {
		t.Fatal(e)
	}
	if m.maxOps != 98 {
		t.Fatal("group budget", m.maxOps)
	}
	if e = s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	stale := s.idle[string(b.key)]
	stale.since = time.Now().Add(-11 * time.Minute)
	s.idle[string(b.key)] = stale
	if e = s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	if e = b.queue(ref{kind: postings, ordinal: 100}.key(1, b.run), data); e != nil {
		t.Fatal(e)
	}
	if e = b.flush(); !errors.Is(e, index.ErrAborted) {
		t.Fatal("late block accepted", e)
	}
	m.after = func(a *sdk.ApplyRequest) error {
		if mutates(a, blockTag) {
			return sdk.ErrUnknownCommit
		}
		return nil
	}
	if e = s.Maintain(t.Context()); !errors.Is(e, sdk.ErrUnknownCommit) {
		t.Fatal(e)
	}
	m.after = nil
	if e = s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	for k := range m.data {
		if k == string(b.key) || bytes.HasPrefix([]byte(k), blockPrefix(1, b.run)) {
			t.Fatal("unreclaimed block")
		}
	}
}

func TestObservationBoundDoesNotStarveAbandonedStages(t *testing.T) {
	s := newTestStore(t, 1)
	m := s.kv.(*memorySpace)
	for i := range 4097 {
		k := stageKey(1, uint64(i+1))
		m.data[string(k)] = &sdk.Record{Key: k, Revision: []byte("v1"), Value: stage{state: building}.encode()}
	}
	for range 2 {
		if e := s.Maintain(t.Context()); e != nil {
			t.Fatal(e)
		}
	}
	if len(s.idle) != 4096 {
		t.Fatal(len(s.idle))
	}
	k := string(stageKey(1, 1))
	obs, ok := s.idle[k]
	if !ok {
		t.Fatal("oldest observation evicted")
	}
	obs.since = time.Now().Add(-11 * time.Minute)
	s.idle[k] = obs
	if e := s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	st, e := decodeStage(m.data[k].Value)
	if e != nil || st.state != retired {
		t.Fatal(st, e)
	}
	if e = s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	if m.data[k] != nil || s.idle[string(stageKey(1, 4097))].revision != "v1" {
		t.Fatal("no progress past cap")
	}
}
