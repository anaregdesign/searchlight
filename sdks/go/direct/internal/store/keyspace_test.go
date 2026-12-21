package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

// memorySpace is a conditional byte store, not a second search engine.
// It models only the operations exercised by the storage adapter.
type memorySpace struct {
	mu         sync.Mutex
	data       map[string]*sdk.Record
	clock      uint64
	maxOps     int
	before     func(*sdk.ApplyRequest) error
	after      func(*sdk.ApplyRequest) error
	onBlocks   func([][]byte) error
	emptyFirst bool
}

func newTestStore(t *testing.T, partitions int) *Store {
	t.Helper()
	cfg := index.Config{Name: "test", Fields: []string{"body", "title"}, Partitions: partitions}
	s, e := open(t.Context(), &memorySpace{data: map[string]*sdk.Record{}}, cfg, true)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func (m *memorySpace) read(keys [][]byte) []*sdk.BatchGetResult {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*sdk.BatchGetResult, len(keys))
	for i, k := range keys {
		out[i] = &sdk.BatchGetResult{Record: m.data[string(k)]}
	}
	return out
}

func (m *memorySpace) BatchGet(ctx context.Context, req *sdk.BatchGetRequest) (*sdk.BatchGetResponse, error) {
	return &sdk.BatchGetResponse{Results: m.read(req.Keys)}, ctx.Err()
}

func (m *memorySpace) BatchGetKeys(ctx context.Context, keys [][]byte) ([]*sdk.BatchGetResult, error) {
	if m.onBlocks != nil {
		if e := m.onBlocks(keys); e != nil {
			return nil, e
		}
	}
	return m.read(keys), ctx.Err()
}

func (m *memorySpace) Apply(ctx context.Context, a *sdk.ApplyRequest) (*sdk.ApplyResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m.before != nil {
		if e := m.before(a); e != nil {
			return nil, e
		}
	}
	r, e := m.commit(a)
	if e == nil && r.GetApplied() != nil && m.after != nil {
		if e = m.after(a); e != nil {
			return nil, e
		}
	}
	return r, e
}

func (m *memorySpace) commit(a *sdk.ApplyRequest) (*sdk.ApplyResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := len(a.Checks) + len(a.Mutations)
	if n > 128 || n == 0 || proto.Size(a) > 4<<20 {
		return nil, sdk.ErrResourceExhausted
	}
	m.maxOps = max(m.maxOps, n)
	for i, c := range a.Checks {
		r := m.data[string(c.Key)]
		absent := c.GetExistence() == sdk.Existence_EXISTENCE_ABSENT
		if absent && r != nil || !absent && (r == nil || !bytes.Equal(c.GetRevision(), r.Revision)) {
			return &sdk.ApplyResponse{Result: &sdk.ApplyResponse_ConditionFailed{ConditionFailed: &sdk.ConditionFailed{CheckIndex: uint32(i)}}}, nil
		}
	}
	m.clock++
	rev := binary.BigEndian.AppendUint64(nil, m.clock)
	for _, op := range a.Mutations {
		if _, ok := op.Operation.(*sdk.Mutation_Delete); ok {
			delete(m.data, string(op.Key))
			continue
		}
		m.data[string(op.Key)] = &sdk.Record{Key: bytes.Clone(op.Key), Value: bytes.Clone(op.GetPutValue()), Revision: rev}
	}
	return &sdk.ApplyResponse{Result: &sdk.ApplyResponse_Applied{Applied: &sdk.Applied{Revision: rev}}}, nil
}

func (m *memorySpace) Scan(ctx context.Context, r *sdk.ScanRequest) (*sdk.ScanResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.emptyFirst && len(r.PageToken) == 0 {
		return &sdk.ScanResponse{NextPageToken: []byte{0}}, nil
	}
	var keys []string
	for k := range m.data {
		if k >= string(r.Range.GetStart()) && (r.Range.GetEnd() == nil || k < string(r.Range.GetEnd())) &&
			(len(r.PageToken) == 0 || k > string(r.PageToken)) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	page := &sdk.ScanResponse{}
	for i, k := range keys {
		if i == int(r.Limit) {
			page.NextPageToken = []byte(keys[i-1])
			break
		}
		page.Records = append(page.Records, m.data[k])
	}
	return page, ctx.Err()
}

// Exercise local codec invariants without the outer Namespace adapter.
func open(ctx context.Context, kv keyspace, cfg index.Config, initialize bool) (*Store, error) {
	if err := index.ValidateConfig(cfg); err != nil {
		return nil, err
	}
	s := &Store{cfg: cfg, kv: kv, calls: make(chan struct{}, 8), idle: make(map[string]observation)}
	s.searches.slot = make(chan struct{}, 1)
	s.cfg = s.Config()
	m, e := s.batch(ctx, [][]byte{manifestKey})
	if e != nil {
		return nil, e
	}
	if m[0] == nil {
		if !initialize {
			return nil, index.ErrMissing
		}
		c := s.cfg
		if len(c.Epoch) == 0 {
			c.Epoch = make([]byte, 16)
			rand.Read(c.Epoch)
		}
		empty, e := s.empty(ctx, nil)
		if e != nil {
			return nil, e
		}
		if !empty {
			return nil, corrupt
		}
		var a sdk.ApplyRequest
		insert := func(k, v []byte) {
			a.Checks = append(a.Checks, sdk.CheckAbsent(k))
			a.Mutations = append(a.Mutations, sdk.PutMutation(k, v))
		}
		initialRecords(c, insert)
		if _, e = s.apply(ctx, &a); e != nil && !errors.Is(e, index.ErrAborted) && !errors.Is(e, sdk.ErrUnknownCommit) {
			return nil, e
		}
	}
	return loadHistory(ctx, kv, cfg)
}
