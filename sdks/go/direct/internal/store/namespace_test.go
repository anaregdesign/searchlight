package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func registrationConfig(name string, epoch byte) index.Config {
	return index.Config{Name: name, Fields: []string{"body"}, Partitions: 1, Epoch: bytes.Repeat([]byte{epoch}, 16)}
}

func TestNamespaceIsolation(t *testing.T) {
	ctx := t.Context()
	space := &memorySpace{data: map[string]*sdk.Record{}, emptyFirst: true}
	create := func(c index.Config) *Store {
		s, e := registered(ctx, space, c, true, true, nil)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	a, ab := registrationConfig("a", 1), registrationConfig("ab", 2)
	if _, err := registered(ctx, space, a, false, true, nil); !errors.Is(err, index.ErrMissing) || len(space.data) != 0 {
		t.Fatal(err)
	}
	left := create(a)
	writeDocs(t, left, putDoc("same", 1, "left"))
	right := create(ab)
	if left.Handle() == right.Handle() {
		t.Fatal("shared prefix")
	}
	publications := 0
	space.after = func(r *sdk.ApplyRequest) error {
		for _, pub := range r.Publications {
			publications++
			if !bytes.Equal(pub.Key, r.Mutations[0].Key) || left.ValidateMarker(pub.Key, pub.Payload) == right.ValidateMarker(pub.Key, pub.Payload) {
				t.Fatal("wrong marker", pub)
			}
		}
		return nil
	}
	writeDocs(t, right, putDoc("same", 1, "right"))
	for v := uint64(2); v <= 18; v++ {
		writeDocs(t, left, putDoc("same", v, fmt.Sprint("left ", v)))
		if v%4 == 0 {
			if err := left.Maintain(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	writeDocs(t, left, deleteDoc("same", 19))
	if err := left.Maintain(ctx); err != nil {
		t.Fatal(err)
	}
	if publications != 19 {
		t.Fatal(publications)
	}
	right = create(ab)
	if doc, e := right.Get(ctx, "same"); e != nil || doc.Version != 1 || doc.Fields["body"] != "right" {
		t.Fatal(doc, e)
	}
	if _, err := registered(ctx, space, registrationConfig("a", 3), false, false, nil); !errors.Is(err, index.ErrStale) {
		t.Fatal(err)
	}
	if _, err := registered(ctx, space, registrationConfig("new", 1), true, false, nil); !errors.Is(err, index.ErrExists) {
		t.Fatal("epoch reuse", err)
	}
	dest := registrationConfig("a", 3)
	dest.Partitions = 4
	calls := 0
	copyFrozen := func(ctx context.Context, source, target *Store) error {
		calls++
		if source.Handle() == target.Handle() || source.Config().ID != target.Config().ID {
			t.Fatal("identity changed")
		}
		d, err := source.Get(ctx, "same")
		if err != nil || !d.Deleted || d.Version != 19 {
			t.Fatal(err, d)
		}
		if err = target.Write(ctx, []index.Document{d}); err != nil {
			return err
		}
		if calls == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}
	if err := Rebuild(ctx, space, a, dest, copyFrozen); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := registered(ctx, space, a, false, false, nil); err != nil {
		t.Fatal("failed rebuild changed source", err)
	}
	for range 2 {
		if err := Rebuild(ctx, space, a, dest, copyFrozen); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Fatal("retried activation rewrote the index", calls)
	}
	if _, err := registered(ctx, space, a, false, false, nil); !errors.Is(err, index.ErrStale) {
		t.Fatal(err)
	}
	if doc, e := create(dest).Get(ctx, "same"); e != nil || doc.Version != 19 || !doc.Deleted {
		t.Fatal(doc, e)
	}
	if doc, e := create(ab).Get(ctx, "same"); e != nil || doc.Version != 1 || doc.Fields["body"] != "right" {
		t.Fatal(doc, e)
	}
}

func TestConcurrentNamespaceInitialization(t *testing.T) {
	space := &memorySpace{data: map[string]*sdk.Record{}}
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			c := registrationConfig(fmt.Sprintf("articles%d", i%2), byte(i%2+1))
			s, err := registered(t.Context(), space, c, true, false, nil)
			if err != nil {
				t.Error(err)
				return
			}
			if s.Handle() == 0 {
				t.Error("no handle")
			}
		})
	}
	wg.Wait()
	if len(space.data) != 11 {
		t.Fatal("unexpected records", len(space.data))
	}
}

func TestNamespaceUnknownCommitAndForeignRecords(t *testing.T) {
	cfg := registrationConfig("a", 1)
	space := &memorySpace{data: map[string]*sdk.Record{"x": {Key: []byte("x"), Revision: []byte{1}}}}
	if _, err := registered(t.Context(), space, cfg, true, false, nil); !errors.Is(err, index.ErrCorrupt) || len(space.data) != 1 {
		t.Fatal(err)
	}
	delete(space.data, "x")
	space.after = func(*sdk.ApplyRequest) error { return sdk.ErrUnknownCommit }
	s, err := registered(t.Context(), space, cfg, true, false, nil)
	if err != nil || s.Handle() != 1 || space.clock != 1 {
		t.Fatal(err, space.clock)
	}
	delete(space.data, string(s.reg.scoped(space).key(manifestKey)))
	if _, err := registered(t.Context(), space, cfg, false, false, nil); !errors.Is(err, index.ErrMissing) || space.clock != 1 {
		t.Fatal(err)
	}
}

type escaped struct{ keyspace }

func (escaped) Scan(context.Context, *sdk.ScanRequest) (*sdk.ScanResponse, error) {
	return &sdk.ScanResponse{Records: []*sdk.Record{{Key: []byte{0, 0, 0, 2, 1}, Revision: []byte{1}}}}, nil
}
func TestNamespaceRejectsSiblingScan(t *testing.T) {
	s := registration{handle: 1}.scoped(escaped{})
	if _, err := s.Scan(t.Context(), &sdk.ScanRequest{}); !errors.Is(err, corrupt) {
		t.Fatal(err)
	}
}
