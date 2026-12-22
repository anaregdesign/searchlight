package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

var (
	corrupt = index.ErrCorrupt
	restart = errors.New("read point retired")
)

type keyspace interface {
	BatchGet(context.Context, *sdk.BatchGetRequest) (*sdk.BatchGetResponse, error)
	BatchGetKeys(context.Context, [][]byte) ([]*sdk.BatchGetResult, error)
	Scan(context.Context, *sdk.ScanRequest) (*sdk.ScanResponse, error)
	Apply(context.Context, *sdk.ApplyRequest) (*sdk.ApplyResponse, error)
}

// Store binds exactly one immutable index configuration to its immutable history prefix.
type Store struct {
	reg         registration
	cfg         index.Config
	notify      bool
	topic       *sdk.TopicMetadata
	kv          keyspace
	calls       chan struct{}
	maintaining atomic.Bool
	idle        map[string]observation
	stats       counters
	metrics     *metrics
	pages       pageCache
	searches    headReader
}

type observation struct {
	revision string
	since    time.Time
}

type counters struct {
	cacheBytes                                            atomic.Int64
	cacheHits, cacheMisses                                atomic.Uint64
	blocks, bytes, conflicts, uncertain, rejected, oldest atomic.Uint64
	runs                                                  [16]atomic.Uint64
}

var _ index.Backend = (*Store)(nil)

// Stats returns process-local observations. Run gauges follow the last head read.
func (s *Store) Stats() map[string]uint64 {
	var runs, backlog uint64
	for i := range s.cfg.Partitions {
		n := s.stats.runs[i].Load()
		runs += n
		if n >= 8 {
			backlog++
		}
	}
	return map[string]uint64{
		"cache_bytes": uint64(s.stats.cacheBytes.Load()), "cache_hits_total": s.stats.cacheHits.Load(), "cache_misses_total": s.stats.cacheMisses.Load(),
		"blocks_read_total": s.stats.blocks.Load(), "block_bytes_read_total": s.stats.bytes.Load(),
		"write_conflicts_total": s.stats.conflicts.Load(), "unknown_writes_total": s.stats.uncertain.Load(),
		"rejected_generations_total": s.stats.rejected.Load(), "runs": runs, "merge_backlog": backlog,
		"stage_idle_seconds": s.stats.oldest.Load(), "hitch_calls_in_flight": uint64(len(s.calls)),
	}
}

func (s *Store) Config() index.Config {
	c := s.cfg
	c.Fields = slices.Clone(c.Fields)
	c.Epoch = bytes.Clone(c.Epoch)
	return c
}

func manifest(c index.Config) []byte {
	b := putData(binary.BigEndian.AppendUint32([]byte{format, byte(c.Partitions)}, c.ID), []byte(c.Name))
	b = putData(b, []byte(index.Analyzer))
	b = putData(b, []byte("BM25-k1=1.2-b=0.75-nanos-1"))
	for _, f := range c.Fields {
		b = putData(b, []byte(f))
	}
	return append(b, c.Epoch...)
}

func Open(ctx context.Context, space *sdk.Keyspace, cfg index.Config, initialize, notify bool) (*Store, error) {
	if space == nil || space.Name() == "" {
		return nil, index.ErrInvalid
	}
	var topic *sdk.TopicMetadata
	if notify {
		var err error
		topic, err = space.TopicMetadata(ctx, MaintenanceTopic)
		if err != nil {
			return nil, err
		}
		if !validReplay(topic, space.Name()) {
			return nil, index.ErrInvalid
		}
	}
	db, err := registered(ctx, space, cfg, initialize, notify, nil)
	if err == nil {
		db.topic = topic
	}
	return db, err
}

func validReplay(t *sdk.TopicMetadata, name string) bool {
	return t != nil && t.Keyspace == name && t.TopicID == MaintenanceTopic && t.Revision > 0 && len(t.Incarnation) > 0 &&
		t.Partitions == 1 && len(t.Publishers) > 0 && len(t.Groups[MaintenanceGroup]) > 0 && t.RetentionMillis > 0 && t.RetentionBytes > 0 &&
		!t.RetainUntilAck && !slices.Contains(t.ProtectedGroups, MaintenanceGroup) && t.ChangeRange == nil
}

