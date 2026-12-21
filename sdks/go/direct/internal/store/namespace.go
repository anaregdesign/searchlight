package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// The all-zero range contains the high water mark, active registrations
// and immutable epoch records. All-ones has no finite successor.
var headerKey = []byte{0, 0, 0, 0, 'H'}
var magic = []byte{'S', 'L', 2}

func activeKey(name string) []byte { return append([]byte{0, 0, 0, 0, 'I'}, name...) }
func epochKey(epoch []byte) []byte { return append([]byte{0, 0, 0, 0, 'E'}, epoch...) }

func NextHandle(last uint32) (uint32, error) {
	if last >= math.MaxUint32-1 {
		return 0, index.ErrLimit
	}
	return last + 1, nil
}

type registration struct {
	id, handle    uint32
	epoch, source []byte
	name          string
}

func (r registration) encode() []byte {
	b := binary.BigEndian.AppendUint32(nil, r.id)
	b = binary.BigEndian.AppendUint32(b, r.handle)
	b = append(b, r.epoch...)
	b = append(b, byte(len(r.source)))
	b = append(b, r.source...)
	return append(b, r.name...)
}

func decodeRegistration(record *sdk.Record, name string, last uint32) (registration, error) {
	b := record.GetValue()
	if len(b) < 26 || b[24] != 0 && b[24] != 16 || len(b) != 25+int(b[24])+len(name) || string(b[25+int(b[24]):]) != name {
		return registration{}, corrupt
	}
	r := registration{id: binary.BigEndian.Uint32(b), handle: binary.BigEndian.Uint32(b[4:]), epoch: b[8:24], source: b[25 : 25+int(b[24])], name: name}
	if r.id == 0 || r.handle < r.id || r.handle > last || r.handle == math.MaxUint32 {
		return registration{}, corrupt
	}
	return r, nil
}

func (r registration) scoped(space keyspace) indexedSpace {
	return indexedSpace{space, binary.BigEndian.AppendUint32(nil, r.handle)}
}

func admin(space keyspace) *Store { return &Store{kv: space, calls: make(chan struct{}, 1)} }

func (s *Store) registration(ctx context.Context, cfg index.Config, initialize bool, source []byte) (registration, error) {
	if err := index.ValidateConfig(cfg); err != nil {
		return registration{}, err
	}
	active := activeKey(cfg.Name)
	if len(cfg.Epoch) == 0 && initialize {
		// Keep the generated identity across uncertain allocation outcomes.
		cfg.Epoch = make([]byte, 16)
		rand.Read(cfg.Epoch)
		return s.resolve(ctx, cfg, initialize, source, active, true)
	}
	return s.resolve(ctx, cfg, initialize, source, active, false)
}

