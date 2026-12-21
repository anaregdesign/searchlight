//go:build leandiff

package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

type projectedHit struct {
	Version uint64
	Fields  map[string]string
}

type projectionTrace struct {
	Initial, Replacement int
	Requested            []string
	Before, After        map[string]projectedHit
}

// Both IDs match the query. Their other field independently cycles through
// absent, present but empty, and original text that differs from its terms.
func projectionDocs(state int, version uint64) []index.Document {
	matching, extra := "go before", "Ｃafé"
	if version == 2 {
		matching, extra = "go after", " 東京 "
	}
	docs := []index.Document{
		{ID: "a", Version: version, Fields: map[string]string{"body": matching}},
		{ID: "b", Version: version, Fields: map[string]string{"title": matching}},
	}
	for i, key := range []string{"title", "body"} {
		switch state % 3 {
		case 1:
			docs[i].Fields[key] = ""
		case 2:
			docs[i].Fields[key] = extra
		}
		state /= 3
	}
	return docs
}

func (row projectionTrace) check(t *testing.T, page index.Page, expected map[string]projectedHit, version uint64) {
	t.Helper()
	if len(expected) != 2 || len(page.Hits) != 2 || page.More || !slices.Equal(page.Generations, []uint64{version, version}) {
		t.Fatalf("trace %+v version %d: unexpected page %+v", row, version, page)
	}
	if (len(row.Requested) == 0 && page.Fields != nil) || (len(row.Requested) > 0 && len(page.Fields) != 2) {
		t.Fatalf("trace %+v version %d: fields do not parallel hits: %+v", row, version, page)
	}
	if page.Hits[0].ID == page.Hits[1].ID {
		t.Fatal("duplicate projected hit")
	}
	for i, hit := range page.Hits {
		want, ok := expected[hit.ID]
		var fields map[string]string
		if len(row.Requested) > 0 {
			fields = page.Fields[i]
		}
		if !ok || want.Version != version || hit.Version != want.Version || want.Fields == nil || !maps.Equal(fields, want.Fields) {
			t.Fatalf("trace %+v version %d: hit %+v fields %#v, want %+v", row, version, hit, fields, want)
		}
	}
}

func (row projectionTrace) run(t *testing.T) (beforeHits, afterHits []index.Hit) {
	t.Helper()
	s := newTestStore(t, 2)
	writeDocs(t, s, projectionDocs(row.Initial, 1)...)
	q := queryFor(t, "go")
	q.Limit = 2
	q.ReturnFields = slices.Clone(row.Requested)
	// Search has captured both heads when it starts fetching immutable
	// blocks. Replace both IDs at this cut, before fields can be read.
	m := s.kv.(*memorySpace)
	m.onBlocks = func(_ [][]byte) error {
		m.onBlocks = nil
		return s.Write(t.Context(), projectionDocs(row.Replacement, 2))
	}
	before := hitsFor(t, s, q)
	if m.onBlocks != nil {
		t.Fatal("replacement hook did not execute")
	}
	row.check(t, before, row.Before, 1)
	after := hitsFor(t, s, q)
	row.check(t, after, row.After, 2)
	return before.Hits, after.Hits
}

// Combine two correctly encoded fixture trees with different versions.
// The posting and document are independently readable and disagree only
// at projection. A digest failure would exercise a different check.
func checkProjectionMismatch(t *testing.T) {
	t.Helper()
	s, other := newTestStore(t, 1), newTestStore(t, 1)
	writeDocs(t, s, putDoc("a", 1, "go"))
	writeDocs(t, other, putDoc("a", 2, "go"))
	h := oneHead(t, s)
	h.runs[0].docs = oneHead(t, other).runs[0].docs
	key := string(h.runs[0].docs.key(h.p, h.runs[0].run))
	m := s.kv.(*memorySpace)
	m.data[key] = other.kv.(*memorySpace).data[key]
	m.data[string(h.key())].Value = h.encode()
	if doc, err := s.Get(t.Context(), "a"); err != nil || doc.Version != 2 {
		t.Fatal("document fixture", doc, err)
	}
	q := queryFor(t, "go")
	q.Limit = 1
	if p := hitsFor(t, s, q); len(p.Hits) != 1 || p.Hits[0].Version != 1 {
		t.Fatal("posting fixture", p)
	}
	q.ReturnFields = []string{"body"}
	if p, err := s.Search(t.Context(), q); !errors.Is(err, index.ErrCorrupt) || len(p.Hits) != 0 || len(p.Fields) != 0 {
		t.Fatalf("mismatched hit and document versions returned %+v, %v", p, err)
	}
}

func TestLeanProjection(t *testing.T) {
	if partition("a", 2) == partition("b", 2) {
		t.Fatal("fixture requires distinct partitions")
	}
	file, err := os.Open(os.Getenv("SEARCHLIGHT_PROJECTION_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	rows := bufio.NewScanner(file)
	for initial := range 9 {
		for replacement := range 9 {
			var plainBefore, plainAfter []index.Hit
			for _, requested := range [][]string{{}, {"body"}, {"title"}, {"body", "title"}} {
				var row projectionTrace
				if !rows.Scan() || json.Unmarshal(rows.Bytes(), &row) != nil ||
					row.Initial != initial || row.Replacement != replacement ||
					row.Requested == nil || !slices.Equal(row.Requested, requested) {
					t.Fatalf("missing or reordered trace %d -> %d, %v: %q (%v)", initial, replacement, requested, rows.Text(), rows.Err())
				}
				before, after := row.run(t)
				if len(requested) == 0 {
					plainBefore, plainAfter = before, after
				} else if !slices.Equal(before, plainBefore) || !slices.Equal(after, plainAfter) {
					t.Fatalf("trace %+v: projection changed ranking or scores", row)
				}
			}
		}
	}
	var mismatch struct{ VersionMismatchRejected bool }
	if !rows.Scan() || json.Unmarshal(rows.Bytes(), &mismatch) != nil || !mismatch.VersionMismatchRejected {
		t.Fatal("missing or invalid mismatch trace")
	}
	checkProjectionMismatch(t)
	if rows.Scan() || rows.Err() != nil {
		t.Fatalf("extra trace or read error: %q %v", rows.Text(), rows.Err())
	}
	t.Log("324 interleaved replacements, 648 pages, 1296 hits, one mismatched version")
}