const MaintenanceGroup = "searchlight-maintain"

func (s *Store) Replay() (uint64, []byte) {
	if s.topic == nil {
		return 0, nil
	}
	return s.topic.Revision, bytes.Clone(s.topic.Incarnation)
}

func loadHistory(ctx context.Context, kv keyspace, cfg index.Config) (*Store, error) {
	if err := index.ValidateConfig(cfg); err != nil {
		return nil, err
	}
	s := &Store{cfg: cfg, kv: kv, calls: make(chan struct{}, 8), idle: make(map[string]observation)}
	s.searches.slot = make(chan struct{}, 1)
	s.cfg = s.Config()
	if _, err := s.inspect(ctx, true); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) partitions() []byte {
	ps := make([]byte, s.cfg.Partitions)
	for i := range ps {
		ps[i] = byte(i + 1)
	}
	return ps
}

// inspect reads control records only. The manifest can be adopted once at Open.
func (s *Store) inspect(ctx context.Context, initial bool) ([]head, error) {
	keys := [][]byte{manifestKey}
	for _, p := range s.partitions() {
		keys = append(keys, []byte{p, headTag})
	}
	rs, e := s.batch(ctx, keys)
	if e != nil {
		return nil, e
	}
	if initial && rs[0] == nil {
		return nil, index.ErrMissing
	}
	b := rs[0].GetValue()
	if len(b) < 16 {
		return nil, corrupt
	}
	if initial && len(s.cfg.Epoch) == 0 {
		s.cfg.Epoch = bytes.Clone(b[len(b)-16:])
	}
	if !bytes.Equal(b, manifest(s.cfg)) {
		return nil, index.ErrStale
	}
	hs, e := s.parseHeads(s.partitions(), rs[1:])
	if e != nil || !initial {
		return hs, e
	}
	// A missing or rolled-back allocator can cause reuse of a block identity.
	var alloc [][]byte
	for _, h := range hs {
		alloc = append(alloc, []byte{h.p, allocatorTag})
	}
	rs, e = s.batch(ctx, alloc)
	if e != nil {
		return nil, e
	}
	for i, h := range hs {
		if _, err := allocatorValue(h, rs[i]); err != nil {
			return nil, err
		}
	}
	return hs, nil
}

func (s *Store) Ready(ctx context.Context) error {
	_, e := s.inspect(ctx, false)
	return e
}

func (s *Store) parseHeads(ps []byte, rs []*sdk.Record) ([]head, error) {
	hs := make([]head, len(ps))
	for i, p := range ps {
		h, e := decodeHead(p, rs[i].GetRevision(), rs[i].GetValue())
		if e != nil {
			return nil, e
		}
		hs[i] = h
		s.stats.runs[p-1].Store(uint64(len(h.runs)))
	}
	return hs, nil
}

func (s *Store) heads(ctx context.Context, ps []byte) ([]head, error) {
	keys := make([][]byte, len(ps))
	for i, p := range ps {
		keys[i] = []byte{p, headTag}
	}
	rs, e := s.batch(ctx, keys)
	if e != nil {
		return nil, e
	}
	return s.parseHeads(ps, rs)
}

// The per-store gate also bounds in-flight payloads (each call <=4 MiB).
func (s *Store) enter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case s.calls <- struct{}{}:
		return nil
	default:
		return index.ErrLimit
	}
}

func (s *Store) leave() { <-s.calls }

func translate(err error) error {
	switch {
	case errors.Is(err, sdk.ErrUnknownCommit):
		return err
	case errors.Is(err, sdk.ErrReadViewChanged), errors.Is(err, sdk.ErrTransactionConflict):
		return index.ErrAborted
	case errors.Is(err, sdk.ErrResourceExhausted):
		return index.ErrLimit
	default:
		return err
	}
}

// A cross-shard BatchGet may validate observations with a check-only
// transaction. Its uncertainty never implies a pending Searchlight Write.
func readError(e error) error {
	if errors.Is(e, sdk.ErrUnknownCommit) {
		return sdk.ErrUnavailable
	}
	return translate(e)
}

