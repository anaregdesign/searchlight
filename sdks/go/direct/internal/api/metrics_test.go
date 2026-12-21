package api

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/protobuf/proto"
)

type reportingBackend struct {
	*probeBackend
	age uint64
}

func (b *reportingBackend) Stats() map[string]uint64 {
	return map[string]uint64{"cache_hits_total": 2, "stage_idle_seconds": b.age, "private": 10}
}

func (b *reportingBackend) RegisterMetrics(reg prometheus.Registerer) {
	registered := prometheus.NewGauge(prometheus.GaugeOpts{Name: "searchlight_registered", Help: "Backend extension."})
	reg.MustRegister(registered)
	registered.Set(1)
}

func requireSamples(t *testing.T, h http.Handler, samples ...string) string {
	t.Helper()
	w := sendRequest(h, t.Context(), "/metrics", "metrics", nil)
	if w.Code != 200 {
		t.Fatalf("metrics status %d: %s", w.Code, w.Body)
	}
	report := w.Body.String()
	for _, sample := range samples {
		if !strings.Contains(report, sample+"\n") {
			t.Errorf("missing sample %q", sample)
		}
	}
	for _, s := range []string{"private", "spiffe://"} {
		if strings.Contains(report, s) {
			t.Errorf("unexpected label or metric %q", s)
		}
	}
	return report
}

