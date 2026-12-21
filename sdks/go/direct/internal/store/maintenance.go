package store

import (
	"context"
	"encoding/binary"
	"errors"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Maintain brings a quiescent partition below eight runs. Bound the work
// even while new writes arrive so other partitions and sweeps get a turn.
// Competing processes coordinate exclusively through guards.
func (s *Store) Maintain(ctx context.Context) error {
	if !s.maintaining.CompareAndSwap(false, true) {
		return index.ErrAborted
	}
	defer s.maintaining.Store(false)
	s.stats.oldest.Store(0)
	// A transient failure is local to its operation. In particular a busy
	// head must not starve retired-stage cleanup, even in the same partition.
	var failures []error
	for _, p := range s.partitions() {
		for _, step := range []func(context.Context, byte) error{s.compact, s.sweepWithRetry} {
			if err := ctx.Err(); err != nil {
				return errors.Join(append(failures, err)...)
			}
			if err := step(ctx, p); err != nil {
				failures = append(failures, err)
				if errors.Is(err, corrupt) || errors.Is(err, context.Canceled) {
					return errors.Join(failures...)
				}
			}
		}
	}
	return errors.Join(failures...)
}

func (s *Store) sweepWithRetry(ctx context.Context, p byte) error {
	return s.metrics.phase("sweep", func() error {
		for range 3 {
			e := s.sweep(ctx, p)
			if !errors.Is(e, sdk.ErrInvalidCursor) && !errors.Is(e, index.ErrAborted) {
				return e
			}
		}
		return index.ErrAborted
	})
}

func (s *Store) compact(ctx context.Context, p byte) error {
	conflicts := 0
	for range maxRuns - 7 {
		hs, e := s.heads(ctx, []byte{p})
		if e != nil {
			return e
		}
		h := hs[0]
		if len(h.runs) < 8 {
			return nil
		}
		start, end := mergeRange(h.runs)
		e = s.metrics.phase("merge", func() error { return s.view(ctx).merge(h, start, end) })
		if e == nil {
			continue
		}
		if !errors.Is(e, restart) && !errors.Is(e, index.ErrAborted) {
			return e
		}
		conflicts++
		if conflicts == 3 {
			return index.ErrAborted
		}
	}
	return nil
}

func (s *Store) sweep(ctx context.Context, p byte) error {
	// Never displace an unfinished observation with an unobserved candidate.
	// Reap entries already cleaned by another worker after a complete scan.
	unseen := make(map[string]bool)
	for key := range s.idle {
		if key[0] == p {
			unseen[key] = true
		}
	}
	free := 4096/s.cfg.Partitions - len(unseen)
	var token []byte
	for {
		page, e := s.scan(ctx, []byte{p, stageTag}, token, maxGroup)
		if e != nil {
			return e
		}
		for _, r := range page.Records {
			if len(r.Key) != 10 {
				return corrupt
			}
			run := binary.BigEndian.Uint64(r.Key[2:])
			if run == 0 {
				return corrupt
			}
			st, e := decodeStage(r.Value)
			if e != nil {
				return e
			}
			key := string(r.Key)
			delete(unseen, key)
			_, tracked := s.idle[key]
			if st.state == building || st.state == sealed {
				if !tracked {
					if free <= 0 {
						continue
					}
					free--
				}
				if !s.expired(r, time.Now()) {
					continue
				}
				if e = s.revoke(ctx, p, run, st, r); e != nil {
					return e
				}
				// Re-read on the next sweep to use the retired revision.
				continue
			}
			if tracked {
				free++
				delete(s.idle, key)
			}
			if st.state == retired {
				if e = s.reclaim(ctx, p, run, r); e != nil {
					return e
				}
			}
		}
		token = page.NextPageToken
		if len(token) == 0 {
			for key := range unseen {
				delete(s.idle, key)
			}
			return nil
		}
	}
}

// Process-local monotonic observations avoid assuming synchronized clocks.
// On restart the worker conservatively waits for ten new minutes of evidence.
func (s *Store) expired(r *sdk.Record, now time.Time) bool {
	key := string(r.Key)
	prev, ok := s.idle[key]
	if !ok || prev.revision != string(r.Revision) {
		s.idle[key] = observation{string(r.Revision), now}
		return false
	}
	age := now.Sub(prev.since)
	s.stats.oldest.Store(max(s.stats.oldest.Load(), uint64(age/time.Second)))
	return age >= 10*time.Minute
}

func (s *Store) revoke(ctx context.Context, p byte, run uint64, st stage, r *sdk.Record) error {
	hs, e := s.heads(ctx, []byte{p})
	if e != nil {
		return e
	}
	h := hs[0]
	for _, x := range h.runs {
		if x.run == run {
			return index.ErrAborted
		}
	}
	st.state = retired
	_, e = s.apply(ctx, &sdk.ApplyRequest{
		Checks:    []*sdk.Check{sdk.CheckRevision(h.key(), h.rev), sdk.CheckRevision(r.Key, r.Revision)},
		Mutations: []*sdk.Mutation{sdk.PutMutation(r.Key, st.encode())},
	})
	if e == nil {
		delete(s.idle, string(r.Key))
	}
	return e
}

func (s *Store) reclaim(ctx context.Context, p byte, run uint64, r *sdk.Record) error {
	// A retired stage is terminal. Detect inconsistent control state before
	// deleting a single block, even if the stage was damaged at rest.
	hs, e := s.heads(ctx, []byte{p})
	if e != nil {
		return e
	}
	for _, r := range hs[0].runs {
		if r.run == run {
			return corrupt
		}
	}
	prefix := blockPrefix(p, run)
	var token []byte
	for {
		page, e := s.scan(ctx, prefix, token, maxGroup)
		if e != nil {
			return e
		}
		if len(page.Records) > 0 {
			req := &sdk.ApplyRequest{Checks: []*sdk.Check{sdk.CheckRevision(r.Key, r.Revision)}}
			for _, record := range page.Records {
				if len(record.Key) != 15 {
					return corrupt
				}
				req.Mutations = append(req.Mutations, sdk.DeleteMutation(record.Key))
			}
			if _, e = s.apply(ctx, req); e != nil {
				return e
			}
		}
		token = page.NextPageToken
		if len(token) == 0 {
			break
		}
	}
	empty, e := s.empty(ctx, prefix)
	if e != nil {
		return e
	}
	if !empty {
		return index.ErrAborted
	}
	_, e = s.apply(ctx, &sdk.ApplyRequest{
		Checks:    []*sdk.Check{sdk.CheckRevision(r.Key, r.Revision)},
		Mutations: []*sdk.Mutation{sdk.DeleteMutation(r.Key)},
	})
	return e
}
