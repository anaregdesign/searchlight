package store

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/anaregdesign/hitch/sdk"
)

// Suspend the first read after observing the heads. Writes use an allocator
// in addition to the head, so they keep running independently.
type delayedHeads struct {
	*memorySpace
	gate   chan struct{}
	reads  int
	leader <-chan struct{}
	fail   error
}

func (m *delayedHeads) BatchGet(ctx context.Context, r *sdk.BatchGetRequest) (*sdk.BatchGetResponse, error) {
	res, err := m.memorySpace.BatchGet(ctx, r)
	if len(r.Keys) == 1 {
		m.reads++
		if m.reads == 1 {
			if m.fail != nil {
				return nil, m.fail
			}
			m.leader = ctx.Done()
			select {
			case <-m.gate:
			case <-ctx.Done():
				return nil, sdk.ErrUnknownCommit // canceled cross-shard validation
			}
		}
	}
	return res, err
}

func TestSearchGroupRejectsLateJoiners(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestStore(t, 1)
		writeDocs(t, s, putDoc("x", 1, "one"))
		m := &delayedHeads{memorySpace: s.kv.(*memorySpace), gate: make(chan struct{})}
		s.kv = m
		search := func(ctx context.Context, text string, version uint64) {
			q := queryFor(t, text)
			q.Limit, q.ReturnFields = 10, []string{"body"}
			go func() {
				p, err := s.Search(ctx, q)
				if version == 0 {
					if !errors.Is(err, context.Canceled) {
						t.Errorf("canceled search: %v", err)
					}
					return
				}
				if err != nil || len(p.Hits) != 1 || p.Hits[0].Version != version || p.Fields[0]["body"] != text {
					t.Errorf("%q got %+v, %v", text, p, err)
				}
			}()
		}
		search(t.Context(), "one", 1)
		synctest.Wait()
		if m.reads != 1 {
			t.Fatal("no first read")
		}
		writeDocs(t, s, putDoc("x", 2, "two"))
		ctx, cancel := context.WithCancel(t.Context())
		search(ctx, "two", 0)
		for range 4 {
			search(t.Context(), "two", 2)
		}
		synctest.Wait()
		cancel()
		synctest.Wait()
		close(m.gate)
		synctest.Wait()
		if m.reads != 2 {
			t.Fatalf("got %d head reads, want two", m.reads)
		}
	})
}

func TestSearchGroupLeaderCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newTestStore(t, 1)
		m := &delayedHeads{memorySpace: s.kv.(*memorySpace), gate: make(chan struct{})}
		s.kv = m
		// Hold the slot until both callers are registered. Either caller
		// can lead. Cancel the one whose context reached the adapter.
		s.searches.slot <- struct{}{}
		var contexts [2]context.Context
		var cancel [2]context.CancelFunc
		var results [2]error
		for i := range contexts {
			contexts[i], cancel[i] = context.WithCancel(t.Context())
			defer cancel[i]()
			go func() {
				hs, err := s.searchHeads(contexts[i])
				results[i] = err
				if err == nil && len(hs) != 1 {
					t.Errorf("waiter received %d heads", len(hs))
				}
			}()
		}
		synctest.Wait()
		<-s.searches.slot
		synctest.Wait()
		leader := 0
		if m.leader == contexts[1].Done() {
			leader = 1
		}
		cancel[leader]()
		synctest.Wait()
		if !errors.Is(results[leader], context.Canceled) || results[1-leader] != nil || m.reads != 2 {
			t.Fatalf("leader %d, results %v, reads %d", leader, results, m.reads)
		}
	})
}

func TestSearchDoesNotRetryDependencyTimeout(t *testing.T) {
	s := newTestStore(t, 1)
	m := &delayedHeads{memorySpace: s.kv.(*memorySpace), fail: context.DeadlineExceeded}
	s.kv = m
	if _, err := s.searchHeads(t.Context()); !errors.Is(err, context.DeadlineExceeded) || m.reads != 1 {
		t.Fatalf("dependency timeout: %v after %d reads", err, m.reads)
	}
}
