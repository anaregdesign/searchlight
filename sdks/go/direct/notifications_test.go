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
	block <-chan struct{}
}

func (p *eventProbe) Maintain(ctx context.Context) error {
	if p.calls.Add(1) == 1 && p.block != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.block:
		}
	}
	return nil
}

func delivery(trace string) *hitch.Delivery {
	d := &hitch.Delivery{NextOffset: 5, EndOffset: 5 + uint64(len(trace)), AckToken: []byte("range")}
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
		trace string
		names []string
		fail  string
		ack   bool
	}{
		{"aba", []string{"main.a", "main.b"}, "", true},
		{"aba", []string{"main.a", "main.b"}, "main.b", false},
		{"a!", nil, "", false}, {"", nil, "", false},
	} {
		acked, released := 0, 0
		b, names, err := testFeed().prepare(t.Context(), delivery(tc.trace), func(_ context.Context, token []byte) error {
			if string(token) != "range" {
				t.Fatal("wrong token")
			}
			acked++
			return hitch.ErrUnknownCommit
		}, func() { released++ })
		if !slices.Equal(names, tc.names) || (err != nil) != (tc.names == nil) {
			t.Fatal(tc, names, err)
		}
		for _, name := range names {
			if acked != 0 {
				t.Fatal("premature ack")
			}
			err = b.finish(name != tc.fail)
		}
		if (acked == 1) != tc.ack || tc.ack && !errors.Is(err, hitch.ErrUnknownCommit) || b != nil && released != 1 {
			t.Fatal(tc, acked, released, err)
		}
	}
	for _, mut := range []func(*hitch.Delivery){
		func(d *hitch.Delivery) { d.AckToken = nil }, func(d *hitch.Delivery) { d.OffsetExpired = true },
		func(d *hitch.Delivery) { d.Events[1] = nil }, func(d *hitch.Delivery) { d.Events[1].Publication = nil },
		func(d *hitch.Delivery) { d.Events[1].Publication.TopicId = "wrong" },
		func(d *hitch.Delivery) { d.Events[1].Offset++ },
		func(d *hitch.Delivery) { d.Events[1].Publication.RoutingRevision++ },
		func(d *hitch.Delivery) { d.EndOffset-- },
		func(d *hitch.Delivery) { d.OldestOffset = d.NextOffset + 1 },
		func(d *hitch.Delivery) {
			d.NextOffset = ^uint64(0)
			d.Events[0].Offset = d.NextOffset
			d.Events[1].Offset = 0
		},
	} {
		d := delivery("aa")
		mut(d)
		if _, names, e := testFeed().prepare(t.Context(), d, nil, nil); !errors.Is(e, errMarker) || len(names) > 0 {
			t.Fatal("malformed range accepted")
		}
	}
}

func receiver(n int) *Maintenance {
	b := map[string]api.Binding{}
	feeds := map[string]*subscription{}
	for i := range n {
		ns := fmt.Sprintf("t%d", i)
		name := ns + ".a"
		b[name] = api.Binding{Backend: &eventProbe{}}
		feeds[ns] = &subscription{targets: map[uint32]markerTarget{1: {name, func([]byte, []byte) bool { return true }}}}
	}
	if n == 0 {
		b["plain.a"] = api.Binding{Backend: &eventProbe{}}
	}
	return &Maintenance{bindings: b, metrics: api.NewMaintenanceMetrics(b, nil), feeds: feeds}
}

