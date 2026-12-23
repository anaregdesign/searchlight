package direct

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

type maintenanceFault struct {
	index.Backend
	fault func() error
}

func (b maintenanceFault) Maintain(ctx context.Context) error {
	if err := b.Backend.Maintain(ctx); err != nil {
		return err
	}
	return b.fault()
}

func TestMaintenanceQueuedACKBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		delay time.Duration
		stale bool
		fail  error
		ack   int32
	}{
		{"before", 24*time.Second - time.Nanosecond, false, nil, 1},
		{"equal", 24 * time.Second, false, nil, 0},
		{"after", 24*time.Second + time.Nanosecond, false, nil, 0},
		{"stale", time.Second, true, nil, 0},
		{"partial-transient", time.Second, false, hitch.ErrUnavailable, 0},
		{"partial-terminal", time.Second, false, index.ErrCorrupt, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, b := &eventProbe{}, &eventProbe{}
				var failing, blocked atomic.Bool
				bindings := map[string]api.Binding{
					"main.a": {Backend: a},
					"main.b": {Backend: maintenanceFault{b, func() error {
						if failing.Load() {
							return tc.fail
						}
						return nil
					}}},
				}
				feed := testFeed()
				validated := 0
				feed.targets[1] = markerTarget{"main.a", func([]byte, []byte) bool {
					if validated == 0 {
						time.Sleep(2 * time.Second)
					}
					validated++
					return true
				}}
				m := &Maintenance{bindings: bindings, metrics: api.NewMaintenanceMetrics(bindings, nil), feeds: map[string]*subscription{"main": feed}}
				dispatchers := make(chan *dispatcher, 1)
				m.listen = func(ctx context.Context, d *dispatcher) error {
					dispatchers <- d
					<-ctx.Done()
					return ctx.Err()
				}
				p, err := workerpool.New(workerpool.Limits{Workers: 1, Receivers: 1, Controls: 1, Streams: 1, Queue: 1, Registrations: 4, Bytes: 24 << 20})
				if err != nil {
					t.Fatal(err)
				}
				gate := make(chan struct{})
				err = p.Register(workerpool.Task{ID: "blocker", Cost: workerpool.Cost{Workers: 1}, Step: func(ctx context.Context) workerpool.Result {
					if blocked.Load() {
						select {
						case <-gate:
						case <-ctx.Done():
						}
					}
					return workerpool.Result{}
				}})
				if err != nil {
					t.Fatal(err)
				}
				if err = m.RegisterWorkers(p, nil); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- p.Run(t.Context()) }()
				d := <-dispatchers
				synctest.Wait()
				if a.calls.Load() != 1 || b.calls.Load() != 1 {
					t.Fatal("startup passes missing")
				}
				blocked.Store(true)
				if err = p.Wake("blocker"); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				session, revoke := context.WithCancel(t.Context())
				defer revoke()
				var ack atomic.Int32
				var ackAt time.Time
				start := time.Now()
				err = d.dispatch(session, feed, &hitch.MemberDelivery{Delivery: delivery("aba")}, func(ctx context.Context, token []byte) error {
					if ctx.Err() != nil || string(token) != "range" {
						t.Error("invalid ACK")
					}
					ackAt = time.Now()
					ack.Add(1)
					return nil
				})
				if err != nil || validated != 2 || time.Since(start) != 2*time.Second {
					t.Fatal("validation did not precede budget", validated, err)
				}
				dispatched := time.Now()
				failing.Store(true)
				if tc.stale {
					revoke()
				}
				time.Sleep(tc.delay)
				synctest.Wait()
				if ack.Load() != 0 || a.calls.Load() != 1 || b.calls.Load() != 1 {
					t.Fatal("queue time excluded or old pass confirmed delivery")
				}
				close(gate)
				synctest.Wait()
				if ack.Load() != tc.ack || tc.ack == 1 && ackAt.Sub(dispatched) != tc.delay {
					t.Fatal("ACK boundary", ack.Load(), ackAt.Sub(dispatched))
				}
				if tc.fail == nil && (a.calls.Load() != 2 || b.calls.Load() != 2) {
					t.Fatal("not one fresh pass per distinct target", a.calls.Load(), b.calls.Load())
				}
				p.Quiesce()
				<-p.Done()
				err = <-done
				wantErr := error(nil)
				if errors.Is(tc.fail, index.ErrCorrupt) {
					wantErr = index.ErrCorrupt
				}
				if !errors.Is(err, wantErr) {
					t.Fatal("pool result", err)
				}
				if p.Stats().Used != (workerpool.Cost{}) {
					t.Fatal("reservations leaked")
				}
				t.Logf("validation=2s queue=%s distinct=2 ack_attempts=%d stale=%t failure=%v", tc.delay, ack.Load(), tc.stale, tc.fail)
			})
		})
	}
}

func TestMaintenanceRetryFloorAndLostNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := receiver(2)
		a := m.bindings["t0.a"].Backend.(*eventProbe)
		b := m.bindings["t1.a"].Backend.(*eventProbe)
		var fault atomic.Bool
		binding := m.bindings["t0.a"]
		binding.Backend = maintenanceFault{a, func() error {
			if fault.Swap(false) {
				return hitch.ErrUnavailable
			}
			return nil
		}}
		m.bindings["t0.a"] = binding
		m.listen = func(ctx context.Context, _ *dispatcher) error { <-ctx.Done(); return ctx.Err() }
		p := startPool(t, m)
		fault.Store(true)
		for range 2 {
			if err := p.Wake("searchlight/index/t0.a"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(125 * time.Millisecond)
			synctest.Wait()
		}
		if a.calls.Load() != 2 || b.calls.Load() != 1 {
			t.Fatal("250ms hint floor")
		}
		for range 7 {
			if err := p.Wake("searchlight/index/t0.a"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(125 * time.Millisecond)
			synctest.Wait()
		}
		if a.calls.Load() != 2 {
			t.Fatal("early transient retry")
		}
		time.Sleep(125*time.Millisecond - time.Nanosecond)
		synctest.Wait()
		if a.calls.Load() != 2 {
			t.Fatal("retry before equality")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if a.calls.Load() != 3 {
			t.Fatal("missing one-second retry")
		}
		// No dispatch for t1: its independent reconciliation must still run.
		time.Sleep(30*time.Second - 1250*time.Millisecond)
		synctest.Wait()
		if b.calls.Load() != 2 || a.calls.Load() != 3 {
			t.Fatal("lost hint prevented reconciliation or deadline changed")
		}
		p.Quiesce()
		<-p.Done()
		before := a.calls.Load() + b.calls.Load()
		time.Sleep(time.Minute)
		synctest.Wait()
		if a.calls.Load()+b.calls.Load() != before {
			t.Fatal("work after join")
		}
		t.Log("hint_floor=250ms transient_retry=1s dropped_target_reconciled_at=30s post_join_passes=0")
	})
}

func TestMaintenanceRegistrationBudget(t *testing.T) {
	for _, namespaces := range []int{1, 10} {
		for _, events := range []bool{false, true} {
			for _, short := range []bool{false, true} {
				m := receiver(namespaces)
				if !events {
					m.feeds = nil
				}
				bytes := int64(maintenanceBytes)
				if events {
					bytes += receiverBytes
				}
				if short {
					bytes--
				}
				p, err := workerpool.New(workerpool.Limits{Workers: 1, Receivers: 1, Streams: 1, Controls: 1, Queue: 1, Registrations: 11, Bytes: bytes})
				if err != nil {
					t.Fatal(err)
				}
				err = m.RegisterWorkers(p, nil)
				if (err != nil) != short {
					t.Fatalf("namespaces=%d events=%t bytes=%d err=%v", namespaces, events, bytes, err)
				}
				p.Drain()
				<-p.Done()
			}
			m := receiver(namespaces)
			p, err := workerpool.New(workerpool.Limits{Workers: 1, Streams: 1, Controls: 1, Queue: 1, Registrations: 11, Bytes: maintenanceBytes + receiverBytes})
			if err != nil {
				t.Fatal(err)
			}
			if err := m.RegisterWorkers(p, nil); err == nil {
				t.Fatal("accepted one Receiver slot short", namespaces)
			}
			p.Drain()
			<-p.Done()
		}
	}
}

func TestMaintenanceOffsetExpiryScope(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := receiver(2)
		extra, polling := &eventProbe{}, &eventProbe{}
		m.bindings["t0.b"] = api.Binding{Backend: extra}
		m.bindings["t0.polling"] = api.Binding{Backend: polling}
		m.feeds["t0"].targets[2] = markerTarget{"t0.b", func([]byte, []byte) bool { return true }}
		m.metrics = api.NewMaintenanceMetrics(m.bindings, nil)
		dispatchers := make(chan *dispatcher, 1)
		m.listen = func(ctx context.Context, d *dispatcher) error {
			dispatchers <- d
			<-ctx.Done()
			return ctx.Err()
		}
		p := startPool(t, m)
		d := <-dispatchers
		time.Sleep(500 * time.Millisecond)
		d.expired(m.feeds["t0"])
		synctest.Wait()
		if m.bindings["t0.a"].Backend.(*eventProbe).calls.Load() != 2 || extra.calls.Load() != 2 ||
			m.bindings["t1.a"].Backend.(*eventProbe).calls.Load() != 1 || polling.calls.Load() != 1 {
			t.Fatal("expiry did not isolate enabled targets of affected Namespace")
		}
		for _, job := range d.jobs {
			if job.pending.Load() != nil {
				t.Fatal("expiry manufactured an acknowledgeable delivery")
			}
		}
		p.Quiesce()
		<-p.Done()
		t.Log("offset_expiry enabled_affected_passes=2 unrelated_passes=0 polling_hint_passes=0 acknowledgeable_deliveries=0; Group repair remains operator-owned")
	})
}

func TestMaintenanceReceiverBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := receiver(1)
		start := time.Now()
		var attempts []time.Duration
		m.listen = func(ctx context.Context, d *dispatcher) error {
			attempts = append(attempts, time.Since(start))
			if len(attempts) == 7 {
				<-ctx.Done()
				return ctx.Err()
			}
			d.recovered = len(attempts) == 6
			return hitch.ErrUnavailable
		}
		p := startPool(t, m)
		time.Sleep(24 * time.Second)
		synctest.Wait()
		want := []time.Duration{0, time.Second, 3 * time.Second, 7 * time.Second, 15 * time.Second, 23 * time.Second, 24 * time.Second}
		if len(attempts) != len(want) {
			t.Fatal("retry attempts", attempts)
		}
		for i := range want {
			if attempts[i] != want[i] {
				t.Fatal("retry schedule", attempts)
			}
		}
		p.Quiesce()
		<-p.Done()
		t.Logf("receiver_attempts=%v recovery_resets_delay=1s", attempts)
	})
}
