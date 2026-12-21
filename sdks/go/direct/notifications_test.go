package direct

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	cluster "github.com/anaregdesign/hitch/pb/hitch/cluster/v1"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

type eventProbe struct {
	index.Backend
	calls    atomic.Int32
	conflict atomic.Bool
}

func (p *eventProbe) Maintain(context.Context) error {
	p.calls.Add(1)
	if p.conflict.Load() {
		return index.ErrAborted
	}
	return nil
}

func TestNotifyIsolatedReconciliation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, b := &eventProbe{}, &eventProbe{}
		bindings := map[string]api.Binding{"a": {Backend: a}, "b": {Backend: b}}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		frames := make(chan bool, 4)
		results := make(chan bool, 4)
		feeds := map[string]subscription{
			"a": func(ctx context.Context, pass func() bool) error {
				for {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-frames:
						results <- pass()
					}
				}
			},
			"b": func(ctx context.Context, _ func() bool) error { <-ctx.Done(); return ctx.Err() },
		}
		m := &Maintenance{bindings: bindings, feeds: feeds, metrics: api.NewMaintenanceMetrics(bindings, nil)}
		done := make(chan error, 1)
		go func() { done <- m.RunWorkers(ctx, nil) }()
		check := func(ac, bc int32) {
			t.Helper()
			synctest.Wait()
			if a.calls.Load() != ac || b.calls.Load() != bc {
				t.Fatalf("calls %d %d, want %d %d", a.calls.Load(), b.calls.Load(), ac, bc)
			}
		}
		check(1, 1)
		if !errors.Is(m.Once(ctx), errActive) || !errors.Is(m.RunWorkers(ctx, nil), errActive) {
			t.Fatal("overlap")
		}
		frames <- true
		time.Sleep(249 * time.Millisecond)
		check(1, 1)
		time.Sleep(time.Millisecond)
		check(2, 1)
		if !<-results {
			t.Fatal("missed delivery")
		}
		a.conflict.Store(true)
		frames <- true
		time.Sleep(250 * time.Millisecond)
		check(3, 1)
		if <-results {
			t.Fatal("acknowledged conflict")
		}
		a.conflict.Store(false)
		frames <- true
		time.Sleep(999 * time.Millisecond)
		check(3, 1)
		time.Sleep(time.Millisecond)
		check(4, 1)
		if !<-results {
			t.Fatal("failed recovery")
		}
		time.Sleep(28500 * time.Millisecond)
		check(4, 2)
		time.Sleep(1500 * time.Millisecond)
		check(5, 2)
		cancel()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("cancellation")
		}
	})
}

func TestExpiryAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &eventProbe{}
		b := map[string]api.Binding{"only": {Backend: p}}
		m := &Maintenance{bindings: b, metrics: api.NewMaintenanceMetrics(b, nil)}
		var attempts atomic.Int32
		m.feeds = map[string]subscription{"only": func(ctx context.Context, pass func() bool) error {
			if attempts.Add(1) == 1 {
				return hitch.ErrOffsetExpired
			}
			if !pass() {
				return errPass
			}
			<-ctx.Done()
			return ctx.Err()
		}}
		var expired atomic.Bool
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			done <- m.RunWorkers(ctx, func(e error) { expired.Store(errors.Is(e, hitch.ErrOffsetExpired)) })
		}()
		time.Sleep(1249 * time.Millisecond)
		synctest.Wait()
		if !expired.Load() || attempts.Load() != 1 || p.calls.Load() != 2 {
			t.Fatal(expired.Load(), attempts.Load(), p.calls.Load())
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if attempts.Load() != 2 || p.calls.Load() != 3 {
			t.Fatal(attempts.Load(), p.calls.Load())
		}
		cancel()
		if !errors.Is(<-done, context.Canceled) {
			t.Fatal("cancellation")
		}
	})
}

func TestDeliveryCoalescesAndConfirmsOnlySuccess(t *testing.T) {
	for _, success := range []bool{false, true} {
		frames, passes, acks := 0, 0, 0
		receive := func() (*hitch.Delivery, error) {
			frames++
			switch frames {
			case 1:
				return &hitch.Delivery{}, nil
			case 2:
				return &hitch.Delivery{Events: make([]*cluster.TopicEvent, 128), AckToken: []byte("range")}, nil
			default:
				return nil, hitch.ErrOffsetExpired
			}
		}
		err := consume(t.Context(), receive, func() bool { passes++; return success }, func(token []byte) error {
			if string(token) != "range" || passes != 1 {
				t.Fatal("early or wrong ACK")
			}
			acks++
			return hitch.ErrUnknownCommit
		})
		if passes != 1 || success && (acks != 1 || !errors.Is(err, hitch.ErrUnknownCommit)) || !success && (acks != 0 || !errors.Is(err, errPass)) {
			t.Fatal(passes, acks, err)
		}
	}
}
