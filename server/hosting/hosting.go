// Package hosting serves Searchlight from a host-owned HTTPS listener.
// It does not bind a socket, install signal handlers or run maintenance.
package hosting

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"os"
	"sync"

	"github.com/anaregdesign/searchlight/sdks/go/direct"
	"github.com/anaregdesign/searchlight/server/internal/config"
	"github.com/anaregdesign/searchlight/server/internal/transport"
)

// Config holds the product settings for one foreground instance. Use Load
// to configure the storage route and product trust roots.
type Config struct {
	Indexes        []direct.Index
	CursorKeyFile  string
	Limits         direct.Limits
	MetricsReaders []string

	hitch    config.Hitch
	clientCA string
}

// Load uses os.LookupEnv semantics. The host supplies its own address,
// server certificate and private key. Product client trust is still required.
func Load(lookup func(string) (string, bool)) (Config, error) {
	if lookup == nil {
		return Config{}, errors.New("missing Searchlight settings lookup")
	}
	cfg, err := config.Load(config.Server, lookup)
	if err != nil {
		return Config{}, err
	}
	return Config{
		Indexes: cfg.Indexes, CursorKeyFile: cfg.CursorKeyFile, Limits: cfg.Limits,
		MetricsReaders: cfg.MetricsReaders, hitch: cfg.Hitch, clientCA: cfg.TLS.CA,
	}, nil
}

// ClientCAFile is the Searchlight trust bundle to include on the host listener.
func (c Config) ClientCAFile() string { return c.clientCA }

// Keyspaces lists storage reservations for cross-product validation before Open.
func (c Config) Keyspaces() []string {
	names := make([]string, len(c.Indexes))
	for i, idx := range c.Indexes {
		names[i] = idx.Keyspace
	}
	return names
}

// Runtime owns the Hitch client lent to the Direct SDK. Do not copy it.
type Runtime struct {
	service    *direct.Runtime
	roots      *x509.CertPool
	closeHitch func()
	calls      sync.RWMutex
	once       sync.Once
}

// Open reads mounted files, connects to Hitch and checks existing manifests.
// The context bounds setup only. Close the result after stopping HTTP traffic.
func Open(ctx context.Context, cfg Config) (*Runtime, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := os.ReadFile(cfg.CursorKeyFile)
	if err != nil || len(key) != 32 {
		return nil, errors.New("cursor key file must contain 32 bytes")
	}
	roots, err := transport.Roots(cfg.ClientCAFile())
	if err != nil {
		return nil, err
	}
	client, err := transport.ConnectHitch(cfg.hitch)
	if err != nil {
		return nil, err
	}
	rt, err := direct.Open(ctx, direct.Config{
		Hitch: client, Indexes: cfg.Indexes, CursorKey: key, MetricsReaders: cfg.MetricsReaders, Limits: cfg.Limits,
	})
	if err != nil {
		client.Close()
		return nil, err
	}
	return &Runtime{service: rt, roots: roots, closeHitch: client.Close}, nil
}

// Handler returns the original service prefix and all five ConnectRPC methods.
func (r *Runtime) Handler() (string, http.Handler) {
	path, next := r.service.Handler()
	return path, r.protect(next)
}

// Metrics serves only GET /metrics. Use http.StripPrefix for a nested mount.
func (r *Runtime) Metrics() http.Handler { return r.protect(r.service.Metrics()) }

// Probes serves only /livez and /readyz. Restrict access at the listener.
func (r *Runtime) Probes() http.Handler { return r.track(r.service.Probes()) }

// Ready checks every index under one bounded deadline.
func (r *Runtime) Ready(ctx context.Context) bool {
	r.calls.RLock()
	defer r.calls.RUnlock()
	return r.service.Ready(ctx)
}

// Drain stops new admissions without interrupting admitted calls.
func (r *Runtime) Drain() { _ = r.service.Close() }

// Close drains the service, waits for active requests and releases Hitch once.
func (r *Runtime) Close() error {
	r.once.Do(func() {
		r.Drain()
		r.calls.Lock()
		defer r.calls.Unlock()
		r.closeHitch()
	})
	return nil
}

func (r *Runtime) track(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.calls.RLock()
		defer r.calls.RUnlock()
		next.ServeHTTP(w, req)
	})
}

func (r *Runtime) protect(next http.Handler) http.Handler {
	return r.track(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !trusted(req.TLS, r.roots) {
			// Preserve the SDK's unauthenticated response, including Connect errors
			// and metrics. Never alter the request seen by another host route.
			req = req.WithContext(req.Context())
			req.TLS = nil
		}
		next.ServeHTTP(w, req)
	}))
}

// The listener may trust several issuers. A verified leaf still needs a
// clientAuth path to Searchlight's roots before the SDK reads its URI.
func trusted(state *tls.ConnectionState, roots *x509.CertPool) bool {
	if roots == nil || state == nil || state.Version < tls.VersionTLS13 || len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return false
	}
	chain := state.VerifiedChains[0]
	intermediates := x509.NewCertPool()
	for _, cert := range chain[1:] {
		intermediates.AddCert(cert)
	}
	_, err := chain[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}})
	return err == nil
}