func TestPrivateMetricsRegistries(t *testing.T) {
	b := &reportingBackend{probeBackend: &probeBackend{search: func(context.Context) error { return nil }}, age: 42}
	bindings := map[string]Binding{
		"main.articles": {Backend: b, Readers: []string{"spiffe://test/reader"}},
		"books":         {Backend: &reportingBackend{probeBackend: &probeBackend{}}},
	}
	grants := []string{"spiffe://test/metrics"}
	h := New(bindings, [32]byte{}, grants, Defaults())
	worker := NewMaintenanceMetrics(bindings, grants)
	metrics := http.StripPrefix("/searchlight", h.Metrics())
	for _, tc := range []struct {
		path, role string
		want       int
	}{
		{"/searchlight/metrics", "metrics", 200},
		{"/searchlight/metrics", "", 401},
		{"/searchlight/metrics", "reader", 403},
		{"/searchlight/readyz", "metrics", 404},
		{"/searchlight/livez", "metrics", 404},
	} {
		if w := sendRequest(metrics, t.Context(), tc.path, tc.role, nil); w.Code != tc.want {
			t.Errorf("%s %q returned %d", tc.path, tc.role, w.Code)
		}
	}
	denied := New(bindings, [32]byte{}, nil, Defaults()).Metrics()
	if w := sendRequest(denied, t.Context(), "/metrics", "metrics", nil); w.Code != 403 || w.Body.Len() != 0 {
		t.Fatal("omitted grant exposed metrics")
	}
	for _, path := range []string{"/readyz", "/livez", rpc.SearchlightServiceSearchProcedure} {
		if got := sendRequest(worker, t.Context(), path, "metrics", nil).Code; got != 404 {
			t.Errorf("worker %s status %d", path, got)
		}
	}
	for role, want := range map[string]int{"": 401, "reader": 403} {
		if got := sendRequest(worker, t.Context(), "/metrics", role, nil).Code; got != want {
			t.Errorf("worker metrics for %q returned %d", role, got)
		}
	}
	worker.Observe("main.articles", 2*time.Second, nil)
	worker.Observe("main.articles", time.Second, index.ErrCorrupt)
	worker.Observe("private", time.Second, nil)
	report := requireSamples(t, worker,
		"# TYPE searchlight_maintenance_duration_seconds histogram",
		`searchlight_maintenance_duration_seconds_sum{index="main.articles",outcome="success"} 2`,
		`searchlight_maintenance_duration_seconds_count{index="main.articles",outcome="error"} 1`,
		`searchlight_stage_idle_seconds{index="main.articles"} 42`,
		`searchlight_registered{index="books"} 1`,
	)
	if strings.Contains(report, "searchlight_rpc_") || strings.Contains(report, `searchlight_stage_idle_seconds{index="books"}`) {
		t.Fatal("worker exposed unobserved metrics")
	}
	search := rpc.SearchlightServiceSearchProcedure
	for _, tc := range []struct {
		role string
		body []byte
		want int
	}{
		{"reader", searchBody(t), 200}, {"", searchBody(t), 401}, {"reader", nil, 415}, {"reader", []byte{}, 400},
	} {
		if got := sendRequest(h, t.Context(), search, tc.role, tc.body).Code; got != tc.want {
			t.Errorf("search returned %d want %d", got, tc.want)
		}
	}
	for _, text := range []string{"private", "!!!"} {
		body, err := proto.Marshal(&pb.AnalyzeRequest{Namespace: "main", Index: "articles", Epoch: b.Config().Epoch, Text: text})
		if err != nil {
			t.Fatal(err)
		}
		sendRequest(h, t.Context(), rpc.SearchlightServiceAnalyzeProcedure, "reader", body)
	}
	h.Drain()
	sendRequest(h, t.Context(), search, "reader", searchBody(t))
	report = requireSamples(t, h,
		"# TYPE go_goroutines gauge",
		"# TYPE searchlight_cache_hits_total counter",
		"# TYPE searchlight_working_limit_bytes gauge",
		`searchlight_cache_hits_total{index="main.articles"} 2`,
		`searchlight_registered{index="books"} 1`,
		`searchlight_registered{index="main.articles"} 1`,
		`searchlight_rpc_admission_capacity{pool="other"} 8`,
		`searchlight_rpc_admission_rejections_total{pool="search",reason="draining"} 1`,
		`searchlight_rpc_requests_total{code="ok",method="Search"} 1`,
		`searchlight_rpc_requests_total{code="invalid_argument",method="Search"} 1`,
		`searchlight_rpc_duration_seconds_count{method="Search"} 2`,
		`searchlight_analysis_duration_seconds_count{operation="search",outcome="success"} 1`,
		`searchlight_analysis_duration_seconds_count{operation="analyze",outcome="error"} 1`,
		`searchlight_analysis_duration_seconds_count{operation="analyze",outcome="success"} 1`,
		`searchlight_http_request_duration_seconds_count{operation="search",outcome="error"} 1`,
		`searchlight_http_request_duration_seconds_count{operation="search",outcome="draining"} 1`,
		`searchlight_http_request_duration_seconds_count{operation="search",outcome="unauthenticated"} 1`,
		`searchlight_http_request_duration_seconds_count{operation="search",outcome="unsupported_media_type"} 1`,
	)
	if strings.Contains(report, "searchlight_maintenance_duration_seconds") || strings.Contains(report, "searchlight_stage_idle_seconds") {
		t.Fatal("server exposed maintenance observations")
	}
}

func TestMetricContract(t *testing.T) {
	h := newProbeHandler(&probeBackend{search: func(context.Context) error { return nil }}, Defaults())
	path := rpc.SearchlightServiceSearchProcedure
	if w := sendRequest(h, t.Context(), path, "reader", searchBody(t)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	h.Drain()
	if w := sendRequest(h, t.Context(), path, "reader", searchBody(t)); w.Code != 503 {
		t.Fatal(w.Code)
	}
	body := requireSamples(t, h,
		`searchlight_rpc_requests_total{code="ok",method="Search"} 1`,
		`searchlight_rpc_duration_seconds_count{method="Search"} 1`,
		`searchlight_rpc_in_flight{method="Search"} 0`,
		`searchlight_rpc_admission_rejections_total{pool="search",reason="draining"} 1`,
		`searchlight_rpc_admission_capacity{pool="search"} 8`,
		`searchlight_rpc_admission_in_flight{pool="search"} 0`,
	)
	assertMetricContract(t, []byte(body))
	for _, old := range []string{"calls_total", "failures_total", "admission_rejected_total", "duration_nanoseconds_total", "failure_duration_nanoseconds_total", "active_requests", "request_limit"} {
		if strings.Contains(body, "searchlight_"+old) {
			t.Errorf("legacy metric %s still present", old)
		}
	}
}