// Allocate each history and all its initial records in a single decision.
// A shadow rebuild reserves its epoch but leaves the active pointer alone.
func (s *Store) resolve(ctx context.Context, cfg index.Config, initialize bool, source, active []byte, generated bool) (registration, error) {
	var zero registration
	for range 8 {
		rows, err := s.batch(ctx, [][]byte{headerKey, active})
		if err != nil {
			return zero, err
		}
		head, current := rows[0], rows[1]
		var last uint32
		if head == nil {
			if current != nil {
				return zero, corrupt
			}
			if !initialize || len(source) != 0 {
				return zero, index.ErrMissing
			}
			empty, err := s.empty(ctx, nil)
			if err != nil {
				return zero, err
			}
			if !empty {
				// A concurrent initializer may have installed the header.
				again, err := s.batch(ctx, [][]byte{headerKey})
				if err != nil {
					return zero, err
				}
				if again[0] != nil {
					continue
				}
				return zero, corrupt
			}
		} else {
			if len(head.Value) != 7 || !bytes.HasPrefix(head.Value, magic) {
				return zero, corrupt
			}
			last = binary.BigEndian.Uint32(head.Value[3:])
			if last == 0 || last == math.MaxUint32 {
				return zero, corrupt
			}
		}
		var original registration
		if current != nil {
			original, err = decodeRegistration(current, cfg.Name, last)
			if err != nil {
				return zero, err
			}
			known, err := s.batch(ctx, [][]byte{epochKey(original.epoch)})
			if err != nil {
				return zero, err
			}
			if !bytes.Equal(known[0].GetValue(), current.Value) {
				return zero, corrupt
			}
			if len(source) == 0 {
				if !generated && len(cfg.Epoch) != 0 && !bytes.Equal(original.epoch, cfg.Epoch) {
					return zero, index.ErrStale
				}
				return original, nil
			}
			if !bytes.Equal(source, original.epoch) {
				return zero, index.ErrStale
			}
		} else if !initialize || len(source) != 0 {
			return zero, index.ErrMissing
		}

		reserved := epochKey(cfg.Epoch)
		existing, err := s.batch(ctx, [][]byte{reserved})
		if err != nil {
			return zero, err
		}
		if existing[0] != nil {
			if len(source) == 0 {
				// A successful concurrent registration must be re-read with its active record.
				again, err := s.batch(ctx, [][]byte{active})
				if err != nil {
					return zero, err
				}
				if again[0] != nil {
					continue
				}
				return zero, index.ErrExists
			}
			r, err := decodeRegistration(existing[0], cfg.Name, last)
			if err != nil || r.id != original.id || !bytes.Equal(r.source, source) || !bytes.Equal(r.epoch, cfg.Epoch) {
				return zero, index.ErrStale
			}
			return r, nil
		}
		handle, err := NextHandle(last)
		if err != nil {
			return zero, err
		}
		r := registration{id: handle, handle: handle, epoch: cfg.Epoch, source: source, name: cfg.Name}
		if current != nil {
			r.id = original.id
		}
		cfg.ID = r.id
		scope := r.scoped(s.kv)
		empty, err := s.empty(ctx, scope.prefix)
		if err != nil {
			return zero, err
		}
		if !empty {
			continue
		}
		var req sdk.ApplyRequest
		insert := func(k, v []byte) {
			req.Checks = append(req.Checks, sdk.CheckAbsent(k))
			req.Mutations = append(req.Mutations, sdk.PutMutation(k, v))
		}
		header := binary.BigEndian.AppendUint32(bytes.Clone(magic), handle)
		if head == nil {
			insert(headerKey, header)
		} else {
			req.Checks = append(req.Checks, sdk.CheckRevision(headerKey, head.Revision))
			req.Mutations = append(req.Mutations, sdk.PutMutation(headerKey, header))
		}
		insert(reserved, r.encode())
		if current == nil {
			insert(active, r.encode())
		} else {
			req.Checks = append(req.Checks, sdk.CheckRevision(active, current.Revision))
		}
		initialRecords(cfg, func(k, v []byte) { insert(scope.key(k), v) })
		_, err = s.apply(ctx, &req)
		if err == nil {
			return r, nil
		}
		if !errors.Is(err, index.ErrAborted) && !errors.Is(err, sdk.ErrUnknownCommit) {
			return zero, err
		}
	}
	return zero, index.ErrAborted
}

func initialRecords(c index.Config, insert func([]byte, []byte)) {
	insert(manifestKey, manifest(c))
	for p := byte(1); p <= byte(c.Partitions); p++ {
		h := head{p: p}
		insert(h.key(), h.encode())
		insert([]byte{p, allocatorTag}, make([]byte, 8))
	}
}

func registered(ctx context.Context, space keyspace, cfg index.Config, init, notify bool, source []byte) (*Store, error) {
	reg, err := admin(space).registration(ctx, cfg, init, source)
	if err != nil {
		return nil, err
	}
	cfg.ID, cfg.Epoch = reg.id, reg.epoch
	s, err := loadHistory(ctx, reg.scoped(space), cfg)
	if err != nil {
		return nil, err
	}
	s.notify = notify
	s.reg = reg
	return s, nil
}

// Rebuild verifies the current source and prepares a private, resumable
// history. The operator fences foreground writes and maintenance throughout.
func Rebuild(ctx context.Context, space keyspace, src, dest index.Config, copyFrozen func(context.Context, *Store, *Store) error) error {
	a := admin(space)
	source, err := registered(ctx, space, src, false, false, nil)
	if errors.Is(err, index.ErrStale) {
		// A lost activation response is safe to retry only for this exact pair.
		current, e := registered(ctx, space, dest, false, false, nil)
		if e == nil && bytes.Equal(current.reg.source, src.Epoch) {
			return nil
		}
	}
	if err != nil {
		return err
	}
	shadow, err := registered(ctx, space, dest, true, false, src.Epoch)
	if err != nil {
		return err
	}
	if err = copyFrozen(ctx, source, shadow); err != nil {
		return err
	}
	key := activeKey(src.Name)
	rows, err := a.batch(ctx, [][]byte{key})
	if err != nil {
		return err
	}
	if !bytes.Equal(rows[0].GetValue(), source.reg.encode()) {
		return index.ErrStale
	}
	_, err = a.apply(ctx, &sdk.ApplyRequest{Checks: []*sdk.Check{sdk.CheckRevision(key, rows[0].Revision)}, Mutations: []*sdk.Mutation{sdk.PutMutation(key, shadow.reg.encode())}})
	return err
}
