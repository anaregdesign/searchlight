package api

import (
	"context"
	"errors"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/identity"
	"net/http"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
)

// Reserve before reading any message. We bound parallel work by operation,
// including one maximal replacement batch, separately from maintenance.
type Limits struct {
	Search, Write, Other int
	WorkingBytes         int64
	Timeout              time.Duration
}

func Defaults() Limits {
	return Limits{Search: 8, Write: 1, Other: 8, WorkingBytes: 1 << 30, Timeout: 30 * time.Second}
}

type operation struct {
	name  string
	pool  chan struct{}
	bytes int64
}

func (op *operation) poolName() string {
	switch op.name {
	case "write", "search":
		return op.name
	default:
		return "other"
	}
}

type Handler struct {
	prefix                            string
	service                           *service
	handler                           http.Handler
	errors                            *connect.ErrorWriter
	metrics                           http.Handler
	httpDuration                      *prometheus.HistogramVec
	admittedRequests, admittedSeconds *prometheus.CounterVec
	rpcRequests, admissionRejections  *prometheus.CounterVec
	rpcDuration                       *prometheus.HistogramVec
	rpcInFlight                       *prometheus.GaugeVec
	draining                          atomic.Bool
	ops                               map[string]*operation
	limits                            Limits
	reserved                          atomic.Int64
	probes                            chan struct{}
}

func New(bindings map[string]Binding, key [32]byte, metrics []string, l Limits) *Handler {
	s := &service{indexes: bindings, signer: key}
	h := &Handler{service: s, limits: l, ops: make(map[string]*operation), probes: make(chan struct{}, 2)}
	opts := []connect.HandlerOption{
		connect.WithReadMaxBytes(4 << 20), connect.WithSendMaxBytes(4 << 20),
		connect.WithRequireConnectProtocolHeader(),
		connect.WithInterceptors(connect.UnaryInterceptorFunc(h.observeRPC)),
	}
	h.prefix, h.handler = rpc.NewSearchlightServiceHandler(s, opts...)
	h.errors = connect.NewErrorWriter(opts...)
	other := make(chan struct{}, l.Other)
	for path, name := range map[string]string{rpc.SearchlightServiceDescribeIndexProcedure: "describe", rpc.SearchlightServiceGetProcedure: "get", rpc.SearchlightServiceAnalyzeProcedure: "analyze"} {
		h.ops[path] = &operation{name: name, pool: other, bytes: 16 << 20}
	}
	h.ops[rpc.SearchlightServiceWriteProcedure] = &operation{name: "write", pool: make(chan struct{}, l.Write), bytes: 384 << 20}
	h.ops[rpc.SearchlightServiceSearchProcedure] = &operation{name: "search", pool: make(chan struct{}, l.Search), bytes: 48 << 20}
	h.registerMetrics(metrics)
	return h
}
func (h *Handler) Drain()         { h.draining.Store(true) }
func (h *Handler) Draining() bool { return h.draining.Load() }

