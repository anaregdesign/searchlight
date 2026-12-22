package direct

import (
	"bytes"
	"context"
	"crypto/rand"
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
	bindings           map[string]api.Binding
	metrics            *api.MaintenanceMetrics
	feeds              map[string]*subscription
	active             atomic.Bool
	pool               atomic.Pointer[workerpool.Pool]
	client             *hitch.Client
	listen             func(context.Context, *dispatcher) error
	opens, inspections atomic.Uint64
}

// OpenMaintenance borrows the caller's Hitch client. The caller must cancel
// RunWorkers and wait for it to return before closing that client.
func OpenMaintenance(ctx context.Context, client *hitch.Client, indexes []Index, metricsReaders []string, consumer string) (*Maintenance, error) {
	if consumer == "" {
		consumer = "searchlight-" + rand.Text()
	}
	if !hitch.ValidKeyspace(consumer) {
		return nil, errors.New("invalid maintenance Consumer")
	}
	if !validGrants(metricsReaders) {
		return nil, errors.New("invalid metrics grant")
	}
	b, err := bind(ctx, client, indexes, false)
	if err != nil {
		return nil, err
	}
	m := &Maintenance{client: client, bindings: b, metrics: api.NewMaintenanceMetrics(b, slices.Clone(metricsReaders)), feeds: make(map[string]*subscription)}
	m.listen = m.watch
	for _, reg := range indexes {
		if !reg.MaintenanceEvents {
			continue
		}
		db := b[reg.qualified()].Backend.(*store.Store)
		revision, incarnation := db.Replay()
		feed := m.feeds[reg.Namespace]
		if feed == nil {
			space, err := client.Keyspace(index.Keyspace(reg.Namespace))
			if err != nil {
				return nil, err
			}
			feed = &subscription{space: space, targets: make(map[uint32]markerTarget),
				position: hitch.AssignmentPosition{Keyspace: space.Name(), Subscription: hitch.Subscription{
					TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup, Consumer: consumer, MaxInFlight: 1,
					WaitForAssignment: true, RoutingRevision: revision, ClusterIncarnation: incarnation}}}
			m.feeds[reg.Namespace] = feed
		} else if pin := feed.position.Subscription; pin.RoutingRevision != revision || !bytes.Equal(pin.ClusterIncarnation, incarnation) {
			return nil, errMarker
		}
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
	events  bool
	pending atomic.Pointer[batch]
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
	m.pool.Store(pool)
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
	dispatch := &dispatcher{jobs: jobs, pool: pool, report: report}
	for name := range m.bindings {
		ns, local, _ := strings.Cut(name, ".")
		err := pool.Register(workerpool.Task{
			ID: "searchlight/index/" + name, Path: []string{ns, "searchlight", "index", local},
			Cost: workerpool.Cost{Workers: 1, Bytes: maintenanceBytes},
			Step: func(ctx context.Context) workerpool.Result {
				attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				// Only a pass that starts after dispatch may confirm this range.
				pending := jobs[name].pending.Swap(nil)
				p, err := jobs[name].pass(attempt, func(c context.Context) error { return m.run(c, name) })
				if pending != nil {
					report(pending.finish(err == nil && ctx.Err() == nil))
				}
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
	if len(m.feeds) == 0 {
		return nil
	}
	var retry time.Duration
	return pool.Register(workerpool.Task{
		ID: "searchlight/receiver", Path: []string{"searchlight", "maintenance", "receiver"},
		Cost: workerpool.Cost{Receivers: 1, Bytes: receiverBytes},
		Step: func(ctx context.Context) workerpool.Result {
			reader, stop := context.WithCancel(ctx)
			joined := make(chan struct{})
			go func() {
				defer close(joined)
				select {
				case <-pool.Quiescing():
					stop()
				case <-reader.Done():
				}
			}()
			dispatch.recovered = false
			err := m.listen(reader, dispatch)
			if dispatch.recovered {
				retry = 0
			}
			stopped := reader.Err() != nil
			stop()
			<-joined
			if stopped {
				return workerpool.Result{}
			}
			report(err)
			retry = min(8*time.Second, max(time.Second, retry*2))
			return workerpool.Result{More: true, RetryAt: time.Now().Add(retry)}
		},
	})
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
	err = pool.Run(ctx)
	cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if release := m.ReleaseAssignments(cleanup); release != nil {
		return errors.Join(err, release)
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}
