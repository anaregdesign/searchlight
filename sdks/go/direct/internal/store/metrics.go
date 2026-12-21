package store

import (
	"context"
	"errors"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
)

type metrics struct {
	hitch, phases *prometheus.HistogramVec
	candidates    prometheus.Counter
}

// RegisterMetrics attaches this Store to a caller-owned registry. The caller
// supplies the index label via a wrapped Registerer. Call once after Open,
// before starting concurrent operations. Tests can omit instrumentation.
func (s *Store) RegisterMetrics(reg prometheus.Registerer) {
	buckets := []float64{
		.000025, .00005, .0001, .00025, .0005, .001, .0025, .005, .01, .025,
		.05, .1, .25, .5, 1, 2.5, 5, 10, 15, 30, 60,
	}
	m := &metrics{
		hitch: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "searchlight_hitch_request_duration_seconds",
			Help:    "Wall time per Hitch SDK call, including SDK retries and excluding Searchlight admission.",
			Buckets: buckets,
		}, []string{"operation", "outcome"}),
		phases: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "searchlight_phase_duration_seconds",
			Help:    "Inclusive wall time per executed storage phase, including nested Hitch calls. Attempts count separately.",
			Buckets: buckets,
		}, []string{"phase", "outcome"}),
		candidates: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "searchlight_search_candidates_total",
			Help: "Live document IDs presented to the scorer before match and cursor filtering, including failed and repeated attempts.",
		}),
	}
	reg.MustRegister(m.hitch, m.phases, m.candidates)
	s.metrics = m
}

// Labels come only from fixed values, never from caller data or error text.
func outcome(err error) string {
	switch {
	case err == nil:
		return "success"
	case errors.Is(err, index.ErrUnknown), errors.Is(err, sdk.ErrUnknownCommit):
		return "unknown"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, index.ErrAborted), errors.Is(err, restart), errors.Is(err, sdk.ErrTransactionConflict), errors.Is(err, sdk.ErrReadViewChanged):
		return "conflict"
	case errors.Is(err, index.ErrLimit), errors.Is(err, sdk.ErrResourceExhausted):
		return "resource_exhausted"
	case errors.Is(err, index.ErrCorrupt):
		return "corrupt"
	case errors.Is(err, index.ErrInvalid), errors.Is(err, sdk.ErrInvalidArgument):
		return "invalid"
	case errors.Is(err, sdk.ErrUnavailable):
		return "unavailable"
	default:
		return "error"
	}
}

func (m *metrics) started() time.Time {
	if m == nil {
		return time.Time{}
	}
	return time.Now()
}

func (m *metrics) observeHitch(operation string, start time.Time, err error) {
	if m == nil {
		return
	}
	elapsed := time.Since(start).Seconds()
	m.hitch.WithLabelValues(operation, outcome(err)).Observe(elapsed)
}

func (m *metrics) phase(name string, work func() error) error {
	if m == nil {
		return work()
	}
	start := time.Now()
	err := work()
	elapsed := time.Since(start).Seconds()
	m.phases.WithLabelValues(name, outcome(err)).Observe(elapsed)
	return err
}