func startPool(t *testing.T, m *Maintenance) *workerpool.Pool {
	t.Helper()
	p, err := workerpool.New(workerpool.Limits{Receivers: 1, Workers: 2, Streams: 1, Controls: 1, Queue: 1, Registrations: len(m.bindings) + 1, Bytes: 40 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if err = m.RegisterWorkers(p, nil); err != nil {
		t.Fatal(err)
	}
	go func() {
		if e := p.Run(t.Context()); e != nil {
			t.Error(e)
		}
	}()
	<-p.Started()
	synctest.Wait()
	return p
}

func TestReceiverIdle(t *testing.T) {
	for _, n := range []int{0, 1, 24, 256} {
		synctest.Test(t, func(t *testing.T) {
			m := receiver(n)
			var opens atomic.Int32
			m.listen = func(ctx context.Context, d *dispatcher) error { opens.Add(1); <-ctx.Done(); return ctx.Err() }
			p := startPool(t, m)
			if !errors.Is(m.ReleaseAssignments(t.Context()), errActive) {
				t.Fatal("release while active")
			}
			time.Sleep(30*time.Second + time.Millisecond)
			synctest.Wait()
			want := min(n, 1)
			st := p.Stats()
			if st.Used != (workerpool.Cost{Receivers: want, Bytes: int64(want) * receiverBytes}) || st.Registered != len(m.bindings)+want || int(opens.Load()) != want {
				t.Fatal(n, st, opens.Load())
			}
			for name, b := range m.bindings {
				calls := b.Backend.(*eventProbe).calls.Load()
				if n > 0 && calls != 2 || n == 0 && calls != 31 {
					t.Fatal(name, calls)
				}
			}
			p.Quiesce()
			<-p.Done()
			if p.Stats().Used != (workerpool.Cost{}) {
				t.Fatal("leaked reservations")
			}
		})
	}
}

func TestBlockedPass(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &eventProbe{}, &eventProbe{}
		gate := make(chan struct{})
		a.block = gate
		bindings := map[string]api.Binding{"main.a": {Backend: a}, "main.b": {Backend: b}}
		f := testFeed()
		m := &Maintenance{bindings: bindings, metrics: api.NewMaintenanceMetrics(bindings, nil), feeds: map[string]*subscription{"main": f}}
		var ack atomic.Int32
		m.listen = func(ctx context.Context, d *dispatcher) error {
			time.Sleep(300 * time.Millisecond)
			if err := d.dispatch(ctx, f, &hitch.MemberDelivery{Delivery: delivery("aba")}, func(context.Context, []byte) error { ack.Add(1); return nil }); err != nil {
				t.Error(err)
			}
			<-ctx.Done()
			return ctx.Err()
		}
		p := startPool(t, m)
		time.Sleep(time.Second)
		synctest.Wait()
		if b.calls.Load() != 2 || a.calls.Load() != 1 || ack.Load() != 0 {
			t.Fatal("blocked unrelated work or confirmed early")
		}
		close(gate)
		synctest.Wait()
		if ack.Load() != 0 {
			t.Fatal("earlier pass confirmed delivery")
		}
		time.Sleep(300 * time.Millisecond)
		synctest.Wait()
		if a.calls.Load() != 2 || ack.Load() != 1 {
			t.Fatal("omitted repeated target", a.calls.Load(), ack.Load())
		}
		p.Quiesce()
		<-p.Done()
	})
}

func TestNotifyIsolatedReconciliation(t *testing.T) { checkWake(t, false) }
func TestExpiryAndReplacement(t *testing.T)         { checkWake(t, true) }
func checkWake(t *testing.T, gap bool) {
	synctest.Test(t, func(t *testing.T) {
		m := receiver(2)
		var ack atomic.Int32
		m.listen = func(ctx context.Context, d *dispatcher) error {
			time.Sleep(300 * time.Millisecond)
			if gap {
				d.expired(m.feeds["t0"])
				time.Sleep(300 * time.Millisecond)
			}
			old, cancel := context.WithCancel(ctx)
			cancel()
			for _, session := range []context.Context{old, ctx} {
				if e := d.dispatch(session, m.feeds["t0"], &hitch.MemberDelivery{Delivery: delivery("aa")}, func(context.Context, []byte) error { ack.Add(1); return nil }); e != nil {
					t.Error(e)
				}
				time.Sleep(300 * time.Millisecond)
			}
			<-ctx.Done()
			return ctx.Err()
		}
		p := startPool(t, m)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		want := int32(3)
		if gap {
			want++
		}
		if a, b := m.bindings["t0.a"].Backend.(*eventProbe), m.bindings["t1.a"].Backend.(*eventProbe); a.calls.Load() != want || b.calls.Load() != 1 || ack.Load() != 1 {
			t.Fatal(a.calls.Load(), b.calls.Load(), ack.Load())
		}
		p.Quiesce()
		<-p.Done()
	})
}

func TestReceiverShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := receiver(1)
		var attempts atomic.Int32
		joined := make(chan struct{})
		m.listen = func(ctx context.Context, d *dispatcher) error {
			if attempts.Add(1) == 1 {
				return hitch.ErrUnknownCommit
			}
			<-ctx.Done()
			close(joined)
			return ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- m.RunWorkers(ctx, nil) }()
		time.Sleep(time.Second + time.Millisecond)
		synctest.Wait()
		if attempts.Load() != 2 {
			t.Fatal("no retry")
		}
		cancel()
		if err := <-done; err != context.Canceled {
			t.Fatal(err)
		}
		select {
		case <-joined:
		default:
			t.Fatal("reader not joined")
		}
	})
}

func TestReleaseFencing(t *testing.T) {
	epoch := uint64(3)
	pin := hitch.Subscription{ClusterIncarnation: []byte("cluster"), Generation: 42, RoutingRevision: 10, Consumer: "one", ExpectedAssignmentEpoch: &epoch}
	state := func() *hitch.ClusterInspectResponse {
		return &hitch.ClusterInspectResponse{Incarnation: []byte("cluster"), Generation: 42, RoutingRevision: 10, Epoch: 3, Owner: "one"}
	}
	if !owns(pin, state()) {
		t.Fatal("owner missing")
	}
	for _, change := range []func(*hitch.ClusterInspectResponse){
		func(s *hitch.ClusterInspectResponse) { s.Epoch++ },
		func(s *hitch.ClusterInspectResponse) { s.Generation++ },
		func(s *hitch.ClusterInspectResponse) { s.RoutingRevision++ },
		func(s *hitch.ClusterInspectResponse) { s.Incarnation = nil },
		func(s *hitch.ClusterInspectResponse) { s.Owner = "two" },
	} {
		other := state()
		change(other)
		if owns(pin, other) {
			t.Fatal("attempted stale release")
		}
	}
}

