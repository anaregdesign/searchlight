package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"slices"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// A builder is born only after a confirmed allocation. A lost reservation
// reply never grants permission to resume another writer's stage.
type builder struct {
	s        *Store
	ctx      context.Context
	p        byte
	run      uint64
	key, rev []byte
	state    stage
	next     [5]uint64
	group    []*sdk.Mutation
}

func (s *Store) reserve(ctx context.Context, h head) (*builder, error) {
	k := []byte{h.p, allocatorTag}
	records, e := s.batch(ctx, [][]byte{k})
	if e != nil {
		return nil, e
	}
	return s.reserveFrom(ctx, h, records[0])
}

// The allocator must cover every visible run, including after Open.
// Run numbers need not be sorted after merges.
func allocatorValue(h head, a *sdk.Record) (uint64, error) {
	if !bytes.Equal(a.GetKey(), []byte{h.p, allocatorTag}) || len(a.GetValue()) != 8 {
		return 0, corrupt
	}
	current := binary.BigEndian.Uint64(a.Value)
	for _, r := range h.runs {
		if current < r.run {
			return 0, corrupt
		}
	}
	return current, nil
}

func (s *Store) reserveFrom(ctx context.Context, h head, a *sdk.Record) (*builder, error) {
	p := h.p
	k := []byte{p, allocatorTag}
	current, err := allocatorValue(h, a)
	if err != nil {
		return nil, err
	}
	if current == math.MaxUint64 {
		return nil, index.ErrLimit
	}
	run := current + 1
	b := &builder{s: s, ctx: ctx, p: p, run: run, key: stageKey(p, run), state: stage{state: building}}
	req := &sdk.ApplyRequest{
		Checks:    []*sdk.Check{sdk.CheckRevision(k, a.Revision), sdk.CheckAbsent(b.key)},
		Mutations: []*sdk.Mutation{sdk.PutMutation(k, binary.BigEndian.AppendUint64(nil, run)), sdk.PutMutation(b.key, b.state.encode())},
	}
	rev, e := s.apply(ctx, req)
	b.rev = rev
	if e != nil {
		return nil, e
	}
	if len(b.rev) == 0 {
		return nil, corrupt
	}
	return b, nil
}

func (b *builder) queue(k, v []byte) error {
	if b.state.state != building || len(k) != 15 || !bytes.HasPrefix(k, blockPrefix(b.p, b.run)) || k[10] < directory || k[10] > documents {
		return corrupt
	}
	if len(v) > maxBlock {
		return index.ErrLimit
	}
	b.group = append(b.group, sdk.PutMutation(k, v))
	if len(b.group) == maxGroup {
		return b.flush()
	}
	return nil
}

func (b *builder) flush() error {
	if b.state.state != building {
		return corrupt
	}
	if len(b.group) == 0 {
		return nil
	}
	if b.state.progress == math.MaxUint64 {
		return index.ErrLimit
	}
	b.state.progress++
	a := &sdk.ApplyRequest{Checks: []*sdk.Check{sdk.CheckRevision(b.key, b.rev)}}
	for _, m := range b.group {
		a.Checks = append(a.Checks, sdk.CheckAbsent(m.Key))
		a.Mutations = append(a.Mutations, m)
	}
	a.Mutations = append(a.Mutations, sdk.PutMutation(b.key, b.state.encode()))
	rev, e := b.s.apply(b.ctx, a)
	if errors.Is(e, sdk.ErrUnknownCommit) {
		rev, e = b.confirm(e)
	}
	if e != nil {
		return e
	}
	if len(rev) == 0 {
		return corrupt
	}
	b.rev = rev
	b.group = nil
	return nil
}

// Never resubmit an uncertain Apply. A matching progress record and exact
// bytes (stronger than digest equality) certify the lost staging response.
func (b *builder) confirm(unknown error) ([]byte, error) {
	rs, e := b.s.batch(b.ctx, [][]byte{b.key})
	if e != nil {
		return nil, e
	}
	if !bytes.Equal(rs[0].GetValue(), b.state.encode()) {
		return nil, unknown
	}
	keys := make([][]byte, len(b.group))
	for i, m := range b.group {
		keys[i] = m.Key
	}
	values, e := b.s.blocks(b.ctx, keys)
	if e != nil {
		return nil, e
	}
	for i, r := range values {
		if !bytes.Equal(r.GetValue(), b.group[i].GetPutValue()) || !bytes.Equal(r.GetRevision(), rs[0].Revision) {
			return nil, unknown
		}
	}
	return rs[0].Revision, nil
}

func (b *builder) seal(first, last uint64, t, d ref) error {
	if err := b.flush(); err != nil {
		return err
	}
	next := b.state
	next.state = sealed
	next.desc = descriptor{b.run, first, last, t, d}
	if _, e := decodeStage(next.encode()); e != nil {
		return e
	}
	rev, e := b.s.apply(b.ctx, &sdk.ApplyRequest{
		Checks:    []*sdk.Check{sdk.CheckRevision(b.key, b.rev)},
		Mutations: []*sdk.Mutation{sdk.PutMutation(b.key, next.encode())},
	})
	if e != nil {
		return e
	}
	if len(rev) == 0 {
		return corrupt
	}
	b.rev = rev
	b.state = next
	return nil
}

func (b *builder) publish(a *sdk.ApplyRequest, h head) error {
	if b.state.state != sealed || h.p != b.p || len(b.rev) == 0 || !slices.Contains(h.runs, b.state.desc) {
		return corrupt
	}
	visible := b.state
	visible.state = published
	a.Checks = append(a.Checks, sdk.CheckRevision(b.key, b.rev))
	a.Mutations = append(a.Mutations, sdk.PutMutation(h.key(), h.encode()), sdk.PutMutation(b.key, visible.encode()))
	return nil
}
