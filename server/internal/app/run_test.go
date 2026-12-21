package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/anaregdesign/searchlight/server/internal/index"
)

func TestOnlyLongRunningRolesAcceptGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, role := range []string{"searchlight-init", "searchlight-rebuild", "searchlight-maintain"} {
		t.Setenv("SEARCHLIGHT_MAINTAIN_ONCE", "true")
		for _, err := range []error{nil, context.Canceled} {
			if !errors.Is(commandResult(ctx, role, err), context.Canceled) {
				t.Fatalf("%s reported successful completion", role)
			}
		}
	}
	t.Setenv("SEARCHLIGHT_MAINTAIN_ONCE", "false")
	if err := maintain(ctx, nil); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"searchlight", "searchlight-maintain"} {
		if err := commandResult(ctx, role, nil); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(commandResult(ctx, role, index.ErrCorrupt), index.ErrCorrupt) {
			t.Fatal("shutdown suppressed an operational error")
		}
	}
}

func TestRebuildRequiresDistinctExplicitHistories(t *testing.T) {
	source := registration{Name: "articles", Keyspace: "old", Epoch: strings.Repeat("a", 32), Fields: []string{"body"}}
	target := registration{Name: "articles", Keyspace: "new", Epoch: strings.Repeat("b", 32), Fields: []string{"body"}}
	for _, test := range []struct {
		name   string
		change func(*registration, *registration)
	}{
		{"valid", nil},
		{"unbound source", func(s, d *registration) { s.Epoch = "" }},
		{"unbound target", func(s, d *registration) { d.Epoch = "" }},
		{"same epoch", func(s, d *registration) { d.Epoch = s.Epoch }},
		{"invalid source", func(s, d *registration) { s.Epoch = "abc" }},
		{"invalid target", func(s, d *registration) { d.Epoch = strings.Repeat("B", 32) }},
		{"same Keyspace", func(s, d *registration) { d.Keyspace = s.Keyspace }},
		{"different index", func(s, d *registration) { s.Name = "other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, d := source, target
			if test.change != nil {
				test.change(&s, &d)
			}
			body, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("SEARCHLIGHT_REBUILD_SOURCE", string(body))
			if _, err := rebuildSource(d); (err != nil) != (test.change != nil) {
				t.Fatalf("unexpected validation result %v", err)
			}
		})
	}
}

type testInventory struct {
	docs                map[string]index.Document
	writes, maintenance int
	interrupt           bool
}

func (s *testInventory) Walk(ctx context.Context, yield func(index.Document) error) error {
	for _, doc := range s.docs {
		if err := yield(doc); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (s *testInventory) Get(_ context.Context, id string) (index.Document, error) {
	doc, ok := s.docs[id]
	if !ok {
		return index.Document{}, index.ErrMissing
	}
	return doc, nil
}

func (s *testInventory) Write(_ context.Context, batch []index.Document) error {
	s.writes++
	for _, d := range batch {
		s.docs[d.ID] = d
	}
	if s.interrupt {
		return context.Canceled
	}
	return nil
}

func (s *testInventory) Maintain(context.Context) error {
	s.maintenance++
	return nil
}

func TestRebuildRejectsDifferentHistoryBeforeMutation(t *testing.T) {
	source := &testInventory{docs: map[string]index.Document{
		"a": {ID: "a", Version: 2, Fields: map[string]string{"body": "text"}},
		"d": {ID: "d", Version: 3, Deleted: true},
	}}
	for _, bad := range []index.Document{
		{ID: "d", Version: 2, Deleted: true},
		{ID: "d", Version: 3, Fields: map[string]string{"body": "text"}},
		{ID: "x", Version: 3, Deleted: true},
		{ID: "a", Version: 1, Fields: map[string]string{"body": "text"}},
		{ID: "a", Version: 2, Fields: map[string]string{"body": "TEXT"}},
		{ID: "a", Version: 2, Fields: map[string]string{"title": "text"}},
	} {
		dst := &testInventory{docs: map[string]index.Document{bad.ID: bad}}
		if err := copyFrozen(t.Context(), source, dst); err == nil || dst.writes != 0 || dst.maintenance != 0 {
			t.Fatalf("destination changed before mismatch rejection for %q, err %v", bad.ID, err)
		}
	}
}

func TestRebuildResumesAfterInterruptedBatchWithTombstones(t *testing.T) {
	source := &testInventory{docs: make(map[string]index.Document)}
	for i := range 40 {
		id := strconv.Itoa(i)
		d := index.Document{ID: id, Version: uint64(i + 1), Deleted: i%2 == 0}
		if !d.Deleted {
			d.Fields = map[string]string{"body": "東京駅"}
		}
		source.docs[id] = d
	}
	dst := &testInventory{docs: make(map[string]index.Document), interrupt: true}
	if err := copyFrozen(t.Context(), source, dst); !errors.Is(err, context.Canceled) || len(dst.docs) != 32 {
		t.Fatal("did not retain the partial batch", err, len(dst.docs))
	}
	dst.interrupt = false
	for range 2 {
		if err := copyFrozen(t.Context(), source, dst); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(dst.docs, source.docs) {
			t.Fatal("incomplete inventory")
		}
	}
}
