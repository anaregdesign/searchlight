package direct

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"time"

	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

var (
	errMarker = errors.New("invalid maintenance delivery")
	errPass   = errors.New("maintenance pass failed")
)

type markerTarget struct {
	name     string
	validate func([]byte, []byte) bool
}

type subscription struct {
	space    *hitch.Keyspace
	position hitch.AssignmentPosition
	targets  map[uint32]markerTarget
	// Only the reader writes this field. Release runs after the pool joins.
	observed atomic.Pointer[hitch.AssignmentPosition]
}

const receiverBytes = 8 << 20

// A range holds one SDK credit. Tasks share the same range, and each takes
// responsibility for one completion. A discarded or failed task vetoes ACK.
type batch struct {
	session   context.Context
	deadline  time.Time
	token     []byte
	ack       func(context.Context, []byte) error
	release   func()
	remaining atomic.Int32
	failed    atomic.Bool
}

func (b *batch) finish(ok bool) error {
	if !ok {
		b.failed.Store(true)
	}
	if b.remaining.Add(-1) != 0 {
		return nil
	}
	defer b.release()
	if b.failed.Load() {
		return errPass
	}
	ctx, cancel := context.WithDeadline(b.session, b.deadline)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	return b.ack(ctx, b.token)
}

// Validate the whole range before scheduling the first task.
func (s *subscription) prepare(ctx context.Context, d *hitch.Delivery, ack func(context.Context, []byte) error, release func()) (*batch, []string, error) {
	if d == nil || len(d.Events) == 0 || len(d.AckToken) == 0 || d.OffsetExpired || len(d.Events) > 8 || d.NextOffset < d.OldestOffset ||
		math.MaxUint64-d.NextOffset < uint64(len(d.Events)) || d.EndOffset < d.NextOffset+uint64(len(d.Events)) {
		return nil, nil, errMarker
	}
	var names []string
	seen := map[string]bool{}
	for i, ev := range d.Events {
		pub := ev.GetPublication()
		target, ok := s.targets[store.MarkerHandle(pub.GetKey())]
		if !ok || pub.GetTopicId() != store.MaintenanceTopic ||
			pub.GetRoutingRevision() != s.position.Subscription.RoutingRevision || ev.Offset != d.NextOffset+uint64(i) || !target.validate(pub.Key, pub.Payload) {
			return nil, nil, errMarker
		}
		if !seen[target.name] {
			seen[target.name] = true
			names = append(names, target.name)
		}
	}
	b := &batch{session: ctx, deadline: time.Now().Add(24 * time.Second), token: d.AckToken, ack: ack, release: release}
	b.remaining.Store(int32(len(names)))
	return b, names, nil
}

type dispatcher struct {
	jobs      map[string]*work
	pool      *workerpool.Pool
	report    func(error)
	recovered bool
}

func (d *dispatcher) dispatch(ctx context.Context, feed *subscription, frame *hitch.MemberDelivery, ack func(context.Context, []byte) error) error {
	b, names, err := feed.prepare(ctx, frame.Delivery, ack, frame.Release)
	if err != nil {
		frame.Release()
		return err
	}
	for _, name := range names {
		slot := &d.jobs[name].pending
		// A superseded session may still have a scheduled task. Never use its
		// token for this delivery. A live member has only one frame at a time.
		if old := slot.Swap(b); old != nil {
			d.report(old.finish(false))
		}
		if err := d.pool.Wake("searchlight/index/" + name); err != nil && slot.CompareAndSwap(b, nil) {
			d.report(b.finish(false))
		}
	}
	return nil
}

func (s *subscription) gap(wake func(string)) {
	for _, target := range s.targets {
		wake(target.name)
	}
}

func (d *dispatcher) expired(feed *subscription) {
	d.report(hitch.ErrOffsetExpired)
	feed.gap(func(name string) { _ = d.pool.Wake("searchlight/index/" + name) })
}