func (h *Handler) Ready(ctx context.Context) bool {
	if h.draining.Load() {
		return false
	}
	select {
	case h.probes <- struct{}{}:
		defer func() { <-h.probes }()
	default:
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, b := range h.service.indexes {
		if b.Backend == nil {
			return false
		}
		// The bounded Hitch client can be busy with admitted searches.
		// Share one deadline across indexes and retry only capacity errors.
		for {
			if h.draining.Load() || ctx.Err() != nil {
				return false
			}
			err := b.Backend.Ready(ctx)
			if err == nil {
				break
			}
			if !errors.Is(err, index.ErrLimit) {
				return false
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	return ctx.Err() == nil && !h.draining.Load()
}

type response struct {
	http.ResponseWriter
	code   int
	failed bool
}

func (w *response) WriteHeader(code int) {
	w.code = code
	w.failed = code >= 400
	w.ResponseWriter.WriteHeader(code)
}
func (w *response) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		w.failed = true
	}
	return n, err
}

func (h *Handler) reserve(bytes int64) bool {
	for {
		used := h.reserved.Load()
		if bytes > h.limits.WorkingBytes-used {
			return false
		}
		if h.reserved.CompareAndSwap(used, used+bytes) {
			return true
		}
	}
}

// RPC exposes only the generated procedure paths, with their mTLS checks.
func (h *Handler) RPC() (string, http.Handler) {
	return h.prefix, http.HandlerFunc(h.serveRPC)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.ops[r.URL.Path] != nil {
		h.serveRPC(w, r)
		return
	}
	h.Operations(w, r)
}

// Operations is intentionally separate from the public service path.
func (h *Handler) Operations(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/metrics" {
		h.metrics.ServeHTTP(w, r)
		return
	}
	h.Probes(w, r)
}

// Metrics returns the protected scrape without exposing health probes.
func (h *Handler) Metrics() http.Handler { return h.metrics }

func (h *Handler) Probes(w http.ResponseWriter, r *http.Request) {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && (r.URL.Path == "/livez" || r.URL.Path == "/readyz") {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/readyz" && !h.Ready(r.Context()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	http.NotFound(w, r)
}

func (h *Handler) serveRPC(w http.ResponseWriter, r *http.Request) {
	op := h.ops[r.URL.Path]
	if op == nil {
		http.NotFound(w, r)
		return
	}
	requestStart := time.Now()
	result := "error"
	defer func() {
		elapsed := time.Since(requestStart).Seconds()
		h.httpDuration.WithLabelValues(op.name, result).Observe(elapsed)
	}()
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/proto" {
		result = "unsupported_media_type"
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	id := identity.ClientIdentity(r.TLS)
	if id == "" {
		result = "unauthenticated"
		_ = h.errors.Write(w, r, connect.NewError(connect.CodeUnauthenticated, errors.New("client certificate required")))
		return
	}
	ctx, release, err := h.admit(r.Context(), id, op)
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeResourceExhausted:
			result = "rejected"
		case connect.CodeUnavailable:
			result = "draining"
		case connect.CodeCanceled:
			result = "canceled"
		case connect.CodeDeadlineExceeded:
			result = "deadline_exceeded"
		}
		_ = h.errors.Write(w, r, err)
		return
	}
	defer release()
	start := time.Now()
	rw := &response{ResponseWriter: w}
	h.handler.ServeHTTP(rw, r.WithContext(ctx))
	elapsed := time.Since(start).Seconds()
	admittedOutcome := "success"
	if rw.failed {
		admittedOutcome = "error"
		switch rw.code {
		case 499:
			result = "canceled"
		case http.StatusGatewayTimeout:
			result = "deadline_exceeded"
		}
	} else {
		result = "success"
	}
	h.admittedRequests.WithLabelValues(op.name, admittedOutcome).Inc()
	h.admittedSeconds.WithLabelValues(op.name, admittedOutcome).Add(elapsed)
}

// Direct and RPC callers share one pool, working memory budget and deadline.
func (h *Handler) admit(parent context.Context, id string, op *operation) (context.Context, func(), error) {
	if h.draining.Load() {
		h.admissionRejections.WithLabelValues(op.poolName(), "draining").Inc()
		return nil, nil, connect.NewError(connect.CodeUnavailable, errors.New("draining"))
	}
	select {
	case op.pool <- struct{}{}:
	default:
		h.admissionRejections.WithLabelValues(op.poolName(), "overloaded").Inc()
		return nil, nil, status(index.ErrLimit)
	}
	if !h.reserve(op.bytes) {
		<-op.pool
		h.admissionRejections.WithLabelValues(op.poolName(), "working_bytes").Inc()
		return nil, nil, status(index.ErrLimit)
	}
	ctx, cancel := context.WithTimeout(context.WithValue(parent, identityKey{}, id), h.limits.Timeout)
	release := func() { cancel(); h.reserved.Add(-op.bytes); <-op.pool }
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, status(err)
	}
	return ctx, release, nil
}
