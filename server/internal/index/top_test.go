package index

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestPageMatchesSortedScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(19, 41))
	var hits []Hit
	for i := range 501 {
		hits = append(hits, Hit{ID: fmt.Sprintf("d%03d", i), Score: rng.Uint64N(7)})
	}
	sorted := slices.Clone(hits)
	slices.SortFunc(sorted, order)
	for _, n := range []int{1, 5, 20, 100} {
		q := Query{Limit: n}
		for len(sorted) > 0 {
			top := NewTop(q)
			for _, h := range hits {
				top.Add(h)
			}
			p := top.Page([]uint64{1, 2})
			if !slices.Equal(p.Hits, sorted[:min(len(sorted), n)]) || p.More != (len(sorted) > n) {
				t.Fatal(n, q.After, p)
			}
			q.After = &p.Hits[len(p.Hits)-1]
			sorted = sorted[len(p.Hits):]
		}
		sorted = slices.Clone(hits)
		slices.SortFunc(sorted, order)
	}
}

func TestBatchBounds(t *testing.T) {
	c := Config{Name: "a", Fields: []string{"title"}, Partitions: 16}
	if err := ValidateConfig(c); err != nil {
		t.Fatal(err)
	}
	d := Document{ID: strings.Repeat("A", 128), Version: ^uint64(0), Fields: map[string]string{"title": strings.Repeat("x", 48<<10)}}
	if err := ValidateBatch(c, []Document{d}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBatch(c, []Document{d, d}); err != ErrInvalid {
		t.Fatal(err)
	}
	d.Fields["title"] += "a"
	if err := ValidateBatch(c, []Document{d}); err != ErrLimit {
		t.Fatal(err)
	}
	if err := ValidateBatch(c, make([]Document, 33)); err != ErrLimit {
		t.Fatal(err)
	}
}
