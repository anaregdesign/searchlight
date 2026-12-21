package store

import (
	"context"
	"sync"
)

// Only searches waiting BEFORE the next BatchGet may share its observation.
// A request arriving during a read might follow a publication that this
// read missed. It must join the next group even if the reply is still pending.
type headReader struct {
	mu      sync.Mutex
	pending *headGroup
	slot    chan struct{} // capacity one, released only after closing done
}

type headGroup struct {
	done      chan struct{}
	heads     []head
	err       error
	abandoned bool
}

func (s *Store) searchHeads(ctx context.Context) ([]head, error) {
	reader := &s.searches
	reader.mu.Lock()
	if reader.pending == nil {
		reader.pending = &headGroup{done: make(chan struct{})}
	}
	g := reader.pending
	reader.mu.Unlock()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-g.done:
	case reader.slot <- struct{}{}:
		reader.mu.Lock()
		lead := reader.pending == g
		if lead {
			// Close membership before issuing the cross-partition read.
			reader.pending = nil
		}
		reader.mu.Unlock()
		if lead {
			g.heads, g.err = s.readSearchHeads(ctx)
			g.abandoned = g.err != nil && ctx.Err() != nil
			close(g.done)
		}
		// If both select arms were ready, the previous owner already
		// closed g.done before releasing the slot.
		<-reader.slot
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The caller that issued the read can have a shorter deadline. Its
	// cancellation must not cancel independent callers with time left.
	if g.abandoned {
		return s.readSearchHeads(ctx)
	}
	return g.heads, g.err
}

func (s *Store) readSearchHeads(ctx context.Context) (hs []head, err error) {
	err = s.metrics.phase("search_head_batch", func() error {
		var e error
		hs, e = s.heads(ctx, s.partitions())
		return e
	})
	return hs, err
}
