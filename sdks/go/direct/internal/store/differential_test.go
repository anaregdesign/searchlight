//go:build leandiff

package store

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// One row for every prefix in the exhaustive four-change corpus.
type historyStep struct {
	trace, version, kind int
	delta, frequency     int64
	visible              bool
}

func historyDocument(kind, version int) index.Document {
	doc := index.Document{ID: "a", Version: uint64(version), Deleted: kind == 0}
	if !doc.Deleted {
		doc.Fields = map[string]string{"body": [...]string{"", "home", "go", "go home", "go go"}[kind]}
	}
	return doc
}

func TestLeanHistory(t *testing.T) {
	file, err := os.Open(os.Getenv("SEARCHLIGHT_LEAN_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows := bufio.NewScanner(file)
	for trace := range 625 {
		store := newTestStore(t, 1)
		before := false
		digits := trace
		for version := 1; version <= 4; version++ {
			if !rows.Scan() {
				t.Fatalf("missing trace %d version %d: %v", trace, version, rows.Err())
			}
			var step historyStep
			row := rows.Text()
			_, err := fmt.Sscan(row, &step.trace, &step.version, &step.kind, &step.delta, &step.frequency, &step.visible)
			// Check each ID and input as well as the total. Missing, duplicated,
			// reordered or silently substituted traces must fail the run.
			if err != nil || len(strings.Fields(row)) != 6 || step.trace != trace || step.version != version || step.kind != digits%5 {
				t.Fatalf("unexpected row for trace %d version %d: %q (%v)", trace, version, row, err)
			}
			digits /= 5
			doc := historyDocument(step.kind, version)
			after := slices.Contains(strings.Fields(doc.Fields["body"]), "go")
			if got := Delta(before, after); got != step.delta {
				t.Fatalf("trace %d version %d: Delta=%d, want %d", trace, version, got, step.delta)
			}
			before = after
			// These SL-04 version probes are independent regression checks.
			// The Lean proof covers the accepted membership history only.
			write := func(change index.Document, want error) {
				t.Helper()
				err := store.Write(t.Context(), []index.Document{change})
				if !errors.Is(err, want) {
					t.Fatalf("trace %d version %d: Write(%+v) = %v, want %v", trace, version, change, err, want)
				}
				step.check(t, store, doc)
			}
			write(doc, nil)
			write(doc, nil)
			write(historyDocument((step.kind+1)%5, version), index.ErrExists)
			if version > 1 {
				write(historyDocument(step.kind, version-1), index.ErrStale)
			}
			// Merge the last two runs over an older prefix, then at the
			// final step replace the whole history. The view must be stable.
			if version >= 3 {
				hs, err := store.heads(t.Context(), []byte{1})
				if err != nil {
					t.Fatal(err)
				}
				if len(hs[0].runs) != 3 {
					t.Fatalf("trace %d version %d: expected three runs", trace, version)
				}
				if err = store.view(t.Context()).merge(hs[0], 4-version, 3); err != nil {
					t.Fatal(err)
				}
				step.check(t, store, doc)
			}
		}
	}
	if rows.Scan() || rows.Err() != nil {
		t.Fatalf("extra row or read error: %q %v", rows.Text(), rows.Err())
	}
	t.Log("625 histories, 2500 Lean transitions, 9375 Write attempts and 1250 merges")
}

func (step historyStep) check(t *testing.T, store *Store, doc index.Document) {
	t.Helper()
	ctx := t.Context()
	got, err := store.Get(ctx, doc.ID)
	if err != nil || got.ID != doc.ID || got.Version != doc.Version || got.Deleted != doc.Deleted || !maps.Equal(got.Fields, doc.Fields) {
		t.Fatalf("%+v Get = %+v, %v, want %+v", step, got, err, doc)
	}
	hs, err := store.heads(ctx, []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	h := hs[0]
	if h.gen != doc.Version || h.retained != 1 || h.live != [...]uint64{0, 1, 1, 1, 1}[step.kind] ||
		h.length != uint64(len(strings.Fields(doc.Fields["body"]))) {
		t.Fatalf("%+v wrong head %+v", step, h)
	}
	ls, err := store.view(ctx).lexicons(h, []string{"Wgo"})
	if err != nil || len(ls) != 1 || ls[0].freq != step.frequency {
		t.Fatalf("%+v lexicon = %+v, %v", step, ls, err)
	}
	q := index.Query{Atoms: []index.Atom{{Width: 1, Terms: []string{"Wgo"}}}, Limit: 1}
	page, err := store.Search(ctx, q)
	var want []index.Hit
	if step.visible {
		// Independent SL-09 fixtures for a single live document, tf=1 or tf=2.
		score := uint64(287682072)
		if step.kind == 4 {
			score = 395562849
		}
		want = []index.Hit{{ID: doc.ID, Version: doc.Version, Score: score}}
	}
	if err != nil || page.More || !slices.Equal(page.Hits, want) || !slices.Equal(page.Generations, []uint64{doc.Version}) {
		t.Fatalf("%+v Search = %+v, %v, want %v", step, page, err, want)
	}
}
