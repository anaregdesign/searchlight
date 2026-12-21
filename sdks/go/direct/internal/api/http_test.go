package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

type probeBackend struct {
	index.Backend
	ready  func(context.Context) error
	search func(context.Context) error
}

func (b *probeBackend) Config() index.Config            { return index.Config{Epoch: make([]byte, 16)} }
func (b *probeBackend) Ready(ctx context.Context) error { return b.ready(ctx) }
func (b *probeBackend) Search(ctx context.Context, _ index.Query) (index.Page, error) {
	return index.Page{}, b.search(ctx)
}
func (b *probeBackend) Stats() map[string]uint64 {
	return map[string]uint64{"runs": 3, "stage_idle_seconds": 0}
}

func newProbeHandler(b *probeBackend, limits Limits) *Handler {
	return New(map[string]Binding{"articles": {Backend: b, Readers: []string{"spiffe://test/reader"}}}, [32]byte{}, []string{"spiffe://test/metrics"}, limits)
}

func sendRequest(h http.Handler, ctx context.Context, path, role string, body []byte) *httptest.ResponseRecorder {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	r := httptest.NewRequestWithContext(ctx, method, "https://example.test"+path, bytes.NewReader(body))
	if body != nil {
		r.Header.Set("Content-Type", "application/proto")
		r.Header.Set("Connect-Protocol-Version", "1")
	}
	if role != "" {
		uri := &url.URL{Scheme: "spiffe", Host: "test", Path: "/" + role}
		cert := &x509.Certificate{URIs: []*url.URL{uri}}
		r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{cert}}}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProbeRetryAndDrain(t *testing.T) {
	calls := 0
	b := &probeBackend{ready: func(ctx context.Context) error {
		calls++
		if calls == 1 {
			return index.ErrLimit
		}
		return nil
	}}
	h := newProbeHandler(b, Defaults())
	probe := func(path string, want int) {
		t.Helper()
		if got := sendRequest(h, t.Context(), path, "", nil).Code; got != want {
			t.Fatalf("%s returned %d, want %d", path, got, want)
		}
	}
	probe("/readyz", 204)
	if calls != 2 {
		t.Fatalf("got %d readiness calls", calls)
	}
	b.ready = func(context.Context) error { calls++; return index.ErrStale }
	probe("/readyz", 503)
	probe("/livez", 204)
	if calls != 3 {
		t.Fatal("permanent readiness error was retried")
	}
	ctx, cancel := context.WithCancel(t.Context())
	b.ready = func(context.Context) error { cancel(); return index.ErrLimit }
	if h.ready(ctx) || len(h.probes) != 0 {
		t.Fatal("canceled probe accepted or not released")
	}
	b.ready = func(context.Context) error { return nil }
	for range cap(h.probes) {
		h.probes <- struct{}{}
	}
	probe("/readyz", 503)
	for range cap(h.probes) {
		<-h.probes
	}
	probe("/readyz", 204)
	h.Drain()
	probe("/readyz", 503)
	probe("/livez", 204)
	if got := sendRequest(h, t.Context(), rpc.SearchlightServiceSearchProcedure, "reader", []byte{}).Code; got != 503 {
		t.Fatalf("RPC during drain returned %d", got)
	}
}

