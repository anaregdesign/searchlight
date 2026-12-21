package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/server/internal/index"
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
	name                             string
	pool                             chan struct{}
	bytes                            int64
	count, failed, rejected, elapsed atomic.Uint64
}
type Handler struct {
	service  *service
	handler  http.Handler
	errors   *connect.ErrorWriter
	metrics  []string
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
	h := &Handler{service: s, handler: handler, errors: connect.NewErrorWriter(opts...), metrics: metrics, limits: l, ops: make(map[string]*operation), probes: make(chan struct{}, 2)}
	other := make(chan struct{}, l.Other)
	for path, name := range map[string]string{rpc.SearchlightServiceDescribeIndexProcedure: "describe", rpc.SearchlightServiceGetProcedure: "get", rpc.SearchlightServiceAnalyzeProcedure: "analyze"} {
		h.ops[path] = &operation{name: name, pool: other, bytes: 16 << 20}
	}
	h.ops[rpc.SearchlightServiceWriteProcedure] = &operation{name: "write", pool: make(chan struct{}, l.Write), bytes: 384 << 20}
	h.ops[rpc.SearchlightServiceSearchProcedure] = &operation{name: "search", pool: make(chan struct{}, l.Search), bytes: 48 << 20}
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
		if b.Backend == nil || b.Backend.Ready(ctx) != nil {
			return false
		}
	}
	return !h.draining.Load()
}

func (h *Handler) stats(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "searchlight_reserved_bytes %d\n", h.reserved.Load())
	for _, op := range h.ops {
		for k, v := range map[string]uint64{"calls_total": op.count.Load(), "failures_total": op.failed.Load(), "admission_rejected_total": op.rejected.Load(), "duration_nanoseconds_total": op.elapsed.Load()} {
			fmt.Fprintf(w, "searchlight_%s{operation=%q} %d\n", k, op.name, v)
		}
	}
	for name, b := range h.service.indexes {
		if m, ok := b.Backend.(interface{ Stats() map[string]uint64 }); ok {
			for k, v := range m.Stats() {
				fmt.Fprintf(w, "searchlight_%s{index=%q} %d\n", k, name, v)
			}
		}
	}
}

type response struct {
	http.ResponseWriter
	failed bool
}

func (w *response) WriteHeader(code int) { w.failed = code >= 400; w.ResponseWriter.WriteHeader(code) }

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && (r.URL.Path == "/livez" || r.URL.Path == "/readyz") {
		if r.URL.Path == "/readyz" && !h.ready(r.Context()) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var id string
	if r.TLS != nil && len(r.TLS.VerifiedChains) > 0 {
		cert := r.TLS.VerifiedChains[0][0]
		if len(cert.URIs) == 1 {
			id = cert.URIs[0].String()
		}
	}
	if r.URL.Path == "/metrics" && r.Method == http.MethodGet {
		if id == "" || !access(h.metrics, id) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		h.stats(w)
		return
	}
	op := h.ops[r.URL.Path]
	if op == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/proto" {
		w.WriteHeader(http.StatusUnsupportedMediaType)
		return
	}
	if id == "" {
		_ = h.errors.Write(w, r, connect.NewError(connect.CodeUnauthenticated, errors.New("client certificate required")))
		return
	}
	reject := func() { op.rejected.Add(1); _ = h.errors.Write(w, r, status(index.ErrLimit)) }
	if h.draining.Load() {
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
	n := h.reserved.Add(op.bytes)
	defer h.reserved.Add(-op.bytes)
	if n > h.limits.WorkingBytes {
		reject()
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), identityKey{}, id), h.limits.Timeout)
	defer cancel()
	start := time.Now()
	rw := &response{ResponseWriter: w}
	h.handler.ServeHTTP(rw, r.WithContext(ctx))
	op.count.Add(1)
	op.elapsed.Add(uint64(time.Since(start)))
	if rw.failed {
		op.failed.Add(1)
	}
}
