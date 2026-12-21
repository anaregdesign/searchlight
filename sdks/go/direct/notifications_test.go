package direct

import (
	"context"
	"errors"
	"fmt"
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

func TestNamespaceRotation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = 24
		bindings := map[string]api.Binding{}
		feeds := map[string]*subscription{}
		var checks [n]atomic.Int32
		var acks [n]atomic.Int32
		var probes [n]eventProbe
		pool, err := workerpool.New(workerpool.Limits{Workers: 1, Streams: 1, Controls: 1, Queue: 1, Registrations: n * 2, Bytes: 32 << 20})
		if err != nil {
			t.Fatal(err)
		}
		for i := range n {
			ns := fmt.Sprintf("tenant%d", i)
			name := ns + ".a"
			bindings[name] = api.Binding{Backend: &probes[i]}
			feeds[ns] = &subscription{targets: map[uint32]markerTarget{1: {name, func([]byte, []byte) bool { return true }}}, receive: func(ctx context.Context) (*hitch.Delivery, func(context.Context, []byte) error, error) {
				turn := checks[i].Add(1)
				// Rotate blocked, idle and active streams under one slot.
				if i%3 == 0 {
					<-ctx.Done()
					return nil, nil, ctx.Err()
				}
				time.Sleep(350 * time.Millisecond)
				if i%3 == 1 || turn > 1 {
					return nil, nil, nil
				}
				return delivery("aa"), func(context.Context, []byte) error { acks[i].Add(1); return nil }, nil
			}}
		}
		m := &Maintenance{bindings: bindings, metrics: api.NewMaintenanceMetrics(bindings, nil), feeds: feeds}
		if err = m.RegisterWorkers(pool, nil); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- pool.Run(ctx) }()
		<-pool.Started()
		for range 120 {
			time.Sleep(time.Second)
			s := pool.Stats()
			if s.Used.Streams > 1 || s.Used.Workers > 1 || s.Used.Controls > 1 || s.Used.Bytes > 32<<20 || s.Running > 2 || s.Registered != n*2 {
				t.Fatal("budget", s)
			}
		}
		synctest.Wait()
		for i := range n {
			if checks[i].Load() == 0 || probes[i].calls.Load() < 2 || i%3 == 2 && acks[i].Load() != 1 {
				t.Errorf("target %d: checks=%d passes=%d acks=%d", i, checks[i].Load(), probes[i].calls.Load(), acks[i].Load())
			}
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := pool.Stats().Used; got != (workerpool.Cost{}) {
			t.Fatal(got)
		}
	})
}
