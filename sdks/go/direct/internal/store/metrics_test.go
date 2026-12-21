package store

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
)

// Gather from the same registry a Prometheus scrape uses. Require the
// exact label set so IDs, query text and errors cannot become dimensions.
func sample(t *testing.T, reg *prometheus.Registry, name string, want map[string]string) (uint64, float64) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, m := range family.Metric {
			got := map[string]string{}
			for _, pair := range m.Label {
				got[pair.GetName()] = pair.GetValue()
			}
			if !maps.Equal(got, want) {
				continue
			}
			if h := m.GetHistogram(); h != nil {
				if len(h.Bucket) == 0 || h.Bucket[0].GetUpperBound() != 0.000025 || h.Bucket[len(h.Bucket)-1].GetUpperBound() < 30 {
					t.Fatal("unexpected duration buckets", h.Bucket)
				}
				return h.GetSampleCount(), h.GetSampleSum()
			}
			if c := m.GetCounter(); c != nil {
				return 0, c.GetValue()
			}
		}
	}
	t.Fatalf("missing %s %v", name, want)
	return 0, 0
}

func TestStorageMetricsCaptureSlowAndFailedSDKCalls(t *testing.T) {
	ctx := t.Context()
	reg := prometheus.NewPedanticRegistry()
	s := newTestStore(t, 1)
	s.RegisterMetrics(prometheus.WrapRegistererWith(prometheus.Labels{"index": "articles"}, reg))
	other := newTestStore(t, 1)
	other.RegisterMetrics(prometheus.WrapRegistererWith(prometheus.Labels{"index": "other"}, reg))
	m := s.kv.(*memorySpace)
	const delay = 3 * time.Millisecond
	m.before = func(a *sdk.ApplyRequest) error {
		if mutates(a, headTag) {
			time.Sleep(delay)
		}
		return nil
	}
	writeDocs(t, s, putDoc("a", 1, "alpha beta"), putDoc("b", 1, "alpha"), putDoc("c", 1, "beta"), putDoc("d", 1, "other"))
	m.before = nil
	q := queryFor(t, "alpha beta")
	q.Limit = 10
	q.ReturnFields = []string{"body"}
	m.onBlocks = func(_ [][]byte) error { time.Sleep(delay); return sdk.ErrUnavailable }
	if _, e := s.Search(ctx, q); !errors.Is(e, sdk.ErrUnavailable) {
		t.Fatal(e)
	}
	m.onBlocks = nil
	if p := hitsFor(t, s, q); len(p.Hits) != 1 || p.Hits[0].ID != "a" {
		t.Fatal(p)
	}
	m.after = func(a *sdk.ApplyRequest) error {
		if mutates(a, headTag) {
			return sdk.ErrUnknownCommit
		}
		return nil
	}
	if e := s.Write(ctx, []index.Document{deleteDoc("b", 2)}); !errors.Is(e, index.ErrUnknown) {
		t.Fatal(e)
	}
	m.after = nil
	if _, e := s.apply(ctx, &sdk.ApplyRequest{Checks: []*sdk.Check{sdk.CheckAbsent(manifestKey)}}); !errors.Is(e, index.ErrAborted) {
		t.Fatal(e)
	}

	const hitch = "searchlight_hitch_request_duration_seconds"
	const phase = "searchlight_phase_duration_seconds"
	for _, tt := range []struct {
		family, key, name, outcome string
		count                      uint64
		slow                       bool
	}{
		{hitch, "operation", "apply", "success", 7, true},
		{hitch, "operation", "apply", "unknown", 1, false},
		{hitch, "operation", "apply", "conflict", 1, false},
		{hitch, "operation", "batch_get", "success", 4, false},
		{hitch, "operation", "batch_get_keys", "unavailable", 1, true},
		{hitch, "operation", "batch_get_keys", "success", 2, false},
		{phase, "phase", "publish", "success", 1, true},
		{phase, "phase", "publish", "unknown", 1, false},
		{phase, "phase", "write_analysis", "success", 2, false},
		{phase, "phase", "write_build", "success", 2, false},
		{phase, "phase", "search_heads", "success", 2, false},
		{phase, "phase", "search_head_batch", "success", 2, false},
		{phase, "phase", "search_project", "success", 1, false},
		{phase, "phase", "search_lexicon", "unavailable", 1, true},
		{phase, "phase", "search_lexicon", "success", 1, false},
		{phase, "phase", "search_rank", "success", 1, false},
	} {
		n, sum := sample(t, reg, tt.family, map[string]string{"index": "articles", tt.key: tt.name, "outcome": tt.outcome})
		if n != tt.count || tt.slow && sum < delay.Seconds() {
			t.Fatalf("%+v got %d observations totaling %g seconds", tt, n, sum)
		}
	}
	for name, want := range map[string]float64{"articles": 3, "other": 0} {
		_, n := sample(t, reg, "searchlight_search_candidates_total", map[string]string{"index": name})
		if n != want {
			t.Fatalf("candidates for %s: got %v, want %v", name, n, want)
		}
	}
}

func TestMaintenanceMetricsAndFailureLabels(t *testing.T) {
	reg := prometheus.NewRegistry()
	s := newTestStore(t, 1)
	s.RegisterMetrics(reg)
	for v := uint64(1); v <= 8; v++ {
		writeDocs(t, s, putDoc("a", v, "history"))
	}
	if e := s.Maintain(t.Context()); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"merge", "sweep"} {
		if n, _ := sample(t, reg, "searchlight_phase_duration_seconds", map[string]string{"phase": name, "outcome": "success"}); n != 1 {
			t.Fatal(name, n)
		}
	}
	if n, _ := sample(t, reg, "searchlight_hitch_request_duration_seconds", map[string]string{"operation": "scan", "outcome": "success"}); n == 0 {
		t.Fatal("no scan timing")
	}
	for e, label := range map[error]string{
		context.Canceled: "canceled", context.DeadlineExceeded: "deadline_exceeded",
		errors.Join(index.ErrUnknown, context.DeadlineExceeded): "unknown",
		index.ErrLimit: "resource_exhausted", index.ErrCorrupt: "corrupt", index.ErrInvalid: "invalid",
		restart: "conflict", errors.New("example private value"): "error",
	} {
		if got := outcome(e); got != label {
			t.Fatalf("outcome(%v)=%s, want %s", e, got, label)
		}
	}
}
