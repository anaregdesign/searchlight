package direct

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anaregdesign/camp/workerpool"
	cluster "github.com/anaregdesign/hitch/pb/hitch/cluster/v1"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

type eventProbe struct {
	index.Backend
	calls atomic.Int32
}

func (p *eventProbe) Maintain(context.Context) error { p.calls.Add(1); return nil }

func delivery(trace string) *hitch.Delivery {
	d := &hitch.Delivery{NextOffset: 5, AckToken: []byte("range")}
	for i, ch := range trace {
		handle := byte(1)
		if ch == 'b' {
			handle = 2
		}
		d.Events = append(d.Events, &cluster.TopicEvent{Offset: 5 + uint64(i), Publication: &hitch.Publication{TopicId: store.MaintenanceTopic, Key: []byte{0, 0, 0, handle, 1, 0x10}, Payload: []byte{byte(ch)}}})
	}
	return d
}

func testFeed() *subscription {
	valid := func(_, v []byte) bool { return string(v) != "!" }
	return &subscription{targets: map[uint32]markerTarget{1: {"main.a", valid}, 2: {"main.b", valid}}}
}

func TestDeliveryCoalescesAndConfirmsOnlySuccess(t *testing.T) {
	for _, tc := range []struct {
		trace, fail string
		want        []string
		ack         bool
	}{
		{"aba", "", []string{"main.a", "main.b"}, true},
		{"aba", "main.b", []string{"main.a", "main.b"}, false},
		{"a!", "", nil, false}, {"", "", nil, false},
	} {
		var names []string
		acked := false
		err := testFeed().consume(t.Context(), delivery(tc.trace), func(name string) error {
			names = append(names, name)
			if name == tc.fail {
				return index.ErrAborted
			}
			return nil
		}, func(_ context.Context, token []byte) error {
			if string(token) != "range" || acked {
				t.Fatal("wrong token")
			}
			acked = true
			return hitch.ErrUnknownCommit
		})
		if !slices.Equal(tc.want, names) || acked != tc.ack || acked && !errors.Is(err, hitch.ErrUnknownCommit) {
			t.Fatal(tc, names, acked, err)
		}
	}
}

func TestNotifyIsolatedReconciliation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &eventProbe{}, &eventProbe{}
		bindings := map[string]api.Binding{"main.a": {Backend: a}, "main.b": {Backend: b}}
		feed := testFeed()
		var attempts, acks atomic.Int32
		feed.receive = func(ctx context.Context) (*hitch.Delivery, func(context.Context, []byte) error, error) {
			if attempts.Add(1) > 1 {
				<-ctx.Done()
				return nil, nil, ctx.Err()
			}
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(300 * time.Millisecond):
			}
			return delivery("aa"), func(context.Context, []byte) error { acks.Add(1); return nil }, nil
		}
		m := &Maintenance{bindings: bindings, metrics: api.NewMaintenanceMetrics(bindings, nil), feeds: map[string]*subscription{"main": feed}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		pool, err := workerpool.New(workerpool.Limits{Workers: 1, Streams: 1, Controls: 1, Queue: 1, Registrations: 8, Bytes: 64 << 20})
		if err != nil {
			t.Fatal(err)
		}
		if err = m.RegisterWorkers(pool, nil); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- pool.Run(ctx) }()
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if a.calls.Load() != 2 || b.calls.Load() != 1 || acks.Load() != 1 {
			t.Fatal(a.calls.Load(), b.calls.Load(), acks.Load())
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestExpiryAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &eventProbe{}, &eventProbe{}
		bindings := map[string]api.Binding{"main.a": {Backend: a}, "main.b": {Backend: b}}
		feed := testFeed()
		var attempts atomic.Int32
		feed.receive = func(ctx context.Context) (*hitch.Delivery, func(context.Context, []byte) error, error) {
			if attempts.Add(1) == 1 {
				time.Sleep(300 * time.Millisecond)
				return nil, nil, hitch.ErrOffsetExpired
			}
			return delivery("ab"), func(ctx context.Context, token []byte) error { return nil }, nil
		}
		m := &Maintenance{bindings: bindings, metrics: api.NewMaintenanceMetrics(bindings, nil), feeds: map[string]*subscription{"main": feed}}
		var expired atomic.Bool
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- m.RunWorkers(ctx, func(e error) {
				if errors.Is(e, hitch.ErrOffsetExpired) {
					expired.Store(true)
				}
			})
		}()
		time.Sleep(time.Second)
		synctest.Wait()
		if !expired.Load() || a.calls.Load() != 2 || b.calls.Load() != 2 || attempts.Load() != 1 {
			t.Fatal(expired.Load(), a.calls.Load(), b.calls.Load(), attempts.Load())
		}
		time.Sleep(400 * time.Millisecond)
		synctest.Wait()
		if a.calls.Load() != 3 || b.calls.Load() != 3 {
			t.Fatal(a.calls.Load(), b.calls.Load())
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
