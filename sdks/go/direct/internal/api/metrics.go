package api

import (
	"context"
	"errors"
	"net/http"
	"path"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func clientIdentity(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 {
		return ""
	}
	cert := r.TLS.VerifiedChains[0][0]
	if cert == nil || len(cert.URIs) != 1 || cert.URIs[0] == nil {
		return ""
	}
	return cert.URIs[0].String()
}

func metricsEndpoint(reg *prometheus.Registry, grants []string) http.Handler {
	scrape := promhttp.HandlerFor(reg, promhttp.HandlerOpts{MaxRequestsInFlight: 2, Timeout: 10 * time.Second})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		if id := clientIdentity(r); id == "" || !access(grants, id) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		scrape.ServeHTTP(w, r)
	})
}

func registry(bindings map[string]Binding, worker bool) *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	for name, b := range bindings {
		r := prometheus.WrapRegistererWith(prometheus.Labels{"index": name}, reg)
		if s, ok := b.Backend.(interface{ Stats() map[string]uint64 }); ok {
			r.MustRegister(storeStats{read: s.Stats, worker: worker})
		}
		if s, ok := b.Backend.(interface{ RegisterMetrics(prometheus.Registerer) }); ok {
			s.RegisterMetrics(r)
		}
	}
	return reg
}

// Take one snapshot per index per scrape. Only known metric names are exported.
type storeStats struct {
	read   func() map[string]uint64
	worker bool
}

type storeMetric struct {
	desc *prometheus.Desc
	kind prometheus.ValueType
}

func storeDescriptors() map[string]storeMetric {
	m := make(map[string]storeMetric)
	add := func(key, help string, kind prometheus.ValueType) {
		m[key] = storeMetric{prometheus.NewDesc("searchlight_"+key, help, nil, nil), kind}
	}
	add("cache_bytes", "Estimated bytes in the shared immutable block cache including metadata.", prometheus.GaugeValue)
	add("cache_hits_total", "Prefetch and demand lookups served by the shared immutable block cache.", prometheus.CounterValue)
	add("cache_misses_total", "Prefetch and demand lookups missing from the shared immutable block cache.", prometheus.CounterValue)
	add("blocks_read_total", "Index blocks read from Hitch.", prometheus.CounterValue)
	add("block_bytes_read_total", "Bytes of index blocks read from Hitch.", prometheus.CounterValue)
	add("write_conflicts_total", "Write attempts with conflicts or retired read points.", prometheus.CounterValue)
	add("unknown_writes_total", "Writes with uncertain publication outcomes.", prometheus.CounterValue)
	add("rejected_generations_total", "Rejected stale document versions or search cursor generations.", prometheus.CounterValue)
	add("runs", "Visible runs across the most recently read partition heads.", prometheus.GaugeValue)
	add("merge_backlog", "Partitions with at least eight runs at the most recent head read.", prometheus.GaugeValue)
	add("stage_idle_seconds", "Longest observed stage idle time in whole seconds during the latest maintenance pass.", prometheus.GaugeValue)
	add("hitch_calls_in_flight", "Hitch requests currently in flight.", prometheus.GaugeValue)
	return m
}

var storeMetrics = storeDescriptors()

func (s storeStats) Describe(out chan<- *prometheus.Desc) {
	for _, m := range storeMetrics {
		out <- m.desc
	}
}

func (s storeStats) Collect(out chan<- prometheus.Metric) {
	for key, v := range s.read() {
		m, ok := storeMetrics[key]
		// The server does not monitor stages. The worker cannot distinguish
		// no observation from an age shorter than one second.
		if !ok || (key == "stage_idle_seconds" && (!s.worker || v == 0)) {
			continue
		}
		out <- prometheus.MustNewConstMetric(m.desc, m.kind, float64(v))
	}
}

func durationMetric(r prometheus.Registerer, name, help, label string) *prometheus.HistogramVec {
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "searchlight", Name: name + "_duration_seconds", Help: help,
		Buckets: []float64{1e-6, 5e-6, 10e-6, 50e-6, 100e-6, 500e-6, .001, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 20, 30, 60, 120},
	}, []string{label, "outcome"})
	r.MustRegister(h)
	return h
}

