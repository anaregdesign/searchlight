package direct

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Maintenance is a separate role. It needs neither a cursor key nor a listener.
type Maintenance struct {
	bindings map[string]api.Binding
	metrics  *api.MaintenanceMetrics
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
	return &Maintenance{b, api.NewMaintenanceMetrics(b, slices.Clone(metricsReaders))}, nil
}

func (m *Maintenance) Metrics() http.Handler { return m.metrics }

// Once performs a single pass and reports the first failure.
func (m *Maintenance) Once(ctx context.Context) error {
	return m.pass(ctx, nil)
}

func (m *Maintenance) pass(ctx context.Context, onRetry func(error)) error {
	for name, b := range m.bindings {
		if err := ctx.Err(); err != nil {
			return err
		}
		start := time.Now()
		err := b.Backend.Maintain(ctx)
		m.metrics.Observe(name, time.Since(start), err)
		if err != nil {
			if onRetry == nil || errors.Is(err, index.ErrCorrupt) {
				return err
			}
			onRetry(err)
		}
	}
	return ctx.Err()
}

// RunWorkers maintains all indexes until cancellation or corruption. The
// optional callback observes failures retried on the next pass.
func (m *Maintenance) RunWorkers(ctx context.Context, onRetry func(error)) error {
	if onRetry == nil {
		onRetry = func(error) {}
	}
	for {
		if err := m.pass(ctx, onRetry); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