func searchBody(t *testing.T) []byte {
	t.Helper()
	body, err := proto.Marshal(&pb.SearchRequest{Index: "articles", Epoch: make([]byte, 16), Text: "private"})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestAdmissionMetricsAndCancellation(t *testing.T) {
	started := make(chan struct{})
	b := &probeBackend{
		ready: func(context.Context) error { return nil },
		search: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		},
	}
	limits := Defaults()
	limits.Search = 1
	limits.WorkingBytes = 384 << 20
	h := newProbeHandler(b, limits)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	body := searchBody(t)
	search, write := rpc.SearchlightServiceSearchProcedure, rpc.SearchlightServiceWriteProcedure
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- sendRequest(h, ctx, search, "reader", body) }()
	select {
	case <-started:
	case w := <-done:
		t.Fatalf("search ended before backend call: %d %s", w.Code, w.Body)
	case <-time.After(5 * time.Second):
		t.Fatal("search did not start")
	}
	if !h.ready(t.Context()) {
		t.Fatal("search pool blocked readiness")
	}
	for _, path := range []string{search, write} {
		if w := sendRequest(h, t.Context(), path, "reader", body); w.Code != 429 || !strings.Contains(w.Body.String(), "resource_exhausted") {
			t.Fatalf("%s returned %d %s", path, w.Code, w.Body)
		}
	}
	if h.reserved.Load() != 48<<20 || len(h.ops[write].pool) != 0 {
		t.Fatal("rejected write leaked its reservation")
	}
	requireSamples(t, h,
		`searchlight_active_requests{pool="search"} 1`,
		`searchlight_request_limit{pool="search"} 1`,
		`searchlight_active_requests{pool="write"} 0`,
		`searchlight_rpc_duration_seconds_count{operation="search",outcome="rejected"} 1`,
		`searchlight_rpc_duration_seconds_count{operation="write",outcome="rejected"} 1`,
	)
	for _, role := range []string{"", "reader"} {
		if got := sendRequest(h, t.Context(), "/metrics", role, nil).Code; got != 403 {
			t.Fatalf("metrics for %q returned %d", role, got)
		}
	}
	h.Drain()
	cancel()
	if got := (<-done).Code; got != 499 {
		t.Fatalf("canceled search returned %d", got)
	}
	if h.reserved.Load() != 0 || len(h.ops[search].pool) != 0 {
		t.Fatal("cancellation leaked reservation")
	}
	if op := h.ops[search]; op.failureElapsed.Load() == 0 || op.failureElapsed.Load() != op.elapsed.Load() {
		t.Fatal("canceled search duration was lost")
	}
	requireSamples(t, h,
		`searchlight_active_requests{pool="search"} 0`,
		`searchlight_rpc_duration_seconds_count{operation="search",outcome="canceled"} 1`,
	)
	metrics := sendRequest(h, t.Context(), "/metrics", "metrics", nil)
	if metrics.Code != 200 {
		t.Fatalf("metrics returned %d", metrics.Code)
	}
	report := metrics.Body.String()
	for _, s := range []string{"reserved_bytes 0", "calls_total{operation=\"search\"} 1", "failures_total{operation=\"search\"} 1", "admission_rejected_total{operation=\"search\"} 1", "admission_rejected_total{operation=\"write\"} 1", "runs{index=\"articles\"} 3"} {
		if !strings.Contains(report, "searchlight_"+s+"\n") {
			t.Errorf("missing %s in %s", s, report)
		}
	}
	for _, s := range []string{"spiffe", "private", "stage_idle_seconds"} {
		if strings.Contains(report, s) {
			t.Errorf("unexpected metric content %q", s)
		}
	}
}

func TestSearchDeadlineAndReservationReuse(t *testing.T) {
	limits := Defaults()
	limits.Timeout = 10 * time.Millisecond
	limits.Search = 1
	b := &probeBackend{search: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
	h := newProbeHandler(b, limits)
	check := func(ctx context.Context, want int) {
		t.Helper()
		path := rpc.SearchlightServiceSearchProcedure
		w := sendRequest(h, ctx, path, "reader", searchBody(t))
		if w.Code != want || h.reserved.Load() != 0 || len(h.ops[path].pool) != 0 {
			t.Fatalf("status %d want %d, reserved %d, active %d", w.Code, want, h.reserved.Load(), len(h.ops[path].pool))
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	check(canceled, 499)
	check(t.Context(), 504)
	b.search = func(context.Context) error { return nil }
	check(t.Context(), 200)
	requireSamples(t, h,
		`searchlight_rpc_duration_seconds_count{operation="search",outcome="deadline_exceeded"} 1`,
		`searchlight_rpc_duration_seconds_count{operation="search",outcome="success"} 1`,
	)
}
