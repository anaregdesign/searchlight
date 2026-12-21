package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func putDoc(id string, v uint64, text string) index.Document {
	return index.Document{ID: id, Version: v, Fields: map[string]string{"body": text}}
}
func deleteDoc(id string, v uint64) index.Document {
	return index.Document{ID: id, Version: v, Deleted: true}
}

func writeDocs(t *testing.T, s *Store, docs ...index.Document) {
	t.Helper()
	if err := s.Write(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
}

func queryFor(t *testing.T, text string) index.Query {
	t.Helper()
	a, e := index.Analyze(text)
	if e != nil {
		t.Fatal(e)
	}
	return index.Query{Atoms: a, Limit: 100}
}

func hitsFor(t *testing.T, s *Store, q index.Query) index.Page {
	t.Helper()
	r, e := s.Search(t.Context(), q)
	if e != nil {
		t.Fatal(e)
	}
	return r
}

func oneHead(t *testing.T, s *Store) head {
	t.Helper()
	hs, e := s.heads(t.Context(), []byte{1})
	if e != nil {
		t.Fatal(e)
	}
	return hs[0]
}

func TestInitializeOnceRejectForeignIncompatibleOrExhaustedState(t *testing.T) {
	ctx := t.Context()
	s := newTestStore(t, 16)
	m := s.kv.(*memorySpace)
	if m.maxOps != 66 || len(s.Config().Epoch) != 16 {
		t.Fatal("initial control records")
	}
	c := s.Config()
	c.Epoch = nil
	again, e := open(ctx, m, c, true)
	if e != nil || !reflect.DeepEqual(again.Config(), s.Config()) {
		t.Fatal("reopen", e)
	}
	again.cfg.Fields[0] = "different"
	if !errors.Is(again.Ready(ctx), index.ErrStale) {
		t.Fatal("incompatible schema served")
	}
	c.Epoch = bytes.Repeat([]byte{1}, 16)
	if _, e = open(ctx, m, c, false); !errors.Is(e, index.ErrStale) {
		t.Fatal(e)
	}
	m.emptyFirst = true
	k := string([]byte{partition("x", 16), allocatorTag})
	m.data[k].Value = binary.BigEndian.AppendUint64(nil, math.MaxUint64)
	if e = s.Write(ctx, []index.Document{putDoc("x", 1, "hello")}); !errors.Is(e, index.ErrLimit) {
		t.Fatal(e)
	}
	delete(m.data, string([]byte{4, headTag}))
	if !errors.Is(s.Ready(ctx), index.ErrCorrupt) {
		t.Fatal("missing head")
	}
	delete(m.data, string(manifestKey))
	if _, e = open(ctx, m, c, true); !errors.Is(e, index.ErrCorrupt) || m.data[string(manifestKey)] != nil {
		t.Fatal("foreign namespace", e)
	}
}

func TestWholeIndexBM25ReplacementDeletionAndReopen(t *testing.T) {
	for _, count := range []int{1, 2, 16} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			ctx := t.Context()
			s := newTestStore(t, count)
			q := queryFor(t, "GO")
			a, b, c := putDoc("a", 1, "猫 go go"), putDoc("b", 1, "go 赤"), putDoc("c", 1, "犬")
			writeDocs(t, s, a, b, c)
			first := hitsFor(t, s, q)
			want := []index.Hit{{ID: "a", Version: 1, Score: 566579717}, {ID: "b", Version: 1, Score: 470003629}}
			if !slices.Equal(first.Hits, want) {
				t.Fatal(first)
			}
			writeDocs(t, s, b, a, c)
			if !reflect.DeepEqual(first, hitsFor(t, s, q)) {
				t.Fatal("identical replay changed view")
			}
			writeDocs(t, s, putDoc("a", 2, "猫"))
			if got := hitsFor(t, s, q); !slices.Equal(got.Hits, []index.Hit{{ID: "b", Version: 1, Score: 814273342}}) {
				t.Fatal(got)
			}
			writeDocs(t, s, deleteDoc("c", 2))
			if got := hitsFor(t, s, q); !slices.Equal(got.Hits, []index.Hit{{ID: "b", Version: 1, Score: 609969519}}) {
				t.Fatal(got)
			}
			reopened, e := open(ctx, s.kv, s.Config(), false)
			if e != nil {
				t.Fatal(e)
			}
			if doc, e := reopened.Get(ctx, "c"); e != nil || !doc.Deleted || doc.Version != 2 {
				t.Fatal(doc, e)
			}
			if e = reopened.Write(ctx, []index.Document{putDoc("b", 2, "lost"), c}); !errors.Is(e, index.ErrStale) {
				t.Fatal(e)
			}
			if doc, e := reopened.Get(ctx, "b"); e != nil || !maps.Equal(doc.Fields, b.Fields) || doc.Version != 1 {
				t.Fatal(doc, e)
			}
			b.Fields = map[string]string{"title": b.Fields["body"]}
			if e = reopened.Write(ctx, []index.Document{b}); !errors.Is(e, index.ErrExists) {
				t.Fatal(e)
			}
			q.Generations = first.Generations
			if _, e = reopened.Search(ctx, q); !errors.Is(e, index.ErrStale) {
				t.Fatal(e)
			}
		})
	}
}

