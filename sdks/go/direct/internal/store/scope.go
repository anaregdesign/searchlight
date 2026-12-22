package store

import (
	"bytes"
	"context"
	"encoding/binary"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

// indexedSpace keeps the ordered run codec local to a single history. Every
// operation on Hitch, including empty-range tests and revisions, is scoped.
type indexedSpace struct {
	raw    keyspace
	prefix []byte
}

func (s indexedSpace) key(k []byte) []byte {
	b := make([]byte, 4+len(k))
	copy(b, s.prefix)
	copy(b[4:], k)
	return b
}

func (s indexedSpace) keys(keys [][]byte) [][]byte {
	out := make([][]byte, len(keys))
	for i, k := range keys {
		out[i] = s.key(k)
	}
	return out
}

func (s indexedSpace) local(r *sdk.Record) (*sdk.Record, error) {
	if r == nil {
		return nil, nil
	}
	if len(r.Key) <= 4 || !bytes.HasPrefix(r.Key, s.prefix) {
		return nil, corrupt
	}
	return &sdk.Record{Key: r.Key[4:], Value: r.Value, Revision: r.Revision}, nil
}

func (s indexedSpace) results(rows []*sdk.BatchGetResult) ([]*sdk.BatchGetResult, error) {
	for i, row := range rows {
		if row == nil {
			return nil, corrupt
		}
		record, err := s.local(row.Record)
		if err != nil {
			return nil, err
		}
		rows[i] = &sdk.BatchGetResult{Record: record}
	}
	return rows, nil
}

func (s indexedSpace) BatchGet(ctx context.Context, req *sdk.BatchGetRequest) (*sdk.BatchGetResponse, error) {
	r, err := s.raw.BatchGet(ctx, &sdk.BatchGetRequest{Keys: s.keys(req.Keys)})
	if err != nil {
		return nil, err
	}
	rows, err := s.results(r.GetResults())
	return &sdk.BatchGetResponse{Results: rows}, err
}

func (s indexedSpace) BatchGetKeys(ctx context.Context, keys [][]byte) ([]*sdk.BatchGetResult, error) {
	rows, err := s.raw.BatchGetKeys(ctx, s.keys(keys))
	if err != nil {
		return nil, err
	}
	return s.results(rows)
}

func (s indexedSpace) Scan(ctx context.Context, req *sdk.ScanRequest) (*sdk.ScanResponse, error) {
	low, high := s.key(req.Range.GetStart()), prefixEnd(s.prefix)
	if end := req.Range.GetEnd(); len(end) != 0 {
		high = s.key(end)
	}
	if len(high) == 0 {
		return nil, corrupt
	}
	page, err := s.raw.Scan(ctx, &sdk.ScanRequest{Limit: req.Limit, PageToken: req.PageToken, Range: &sdk.KeyRange{Start: low, End: high}})
	if err != nil {
		return nil, err
	}
	if page == nil {
		return nil, corrupt
	}
	for i, row := range page.Records {
		if bytes.Compare(row.GetKey(), low) < 0 || bytes.Compare(row.GetKey(), high) >= 0 {
			return nil, corrupt
		}
		page.Records[i], err = s.local(row)
		if err != nil {
			return nil, err
		}
	}
	return page, nil
}

func (s indexedSpace) Apply(ctx context.Context, req *sdk.ApplyRequest) (*sdk.ApplyResponse, error) {
	// Builders reuse their pending logical keys to reconcile lost replies.
	// Copy the request structure but retain the immutable block payload.
	out := &sdk.ApplyRequest{Checks: make([]*sdk.Check, len(req.Checks)), Mutations: make([]*sdk.Mutation, len(req.Mutations))}
	for i, c := range req.Checks {
		out.Checks[i] = &sdk.Check{Key: s.key(c.Key), Condition: c.Condition, ReadView: c.ReadView}
	}
	for i, m := range req.Mutations {
		out.Mutations[i] = &sdk.Mutation{Key: s.key(m.Key), Operation: m.Operation}
	}
	for _, pub := range req.Publications {
		out.Publications = append(out.Publications, &sdk.Publication{Key: s.key(pub.Key), TopicId: pub.TopicId, RoutingRevision: pub.RoutingRevision, Payload: pub.Payload, Ordinal: pub.Ordinal})
	}
	if proto.Size(out) > (4<<20)-256 {
		return nil, index.ErrLimit
	}
	return s.raw.Apply(ctx, out)
}

func (s *Store) marker() []byte {
	b := binary.BigEndian.AppendUint32([]byte{2}, s.cfg.ID)
	return append(b, s.cfg.Epoch...)
}

// MarkerHandle extracts a routing hint. ValidateMarker checks its full scope.
func MarkerHandle(key []byte) uint32 {
	if len(key) != 6 || key[5] != headTag {
		return 0
	}
	return binary.BigEndian.Uint32(key)
}

func (s *Store) Handle() uint32 { return s.reg.handle }

func (s *Store) ValidateMarker(key, payload []byte) bool {
	return s.notify && s.Handle() != 0 && MarkerHandle(key) == s.Handle() &&
		key[4] > 0 && int(key[4]) <= s.cfg.Partitions && bytes.Equal(payload, s.marker())
}
