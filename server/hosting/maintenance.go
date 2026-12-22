package hosting

import (
	"context"
	"errors"
	"log"
	"net/http"
	"sync"

	"github.com/anaregdesign/camp/workerpool"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
	"github.com/anaregdesign/searchlight/server/internal/config"
	"github.com/anaregdesign/searchlight/server/internal/transport"
)

// MaintenanceConfig contains the same storage route and index registrations
// as the foreground service. Workers do not need the cursor key.
type MaintenanceConfig = config.MaintenanceConfig

// LoadMaintenance reads storage settings only. Listener and execution policy
// belong to the host.
func LoadMaintenance(lookup func(string) (string, bool)) (MaintenanceConfig, error) {
	return config.LoadMaintenance(lookup)
}

// Maintenance owns a separate Hitch client. Do not copy it.
type Maintenance struct {
	worker *direct.Maintenance
	mu     sync.Mutex
	stop   context.CancelFunc
	closed bool
	pool   *workerpool.Pool
	active sync.WaitGroup
	close  func()
}

// OpenMaintenance checks every registered manifest. No worker or listener starts.
func OpenMaintenance(ctx context.Context, cfg MaintenanceConfig) (*Maintenance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	settings := config.Storage(cfg)
	if err := direct.ValidateIndexes(settings.Indexes); err != nil {
		return nil, err
	}
	client, err := transport.ConnectHitch(settings.Hitch)
	if err != nil {
		return nil, err
	}
	w, err := direct.OpenMaintenance(ctx, client, settings.Indexes, settings.MetricsReaders, settings.MaintenanceConsumer)
	if err != nil {
		client.Close()
		return nil, err
	}
	return own(w, client.Close), nil
}

func own(worker *direct.Maintenance, release func()) *Maintenance {
	m := &Maintenance{worker: worker}
	m.close = sync.OnceFunc(func() {
		m.active.Wait()
		release()
	})
	return m
}

func (m *Maintenance) execute(ctx context.Context, run func(context.Context) error) error {
	m.mu.Lock()
	if m.closed || m.stop != nil || m.pool != nil {
		m.mu.Unlock()
		return errors.New("maintenance closed or active")
	}
	work, stop := context.WithCancel(ctx)
	m.stop = stop
	m.active.Add(1)
	m.mu.Unlock()
	defer func() {
		stop()
		m.mu.Lock()
		m.stop = nil
		m.active.Done()
		m.mu.Unlock()
	}()
	return run(work)
}

// RegisterWorkers registers the maintenance role on a single-use shared
// pool. The host drains and joins the pool before closing product resources.
func (m *Maintenance) RegisterWorkers(pool *workerpool.Pool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.stop != nil || m.pool != nil || pool == nil {
		return errors.New("maintenance closed, active or missing pool")
	}
	m.pool = pool
	return m.worker.RegisterWorkers(pool, func(error) { log.Print("maintenance interrupted, retrying") })
}

// ReleaseAssignments is called after the shared pool has joined, before Close.
func (m *Maintenance) ReleaseAssignments(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.pool == nil {
		return errors.New("no shared maintenance pool")
	}
	select {
	case <-m.pool.Done():
		return m.worker.ReleaseAssignments(ctx)
	default:
		return errors.New("maintenance is still active")
	}
}

// Once visits each registered index, stopping on the first error.
func (m *Maintenance) Once(ctx context.Context) error { return m.execute(ctx, m.worker.Once) }

// RunWorkers returns the context error after cancellation and shutdown.
func (m *Maintenance) RunWorkers(ctx context.Context) error {
	return m.execute(ctx, func(work context.Context) error {
		return m.worker.RunWorkers(work, func(error) { log.Print("maintenance interrupted, retrying") })
	})
}

// Metrics is for the standalone command's dedicated verified mTLS listener.
// The hosted configuration has no scrape grants and denies every request.
func (m *Maintenance) Metrics() http.Handler { return m.worker.Metrics() }

// Close interrupts and joins standalone work and releases the client once.
// For a shared pool, first drain and join the pool, even on partial startup.
func (m *Maintenance) Close() error {
	m.mu.Lock()
	if m.pool != nil {
		select {
		case <-m.pool.Done():
		default:
			m.mu.Unlock()
			return errors.New("drain and join the shared pool before closing maintenance")
		}
	}
	m.closed = true
	if m.stop != nil {
		m.stop()
	}
	m.mu.Unlock()
	m.close()
	return nil
}
