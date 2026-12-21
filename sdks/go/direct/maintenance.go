package direct

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

// Maintenance is a separate role. It needs neither a cursor key nor a listener.
type Maintenance struct {
	bindings map[string]api.Binding
	metrics  *api.MaintenanceMetrics
	feeds    map[string]*subscription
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
	m := &Maintenance{bindings: b, metrics: api.NewMaintenanceMetrics(b, slices.Clone(metricsReaders)), feeds: make(map[string]*subscription)}
	for _, reg := range indexes {
		if !reg.MaintenanceEvents {
			continue
		}
		feed := m.feeds[reg.Namespace]
		if feed == nil {
			space, err := client.Keyspace(index.Keyspace(reg.Namespace))
			if err != nil {
				return nil, err
			}
			feed = newSubscription(space)
			m.feeds[reg.Namespace] = feed
		}
		db := b[reg.qualified()].Backend.(*store.Store)
		feed.targets[db.Handle()] = markerTarget{reg.qualified(), db.ValidateMarker}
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

// A timing record survives worker changes. No task owns a timer or goroutine.
type work struct {
	mu sync.Mutex
	plan
	events bool
}

func (w *work) pass(ctx context.Context, run func(context.Context) error) (plan, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	// A notification or an admitted periodic task requests a pass.
	w.wake()
	if !w.ready(time.Now()) {
		return w.plan, errPass
	}
	if err := ctx.Err(); err != nil {
		return w.plan, err
	}
	err := run(ctx)
	w.plan = finish(time.Now(), w.events, err == nil)
	return w.plan, err
}

const maintenanceBytes = 16 << 20

// RegisterWorkers adds bounded tasks to a host-owned pool. The pool is
// single-use. Its owner drains and joins it before releasing the Hitch client.
func (m *Maintenance) RegisterWorkers(pool *workerpool.Pool, onRetry func(error)) error {
	if !m.active.CompareAndSwap(false, true) {
		return errActive
	}
	return m.register(pool, onRetry)
}

func (m *Maintenance) register(pool *workerpool.Pool, onRetry func(error)) error {
	if pool == nil {
		return errors.New("missing worker pool")
	}
	var reporting sync.Mutex
	report := func(err error) {
		if onRetry != nil && err != nil && !errors.Is(err, errPass) && !errors.Is(err, context.Canceled) {
			reporting.Lock()
			defer reporting.Unlock()
			onRetry(err)
		}
	}
	jobs := map[string]*work{}
	for name := range m.bindings {
		jobs[name] = &work{}
	}
	for _, feed := range m.feeds {
		for _, target := range feed.targets {
			jobs[target.name].events = true
		}
	}
	pass := func(ctx context.Context, name string) (plan, error) {
		return jobs[name].pass(ctx, func(c context.Context) error { return m.run(c, name) })
	}
	for name := range m.bindings {
		ns, local, _ := strings.Cut(name, ".")
		err := pool.Register(workerpool.Task{
			ID: "searchlight/index/" + name, Path: []string{ns, "searchlight", "index", local},
			Cost: workerpool.Cost{Workers: 1, Bytes: maintenanceBytes},
			Step: func(ctx context.Context) workerpool.Result {
				attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				p, err := pass(attempt, name)
				if errors.Is(err, index.ErrCorrupt) {
					return workerpool.Result{Err: err}
				}
				report(err)
				return workerpool.Result{Next: p.due, RetryAt: p.earliest}
			},
		})
		if err != nil {
			return err
		}
	}
	for ns, feed := range m.feeds {
		err := pool.Register(workerpool.Task{
			ID: "searchlight/stream/" + ns, Path: []string{ns, "searchlight", "stream"},
			Cost: workerpool.Cost{Streams: 1, Controls: 1, Bytes: maintenanceBytes},
			Step: func(ctx context.Context) workerpool.Result {
				check, cancel := context.WithTimeout(ctx, 5*time.Second)
				d, ack, err := feed.receive(check)
				cancel()
				if err != nil {
					if ctx.Err() != nil {
						return workerpool.Result{}
					}
					report(err)
					for _, target := range feed.targets {
						_ = pool.Wake("searchlight/index/" + target.name)
					}
					feed.retry = min(8*time.Second, max(time.Second, 2*feed.retry))
					return workerpool.Result{More: true, RetryAt: time.Now().Add(feed.retry)}
				}
				feed.retry = 0
				if d == nil || len(d.Events) == 0 {
					return workerpool.Result{Next: time.Now().Add(100 * time.Millisecond)}
				}
				// The lease may have started on an earlier attempt. Hitch
				// always fences stale tokens, even after successful work.
				delivery, stop := context.WithTimeout(ctx, 24*time.Second)
				defer stop()
				return workerpool.WithWorker(delivery, func(c context.Context) workerpool.Result {
					err := feed.consume(c, d, func(name string) error { _, e := pass(c, name); return e }, ack)
					if errors.Is(err, index.ErrCorrupt) {
						return workerpool.Result{Err: err}
					}
					if err != nil {
						report(err)
						wait := time.Second
						if errors.Is(err, errPass) {
							wait = 250 * time.Millisecond
						}
						return workerpool.Result{More: true, RetryAt: time.Now().Add(wait)}
					}
					return workerpool.Result{More: true}
				})
			},
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// RunWorkers owns a single pool for a standalone process.
func (m *Maintenance) RunWorkers(ctx context.Context, onRetry func(error)) error {
	if !m.active.CompareAndSwap(false, true) {
		return errActive
	}
	defer m.active.Store(false)
	pool, err := workerpool.New(workerpool.DefaultLimits())
	if err != nil {
		return err
	}
	if err = m.register(pool, onRetry); err != nil {
		return err
	}
	if err = pool.Run(ctx); err != nil {
		return err
	}
	return ctx.Err()
}
