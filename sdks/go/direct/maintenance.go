package direct

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Maintenance is a separate role. It needs neither a cursor key nor a listener.
type Maintenance struct {
	bindings map[string]api.Binding
	metrics  *api.MaintenanceMetrics
	feeds    map[string]subscription
	active   atomic.Bool
}

// OpenMaintenance borrows the caller's Hitch client. The caller must cancel
// RunWorkers and wait for it to return before closing that client.
func OpenMaintenance(ctx context.Context, client *hitch.Client, indexes []Index, metricsReaders []string) (*Maintenance, error) {
	if !validGrants(metricsReaders) {
		return nil, errors.New("invalid metrics grant")
	}
	b, err := bind(ctx, client, indexes, false)
	if err != nil {
		return nil, err
	}
	m := &Maintenance{bindings: b, metrics: api.NewMaintenanceMetrics(b, slices.Clone(metricsReaders)), feeds: make(map[string]subscription)}
	for _, reg := range indexes {
		if reg.MaintenanceEvents {
			space, err := client.Keyspace(reg.Keyspace)
			if err != nil {
				return nil, err
			}
			m.feeds[reg.Name] = newSubscription(space)
		}
	}
	return m, nil
}

func (m *Maintenance) Metrics() http.Handler { return m.metrics }

var errActive = errors.New("maintenance already active")

func (m *Maintenance) run(ctx context.Context, name string) error {
	start := time.Now()
	err := m.bindings[name].Backend.Maintain(ctx)
	m.metrics.Observe(name, time.Since(start), err)
	return err
}

// Once performs a single pass and reports the first failure.
func (m *Maintenance) Once(ctx context.Context) error {
	if !m.active.CompareAndSwap(false, true) {
		return errActive
	}
	defer m.active.Store(false)
	for name := range m.bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := m.run(ctx, name); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// A wakeup advances only the next pass, never the retry floor. Leave enough
// time between passes to combine bursts in Hitch's next delivery.
type plan struct{ earliest, due time.Time }

func finish(now time.Time, events, ok bool) plan {
	if events && ok {
		return plan{now.Add(250 * time.Millisecond), now.Add(30 * time.Second)}
	}
	retry := now.Add(time.Second)
	return plan{retry, retry}
}

func (p *plan) wake()                   { p.due = p.earliest }
func (p plan) ready(now time.Time) bool { return !now.Before(p.due) }

func schedule(plans map[string]*work, r request) {
	w := plans[r.name]
	w.done = r.done
	w.wake()
}

type work struct {
	plan
	done chan bool
}

// RunWorkers maintains all indexes until cancellation or corruption. Retry
// callbacks are serialized with passes and must return promptly. Subscriptions
// are joined before return. There is at most one delivery pending per index.
func (m *Maintenance) RunWorkers(ctx context.Context, onRetry func(error)) error {
	if !m.active.CompareAndSwap(false, true) {
		return errActive
	}
	defer m.active.Store(false)
	ctx, cancel := context.WithCancel(ctx)
	var streams sync.WaitGroup
	defer func() { cancel(); streams.Wait() }()
	requests := make(chan request)
	plans := make(map[string]*work, len(m.bindings))
	for name := range m.bindings {
		plans[name] = &work{}
		if feed := m.feeds[name]; feed != nil {
			streams.Go(func() { watch(ctx, feed, name, requests) })
		}
	}
	for {
		var next time.Time
		for name, w := range plans {
			if err := ctx.Err(); err != nil {
				return err
			}
			if w.ready(time.Now()) {
				err := m.run(ctx, name)
				if errors.Is(err, index.ErrCorrupt) {
					return err
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil && onRetry != nil {
					onRetry(err)
				}
				w.plan = finish(time.Now(), m.feeds[name] != nil, err == nil)
				if w.done != nil {
					w.done <- err == nil
					w.done = nil
				}
			}
			if next.IsZero() || w.due.Before(next) {
				next = w.due
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r := <-requests:
			if r.err != nil && onRetry != nil {
				onRetry(r.err)
			}
			schedule(plans, r)
		case <-time.After(time.Until(next)):
		}
	}
}
