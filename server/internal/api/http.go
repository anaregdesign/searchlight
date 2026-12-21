package api

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/server/internal/index"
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
	name                    string
	pool                    chan struct{}
	bytes                   int64
	count, failed, rejected atomic.Uint64
	elapsed, failureElapsed atomic.Uint64
}
type Handler struct {
	service  *service
	handler  http.Handler
	errors   *connect.ErrorWriter
	metrics  http.Handler
	duration *prometheus.HistogramVec
	draining atomic.Bool
	ops      map[string]*operation
	limits   Limits
	reserved atomic.Int64
	probes   chan struct{}
}

func New(bindings map[string]Binding, key [32]byte, metrics []string, l Limits) *Handler {
	s := &service{indexes: bindings, signer: key}
	opts := []connect.HandlerOption{connect.WithReadMaxBytes(4 << 20), connect.WithSendMaxBytes(4 << 20), connect.WithRequireConnectProtocolHeader()}
	_, handler := rpc.NewSearchlightServiceHandler(s, opts...)
	h := &Handler{service: s, handler: handler, errors: connect.NewErrorWriter(opts...), limits: l, ops: make(map[string]*operation), probes: make(chan struct{}, 2)}
	other := make(chan struct{}, l.Other)
	for path, name := range map[string]string{rpc.SearchlightServiceDescribeIndexProcedure: "describe", rpc.SearchlightServiceGetProcedure: "get", rpc.SearchlightServiceAnalyzeProcedure: "analyze"} {
		h.ops[path] = &operation{name: name, pool: other, bytes: 16 << 20}
	}
	h.ops[rpc.SearchlightServiceWriteProcedure] = &operation{name: "write", pool: make(chan struct{}, l.Write), bytes: 384 << 20}
	h.ops[rpc.SearchlightServiceSearchProcedure] = &operation{name: "search", pool: make(chan struct{}, l.Search), bytes: 48 << 20}
	h.registerMetrics(metrics)
	return h
}
func (h *Handler) Drain() { h.draining.Store(true) }

func (h *Handler) ready(ctx context.Context) bool {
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

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && (r.URL.Path == "/livez" || r.URL.Path == "/readyz") {
		if r.URL.Path == "/readyz" && !h.ready(r.Context()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == "/metrics" {
		h.metrics.ServeHTTP(w, r)
		return
	}
	op := h.ops[r.URL.Path]
	if op == nil {
		http.NotFound(w, r)
		return
	}
	requestStart := time.Now()
	result := "error"
	defer func() {
		elapsed := time.Since(requestStart).Seconds()
		h.duration.WithLabelValues(op.name, result).Observe(elapsed)
	}()
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/proto" {
		result = "unsupported_media_type"
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	id := clientIdentity(r)
	if id == "" {
		result = "unauthenticated"
		_ = h.errors.Write(w, r, connect.NewError(connect.CodeUnauthenticated, errors.New("client certificate required")))
		return
	}
	reject := func() {
		result = "rejected"
		op.rejected.Add(1)
		_ = h.errors.Write(w, r, status(index.ErrLimit))
	}
	if h.draining.Load() {
		result = "draining"
		_ = h.errors.Write(w, r, connect.NewError(connect.CodeUnavailable, errors.New("draining")))
		return
	}
	select {
	case op.pool <- struct{}{}:
		defer func() { <-op.pool }()
	default:
		reject()
		return
	}
	if !h.reserve(op.bytes) {
		reject()
		return
	}
	defer h.reserved.Add(-op.bytes)
	if err := r.Context().Err(); err != nil {
		result = "canceled"
		if errors.Is(err, context.DeadlineExceeded) {
			result = "deadline_exceeded"
		}
		_ = h.errors.Write(w, r, status(err))
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), identityKey{}, id), h.limits.Timeout)
	defer cancel()
	start := time.Now()
	rw := &response{ResponseWriter: w}
	h.handler.ServeHTTP(rw, r.WithContext(ctx))
	elapsed := uint64(time.Since(start))
	op.count.Add(1)
	op.elapsed.Add(elapsed)
	if rw.failed {
		op.failed.Add(1)
		op.failureElapsed.Add(elapsed)
		switch rw.code {
		case 499:
			result = "canceled"
		case http.StatusGatewayTimeout:
			result = "deadline_exceeded"
		}
	} else {
		result = "success"
	}
}