func TestReleaseRecovery(t *testing.T) {
	for _, tc := range []struct {
		name      string
		batchErr  error
		retryErr  error
		changedAt int
		wantRetry bool
		wantErr   error
	}{
		{name: "unavailable", batchErr: hitch.ErrUnavailable, wantRetry: true},
		{name: "replaced before retry", batchErr: hitch.ErrUnavailable, changedAt: 2},
		{name: "replaced during retry", batchErr: hitch.ErrUnavailable, retryErr: hitch.ErrUnavailable, changedAt: 3, wantRetry: true},
		{name: "still owned after retry", batchErr: hitch.ErrUnavailable, retryErr: hitch.ErrUnavailable, wantRetry: true, wantErr: hitch.ErrUnavailable},
		{name: "permission denied", batchErr: hitch.ErrPermissionDenied, wantErr: hitch.ErrPermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			epoch := uint64(3)
			sub := hitch.Subscription{ClusterIncarnation: []byte("cluster"), Generation: 42, RoutingRevision: 10,
				Consumer: "one", ExpectedAssignmentEpoch: &epoch}
			pins := []hitch.AssignmentPosition{{Keyspace: "searchlight.confirmed", Subscription: sub},
				{Keyspace: "searchlight.uncertain", Subscription: sub}}
			inspections, releases := 0, 0
			inspect := func(_ context.Context, positions []hitch.AssignmentPosition) ([]hitch.AssignmentResult, error) {
				inspections++
				if inspections != 1 && (len(positions) != 1 || positions[0].Keyspace != pins[1].Keyspace) {
					t.Fatal("reinspected a confirmed position", positions)
				}
				states := make([]hitch.AssignmentResult, len(positions))
				for i := range states {
					s := &hitch.ClusterInspectResponse{Incarnation: []byte("cluster"), Generation: 42, RoutingRevision: 10, Epoch: 3, Owner: "one"}
					if tc.changedAt == inspections {
						s.Epoch++
					}
					states[i] = hitch.AssignmentResult{Confirmed: true, State: s}
				}
				return states, nil
			}
			release := func(_ context.Context, positions []hitch.AssignmentPosition) ([]hitch.AssignmentResult, error) {
				releases++
				if releases == 1 {
					if len(positions) != 2 {
						t.Fatal("initial release was not batched", positions)
					}
					return []hitch.AssignmentResult{{Confirmed: true}, {Attempted: true, Err: tc.batchErr}}, nil
				}
				if releases > 2 || !tc.wantRetry || inspections != 2 || len(positions) != 1 ||
					positions[0].Keyspace != pins[1].Keyspace || !owns(positions[0].Subscription,
					&hitch.ClusterInspectResponse{Incarnation: []byte("cluster"), Generation: 42, RoutingRevision: 10, Epoch: 3, Owner: "one"}) {
					t.Fatal("retry without the verified original pin", positions)
				}
				return []hitch.AssignmentResult{{Attempted: true, Confirmed: tc.retryErr == nil, Err: tc.retryErr}}, nil
			}
			if err := releaseObserved(t.Context(), pins, inspect, release); !errors.Is(err, tc.wantErr) {
				t.Fatalf("release error: %v, want %v", err, tc.wantErr)
			}
			if (releases == 2) != tc.wantRetry {
				t.Fatalf("release calls: %d", releases)
			}
		})
	}
}

func TestStandaloneReceiverIdle(t *testing.T) {
	for _, n := range []int{0, 1, 24, 256} {
		synctest.Test(t, func(t *testing.T) {
			m := receiver(n)
			var opens atomic.Int32
			m.listen = func(ctx context.Context, d *dispatcher) error { opens.Add(1); <-ctx.Done(); return ctx.Err() }
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- m.RunWorkers(ctx, nil) }()
			synctest.Wait()
			p := m.pool.Load()
			if p == nil {
				t.Fatal("missing standalone pool")
			}
			time.Sleep(30*time.Second + time.Millisecond)
			synctest.Wait()
			used := p.Stats().Used
			want := min(n, 1)
			if used != (workerpool.Cost{Receivers: want, Bytes: int64(want) * receiverBytes}) || int(opens.Load()) != want {
				t.Fatal(n, used, opens.Load())
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) || p.Stats().Used != (workerpool.Cost{}) {
				t.Fatal("standalone join", n, err, p.Stats().Used)
			}
		})
	}
}