func unpack(keys [][]byte, rows []*sdk.BatchGetResult) ([]*sdk.Record, error) {
	if len(rows) != len(keys) {
		return nil, corrupt
	}
	result := make([]*sdk.Record, len(keys))
	for i, row := range rows {
		if row == nil {
			return nil, corrupt
		}
		r := row.GetRecord()
		if r != nil && (!bytes.Equal(r.Key, keys[i]) || len(r.Revision) == 0) {
			return nil, corrupt
		}
		result[i] = r
	}
	return result, nil
}

func (s *Store) batch(ctx context.Context, keys [][]byte) ([]*sdk.Record, error) {
	if len(keys) == 0 || len(keys) > maxGroup {
		return nil, index.ErrLimit
	}
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.leave()
	start := s.metrics.started()
	r, e := s.kv.BatchGet(ctx, &sdk.BatchGetRequest{Keys: keys})
	s.metrics.observeHitch("batch_get", start, e)
	if e != nil {
		return nil, readError(e)
	}
	return unpack(keys, r.GetResults())
}

// independent reads do not participate in a common read point. Use for
// immutable blocks or allocator revisions guarded by a later Apply.
func (s *Store) independent(ctx context.Context, keys [][]byte) ([]*sdk.Record, error) {
	if len(keys) == 0 || len(keys) > maxGroup {
		return nil, index.ErrLimit
	}
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.leave()
	start := s.metrics.started()
	rows, e := s.kv.BatchGetKeys(ctx, keys)
	s.metrics.observeHitch("batch_get_keys", start, e)
	if e != nil {
		return nil, readError(e)
	}
	return unpack(keys, rows)
}

func (s *Store) blocks(ctx context.Context, keys [][]byte) ([]*sdk.Record, error) {
	rs, e := s.independent(ctx, keys)
	if e != nil {
		return nil, e
	}
	for _, r := range rs {
		if r != nil {
			if len(r.Value) > maxBlock {
				return nil, corrupt
			}
			s.stats.blocks.Add(1)
			s.stats.bytes.Add(uint64(len(r.Value)))
		}
	}
	return rs, nil
}

func (s *Store) apply(ctx context.Context, req *sdk.ApplyRequest) ([]byte, error) {
	// Reserve headroom for the Keyspace and complete operation envelope.
	if len(req.Checks)+len(req.Mutations)+len(req.Publications) > 128 || proto.Size(req) > (4<<20)-256 {
		return nil, index.ErrLimit
	}
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.leave()
	start := s.metrics.started()
	r, e := s.kv.Apply(ctx, req)
	if e == nil {
		switch {
		case r.GetConditionFailed() != nil:
			e = index.ErrAborted
		case r.GetApplied() == nil:
			e = sdk.ErrUnknownCommit
		}
	}
	s.metrics.observeHitch("apply", start, e)
	if e != nil {
		return nil, translate(e)
	}
	return r.GetApplied().GetRevision(), nil
}

func (s *Store) scan(ctx context.Context, prefix, token []byte, limit uint32) (*sdk.ScanResponse, error) {
	if err := s.enter(ctx); err != nil {
		return nil, err
	}
	defer s.leave()
	req := &sdk.ScanRequest{Limit: limit, PageToken: token}
	if len(prefix) > 0 {
		req.Range = &sdk.KeyRange{Start: prefix, End: prefixEnd(prefix)}
	}
	start := s.metrics.started()
	page, e := s.kv.Scan(ctx, req)
	s.metrics.observeHitch("scan", start, e)
	if e != nil {
		return nil, readError(e)
	}
	if page == nil || len(page.Records) > int(limit) || len(token) > 0 && bytes.Equal(page.NextPageToken, token) {
		return nil, corrupt
	}
	for _, r := range page.Records {
		if len(r.GetRevision()) == 0 || !bytes.HasPrefix(r.GetKey(), prefix) {
			return nil, corrupt
		}
	}
	return page, nil
}

func (s *Store) empty(ctx context.Context, prefix []byte) (bool, error) {
	var token []byte
	for {
		page, e := s.scan(ctx, prefix, token, 1)
		if e != nil {
			return false, e
		}
		if len(page.Records) > 0 {
			return false, nil
		}
		token = page.NextPageToken
		if len(token) == 0 {
			return true, nil
		}
	}
}
