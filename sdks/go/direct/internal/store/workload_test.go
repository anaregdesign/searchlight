package store

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Measure the adapter and SDK calls, excluding network, replication and storage
// latency. No timed path performs maintenance. Count physical block keys, including
// the four-byte history prefix.
type countedSpace struct {
	*memorySpace
	calls, blocks, applies int
}

func (m *countedSpace) BatchGet(ctx context.Context, r *sdk.BatchGetRequest) (*sdk.BatchGetResponse, error) {
	m.calls++
	return m.memorySpace.BatchGet(ctx, r)
}
func (m *countedSpace) BatchGetKeys(ctx context.Context, keys [][]byte) ([]*sdk.BatchGetResult, error) {
	m.calls++
	for _, key := range keys {
		if len(key) == 19 {
			m.blocks++
		}
	}
	return m.memorySpace.BatchGetKeys(ctx, keys)
}
func (m *countedSpace) Apply(ctx context.Context, r *sdk.ApplyRequest) (*sdk.ApplyResponse, error) {
	m.calls++
	m.applies++
	return m.memorySpace.Apply(ctx, r)
}

func (m *countedSpace) resetCounts() { m.calls = 0; m.blocks = 0; m.applies = 0 }
func (m *countedSpace) report(b *testing.B) {
	b.ReportMetric(float64(m.calls)/float64(b.N), "sdk_calls/op")
	b.ReportMetric(float64(m.blocks)/float64(b.N), "blocks/op")
	b.ReportMetric(float64(m.applies)/float64(b.N), "applies/op")
}

func corpus(offset, count int, version uint64) []index.Document {
	docs := make([]index.Document, count)
	for i := range docs {
		n := i + offset
		id := fmt.Sprintf("article%04d", n)
		title := []string{"東京駅 カフェ", "東京 京都", "北京大学", "서울역 도서관"}[n%4]
		body := fmt.Sprintf("Article %s Searchlight café Straße العربية नमस्ते edition%d", id, version)
		docs[i] = index.Document{ID: id, Version: version, Fields: map[string]string{"title": title, "body": body}}
	}
	return docs
}

func workload(b testing.TB, p int) (*Store, *countedSpace) {
	b.Helper()
	kv := &countedSpace{memorySpace: &memorySpace{data: map[string]*sdk.Record{}}}
	s, e := registered(b.Context(), kv, index.Config{Name: "articles", Fields: []string{"body", "title"}, Partitions: p}, true, false, nil)
	if e != nil {
		b.Fatal(e)
	}
	return s, kv
}

func BenchmarkStoreWorkload(b *testing.B) {
	for _, p := range []int{1, 8} {
		b.Run(fmt.Sprintf("p%d", p), func(b *testing.B) {
			s, kv := workload(b, p)
			for batch := range 6 {
				if e := s.Write(b.Context(), corpus(32*batch, 32, 1)); e != nil {
					b.Fatal(e)
				}
			}
			for _, tc := range []struct {
				name, text string
				mode       index.Mode
				hits       int
			}{
				{"common", "Searchlight", index.All, 20},
				{"rare", "article0123", index.All, 1},
				{"miss", "unlisted", index.All, 0},
				{"phrase", "東京駅 カフェ", index.Phrase, 20},
			} {
				b.Run(tc.name, func(b *testing.B) {
					atoms, e := index.Analyze(tc.text)
					if e != nil {
						b.Fatal(e)
					}
					q := index.Query{Atoms: atoms, Limit: 20, Mode: tc.mode}
					if _, e = s.Search(b.Context(), q); e != nil {
						b.Fatal(e)
					}
					kv.resetCounts()
					b.ReportAllocs()
					for b.Loop() {
						page, e := s.Search(b.Context(), q)
						if e != nil || len(page.Hits) != tc.hits {
							b.Fatalf("hits=%d err=%v", len(page.Hits), e)
						}
					}
					kv.report(b)
				})
			}
		})
	}
	for _, size := range []int{1, 32} {
		for _, replace := range []bool{false, true} {
			b.Run(fmt.Sprintf("write%d/replace=%t", size, replace), func(b *testing.B) {
				s, kv := workload(b, 1)
				if replace {
					if e := s.Write(b.Context(), corpus(0, size, 1)); e != nil {
						b.Fatal(e)
					}
				}
				// Start each write with a fresh Store and byte map. The target
				// shape and prior versions never depend on benchmark duration.
				seed := kv.data
				docs := corpus(0, size, 2)
				kv.resetCounts()
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					kv.data = maps.Clone(seed)
					prev := kv.calls
					target, e := registered(b.Context(), kv, s.Config(), false, false, nil)
					if e != nil {
						b.Fatal(e)
					}
					kv.calls = prev
					b.StartTimer()
					if e = target.Write(b.Context(), docs); e != nil {
						b.Fatal(e)
					}
				}
				kv.report(b)
			})
		}
	}
}
