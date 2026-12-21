package direct

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func TestExplicitConfiguration(t *testing.T) {
	i := Index{Name: "articles", Namespace: "main", Fields: []string{"body"}}
	cfg, e := i.config()
	if e != nil || cfg.Partitions != 1 {
		t.Fatalf("default partitions: %v %v", cfg, e)
	}
	if ValidateIndexes([]Index{i, i}) == nil {
		t.Fatal("duplicate index")
	}
	left, right := i, i
	left.Epoch = "1234567890abcdef1234567890abcdef"
	right.Epoch = left.Epoch
	right.Name = "secondary"
	if ValidateIndexes([]Index{left, right}) == nil {
		t.Fatal("duplicate explicit epoch in Namespace")
	}
	right.Namespace = "preview"
	right.Name = left.Name
	if err := ValidateIndexes([]Index{left, right}); err != nil {
		t.Fatal("distinct Namespaces", err)
	}
	if _, e := Open(t.Context(), Config{Indexes: []Index{i}, CursorKey: make([]byte, 32)}); e == nil {
		t.Fatal("nil Hitch client")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	c := Config{CursorKey: make([]byte, 32)}
	if _, e := Open(ctx, c); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, l := range []Limits{{Search: 1}, {Search: 1025, Other: 1, Write: 1, WorkingBytes: 384 << 20, Timeout: time.Minute}} {
		c.Limits = l
		if _, e := Open(ctx, c); e == nil || errors.Is(e, context.Canceled) {
			t.Fatal("invalid limits not rejected")
		}
	}
}

type maintenanceProbe struct {
	index.Backend
	calls  int
	result error
}

func (p *maintenanceProbe) Maintain(context.Context) error { p.calls++; return p.result }

func TestExplicitMaintenance(t *testing.T) {
	p := &maintenanceProbe{result: index.ErrLimit}
	b := map[string]api.Binding{"a": {Backend: p}}
	m := &Maintenance{bindings: b, metrics: api.NewMaintenanceMetrics(b, nil)}
	if e := m.Once(t.Context()); e != index.ErrLimit || p.calls != 1 {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if e := m.RunWorkers(ctx, func(error) { cancel() }); !errors.Is(e, context.Canceled) || p.calls != 2 {
		t.Fatal(e)
	}
	p.result = index.ErrCorrupt
	if e := m.RunWorkers(t.Context(), func(error) { t.Fatal("must stop on corruption") }); !errors.Is(e, index.ErrCorrupt) || p.calls != 3 {
		t.Fatal(e)
	}
}
