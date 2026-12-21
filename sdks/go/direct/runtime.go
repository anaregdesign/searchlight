// Package direct executes Searchlight operations in a trusted Go process.
// The host owns the Hitch client, authenticates local callers and starts any
// maintenance explicitly. Opening a runtime never initializes an index.
package direct

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/api"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

// Limits bounds simultaneous work across both clients and RPC handlers.
type Limits = api.Limits

// DefaultLimits returns the Server defaults.
func DefaultLimits() Limits { return api.Defaults() }

// Config is copied by Open, except for the borrowed Hitch connection.
// CursorKey must contain the same 32 random bytes on all serving replicas.
// Leave Limits entirely zero to use DefaultLimits.
type Config struct {
	Hitch          *hitch.Client
	Indexes        []Index
	CursorKey      []byte
	MetricsReaders []string
	Limits         Limits
}

// Runtime is shared by all callers using the same set of indexes.
type Runtime struct {
	handler *api.Handler
}

func openIndex(ctx context.Context, client *hitch.Client, r Index, initialize bool) (*store.Store, error) {
	space, err := client.Keyspace(index.Keyspace(r.Namespace))
	if err != nil {
		return nil, err
	}
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, space, cfg, initialize, r.MaintenanceEvents)
}

func bind(ctx context.Context, client *hitch.Client, indexes []Index, initialize bool) (map[string]api.Binding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if client == nil {
		return nil, errors.New("missing Hitch client")
	}
	if err := ValidateIndexes(indexes); err != nil {
		return nil, err
	}
	bindings := make(map[string]api.Binding, len(indexes))
	for _, r := range indexes {
		db, err := openIndex(ctx, client, r, initialize)
		if err != nil {
			return nil, fmt.Errorf("open index %q: %w", r.qualified(), err)
		}
		bindings[r.qualified()] = api.Binding{Backend: db, Readers: slices.Clone(r.Readers), Writers: slices.Clone(r.Writers)}
	}
	return bindings, nil
}

// Initialize explicitly creates missing manifests. Each index is independent.
func Initialize(ctx context.Context, client *hitch.Client, indexes []Index) error {
	_, err := bind(ctx, client, indexes, true)
	return err
}

// Open validates configuration and opens existing manifests. No listener or
// maintenance loop is started. The opening context is only used during setup.
func Open(ctx context.Context, c Config) (*Runtime, error) {
	if len(c.CursorKey) != 32 || !validGrants(c.MetricsReaders) {
		return nil, errors.New("invalid cursor key or metrics grant")
	}
	l := c.Limits
	if l == (Limits{}) {
		l = DefaultLimits()
	}
	if l.Search < 1 || l.Search > 1024 || l.Other < 1 || l.Other > 1024 || l.Write < 1 || l.Write > 1024 ||
		l.WorkingBytes < 384<<20 || l.Timeout < time.Millisecond || l.Timeout > 10*time.Minute {
		return nil, errors.New("invalid admission limits")
	}
	bindings, err := bind(ctx, c.Hitch, c.Indexes, false)
	if err != nil {
		return nil, err
	}
	return &Runtime{handler: api.New(bindings, [32]byte(c.CursorKey), slices.Clone(c.MetricsReaders), l)}, nil
}

// NewClient binds a URI authenticated by the trusted host. Grant checks run
// per operation, including for syntactically valid but unregistered callers.
func (r *Runtime) NewClient(principal string) (*sdk.Client, error) {
	if !validGrants([]string{principal}) {
		return nil, errors.New("invalid caller URI")
	}
	if r.handler.Draining() {
		return nil, errors.New("runtime closed")
	}
	return sdk.NewClientWithBackend(r.handler.Local(principal))
}

// Handler returns the service prefix and authenticated ConnectRPC handler.
// The host must verify client certificates on the TLS listener.
func (r *Runtime) Handler() (string, http.Handler) { return r.handler.RPC() }

// Operations serves only the health probes and protected metrics.
func (r *Runtime) Operations() http.Handler { return http.HandlerFunc(r.handler.Operations) }

// Ready checks all indexes using the same bounded probe as GET /readyz.
func (r *Runtime) Ready(ctx context.Context) bool { return r.handler.Ready(ctx) }

// Metrics only serves GET /metrics with a separate client certificate grant.
func (r *Runtime) Metrics() http.Handler { return r.handler.Metrics() }

// Probes serves the health checks without granting access to metrics.
func (r *Runtime) Probes() http.Handler { return http.HandlerFunc(r.handler.Probes) }

// Close stops admission and fails readiness. Already admitted calls finish
// under their deadlines. Drain callers before closing the borrowed Hitch client.
func (r *Runtime) Close() error { r.handler.Drain(); return nil }