func (h *Handler) registerMetrics(grants []string) {
	reg := registry(h.service.indexes, false)
	h.rpcRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "searchlight_rpc_requests_total", Help: "Completed Connect handlers by method and result before response serialization.",
	}, []string{"method", "code"})
	h.rpcDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "searchlight_rpc_duration_seconds", Help: "Time spent in Connect handlers, in seconds.",
		Buckets: []float64{.0001, .00025, .0005, .001, .0025, .005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 15, 20, 25, 30, 60, 120},
	}, []string{"method"})
	h.rpcInFlight = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "searchlight_rpc_in_flight", Help: "Connect handlers currently running.",
	}, []string{"method"})
	h.admissionRejections = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "searchlight_rpc_admission_rejections_total", Help: "Direct and Remote calls refused by admission.",
	}, []string{"pool", "reason"})
	h.httpDuration = durationMetric(reg, "http_request", "HTTP duration for known RPC paths, including admission and rejections.", "operation")
	h.admittedRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "searchlight_http_admitted_requests_total", Help: "Admitted HTTP requests by transport outcome including response write failures.",
	}, []string{"operation", "outcome"})
	h.admittedSeconds = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "searchlight_http_admitted_duration_seconds_total", Help: "Cumulative seconds spent processing admitted HTTP requests including response writes.",
	}, []string{"operation", "outcome"})
	reg.MustRegister(h.rpcRequests, h.rpcDuration, h.rpcInFlight, h.admissionRejections, h.admittedRequests, h.admittedSeconds)
	h.service.analysis = durationMetric(reg, "analysis", "Time analyzing query text in Analyze and Search.", "operation")
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "searchlight_reserved_bytes", Help: "Bytes reserved for active RPCs."}, func() float64 { return float64(h.reserved.Load()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "searchlight_working_limit_bytes", Help: "Configured RPC working memory budget in bytes."}, func() float64 { return float64(h.limits.WorkingBytes) }),
	)
	pools := map[string]chan struct{}{}
	for procedure, op := range h.ops {
		pools[op.poolName()] = op.pool
		method := path.Base(procedure)
		h.rpcRequests.WithLabelValues(method, "ok")
		h.rpcDuration.WithLabelValues(method)
		h.rpcInFlight.WithLabelValues(method)
		for _, outcome := range []string{"success", "error"} {
			h.admittedRequests.WithLabelValues(op.name, outcome)
			h.admittedSeconds.WithLabelValues(op.name, outcome)
		}
	}
	for name, pool := range pools {
		for _, reason := range []string{"overloaded", "working_bytes", "draining"} {
			h.admissionRejections.WithLabelValues(name, reason)
		}
		r := prometheus.WrapRegistererWith(prometheus.Labels{"pool": name}, reg)
		r.MustRegister(
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "searchlight_rpc_admission_in_flight", Help: "Slots occupied by Direct and Remote requests."}, func() float64 { return float64(len(pool)) }),
			prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "searchlight_rpc_admission_capacity", Help: "Maximum simultaneous Direct and Remote requests for this pool."}, func() float64 { return float64(cap(pool)) }),
		)
	}
	h.metrics = metricsEndpoint(reg, grants)
}

// Only the generated Connect handler invokes this interceptor. Direct callers
// share admission, but never contribute a synthetic RPC or HTTP observation.
func (h *Handler) observeRPC(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		method := path.Base(req.Spec().Procedure)
		active := h.rpcInFlight.WithLabelValues(method)
		active.Inc()
		defer active.Dec()
		start := time.Now()
		resp, err := next(ctx, req)
		h.rpcDuration.WithLabelValues(method).Observe(time.Since(start).Seconds())
		h.rpcRequests.WithLabelValues(method, handlerCode(err)).Inc()
		return resp, err
	}
}

func handlerCode(err error) string {
	if err == nil {
		return "ok"
	}
	var rpcErr *connect.Error
	switch {
	case errors.As(err, &rpcErr):
		code := rpcErr.Code()
		if code >= connect.CodeCanceled && code <= connect.CodeUnauthenticated {
			return code.String()
		}
	case errors.Is(err, context.Canceled):
		return connect.CodeCanceled.String()
	case errors.Is(err, context.DeadlineExceeded):
		return connect.CodeDeadlineExceeded.String()
	}
	return connect.CodeUnknown.String()
}

func outcome(err error) string {
	if err != nil {
		return "error"
	}
	return "success"
}

func (s *service) analyze(operation, text string) ([]index.Atom, error) {
	start := time.Now()
	atoms, err := index.Analyze(text)
	elapsed := time.Since(start).Seconds()
	s.analysis.WithLabelValues(operation, outcome(err)).Observe(elapsed)
	return atoms, err
}

// MaintenanceMetrics exposes the maintenance process's own private registry.
type MaintenanceMetrics struct {
	http.Handler
	duration *prometheus.HistogramVec
	indexes  map[string]Binding
}

func NewMaintenanceMetrics(bindings map[string]Binding, metrics []string) *MaintenanceMetrics {
	reg := registry(bindings, true)
	duration := durationMetric(reg, "maintenance", "Wall time of a maintenance pass on one index.", "index")
	return &MaintenanceMetrics{Handler: metricsEndpoint(reg, metrics), duration: duration, indexes: bindings}
}

func (m *MaintenanceMetrics) Observe(name string, elapsed time.Duration, err error) {
	if _, ok := m.indexes[name]; ok {
		m.duration.WithLabelValues(name, outcome(err)).Observe(elapsed.Seconds())
	}
}