func TestPackedTreesWithOversizeTargetDocumentAndLongPostingList(t *testing.T) {
	s := newTestStore(t, 1)
	var text strings.Builder
	for i := range 6000 {
		fmt.Fprintf(&text, "w%04d ", i)
	}
	text.WriteString(strings.Repeat(" ", (48<<10)-text.Len()))
	rare := putDoc("r", 1, text.String())
	full := strings.Repeat("猫", 8192)
	docs := []index.Document{rare}
	for i := range 31 {
		docs = append(docs, putDoc(fmt.Sprintf("d%03d", i), 1, full))
	}
	writeDocs(t, s, docs...)
	h := oneHead(t, s)
	r := h.runs[0]
	if r.terms.kind != directory || r.docs.kind != directory {
		t.Fatal("expected trees")
	}
	if s.kv.(*memorySpace).maxOps != 98 {
		t.Fatal("did not exercise a full staging group")
	}
	if d, e := s.Get(t.Context(), "r"); e != nil || !maps.Equal(d.Fields, rare.Fields) {
		t.Fatal("original bytes", e)
	}
	m := s.kv.(*memorySpace)
	m.onBlocks = func(keys [][]byte) error {
		for _, k := range keys {
			if k[10] == postings || k[10] == documents {
				t.Fatalf("unrelated large list or document fetched: %x", k)
			}
		}
		return nil
	}
	if p := hitsFor(t, s, queryFor(t, "w5999")); len(p.Hits) != 1 || p.Hits[0].ID != "r" {
		t.Fatal(p)
	}
	m.onBlocks = nil
	if p := hitsFor(t, s, queryFor(t, "猫猫猫")); len(p.Hits) != 31 || p.Hits[0].ID != "d000" {
		t.Fatal(p)
	}
	if err := s.Write(t.Context(), []index.Document{putDoc("r", 2, full+"猫")}); !errors.Is(err, index.ErrLimit) {
		t.Fatal(err)
	}
	writeDocs(t, s, putDoc("r", 2, "猫"), deleteDoc("d015", 2))
	if e := s.view(t.Context()).merge(oneHead(t, s), 0, 2); e != nil {
		t.Fatal(e)
	}
	if p := hitsFor(t, s, queryFor(t, "猫")); len(p.Hits) != 31 {
		t.Fatal(p)
	}
	if p := hitsFor(t, s, queryFor(t, "w5999")); len(p.Hits) != 0 {
		t.Fatal(p)
	}
}

func TestZeroDeltaRemovalNonPrefixMergeAndStableCursor(t *testing.T) {
	s := newTestStore(t, 1)
	ctx := t.Context()
	writeDocs(t, s, putDoc("a", 1, "go"), putDoc("A", 1, "go"), putDoc("b", 1, "go"))
	writeDocs(t, s, deleteDoc("b", 2), putDoc("c", 1, "go"))
	writeDocs(t, s, putDoc("a", 2, "go"), deleteDoc("unseen", 7))
	q := queryFor(t, "go")
	q.Limit = 1
	p := hitsFor(t, s, q)
	if !p.More || p.Hits[0].ID != "A" {
		t.Fatal(p)
	}
	if e := s.view(ctx).merge(oneHead(t, s), 1, 3); e != nil {
		t.Fatal(e)
	}
	q.After = &p.Hits[0]
	q.Generations = p.Generations
	p = hitsFor(t, s, q)
	if !p.More || p.Hits[0].ID != "a" || p.Hits[0].Version != 2 {
		t.Fatal(p)
	}
	q.After = &p.Hits[0]
	if e := s.view(ctx).merge(oneHead(t, s), 0, 2); e != nil {
		t.Fatal(e)
	}
	p = hitsFor(t, s, q)
	if p.More || p.Hits[0].ID != "c" {
		t.Fatal(p)
	}
	var count int
	if e := s.Walk(ctx, func(doc index.Document) error { count++; return nil }); e != nil || count != 5 {
		t.Fatal(e, count)
	}
	if e := s.Write(ctx, []index.Document{putDoc("unseen", 6, "go")}); !errors.Is(e, index.ErrStale) {
		t.Fatal(e)
	}
	if e := s.Maintain(ctx); e != nil {
		t.Fatal(e)
	}
}

func TestRunPressureAndBoundedMaintenance(t *testing.T) {
	s := newTestStore(t, 1)
	for i := range maxRuns {
		writeDocs(t, s, putDoc("a", uint64(i+1), "go"))
	}
	next := putDoc("a", 33, "go home")
	if e := s.Write(t.Context(), []index.Document{next}); !errors.Is(e, index.ErrLimit) {
		t.Fatal(e)
	}
	if e := s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	if len(oneHead(t, s).runs) >= 8 {
		t.Fatal("missing merge")
	}
	writeDocs(t, s, next)
	if p := hitsFor(t, s, queryFor(t, "go home")); len(p.Hits) != 1 || p.Hits[0].Version != 33 {
		t.Fatal(p)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := s.Search(ctx, queryFor(t, "go")); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if s.Stats()["hitch_calls_in_flight"] != 0 {
		t.Fatal("resource leak")
	}
}

func TestRolledBackAllocatorAfterOpen(t *testing.T) {
	s := newTestStore(t, 1)
	writeDocs(t, s, putDoc("x", 1, "one"))
	m := s.kv.(*memorySpace)
	m.data[string([]byte{1, allocatorTag})].Value = make([]byte, 8)
	m.before = func(*sdk.ApplyRequest) error {
		t.Fatal("attempted to reuse an allocated run")
		return nil
	}
	if err := s.Write(t.Context(), []index.Document{putDoc("y", 1, "two")}); !errors.Is(err, index.ErrCorrupt) {
		t.Fatal(err)
	}
}
