package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/api"
	"github.com/anaregdesign/searchlight/server/internal/index"
	"github.com/anaregdesign/searchlight/server/internal/store"
)

// Main owns signals and process exits. Operational roles use separate entry points.
func Main(role string) {
	if len(os.Args) != 1 {
		log.Fatalf("%s accepts no command-line arguments", role)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := commandResult(ctx, role, run(ctx, role))
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}

// A signal during a one-shot job must not look like a completed operation.
// Serving and continuous maintenance return nil after graceful shutdown.
func commandResult(ctx context.Context, role string, err error) error {
	if err != nil {
		return err
	}
	if role == "searchlight" || role == "searchlight-maintain" && env("MAINTAIN_ONCE") != "true" {
		return nil
	}
	return ctx.Err()
}

func open(ctx context.Context, client *sdk.Client, r registration, initialize bool) (*store.Store, error) {
	space, err := client.Keyspace(r.Keyspace)
	if err != nil {
		return nil, err
	}
	cfg, err := r.config()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, space, cfg, initialize)
}

func run(ctx context.Context, role string) error {
	regs, err := registrations()
	if err != nil {
		return err
	}
	var src registration
	if role == "searchlight-rebuild" {
		if len(regs) != 1 {
			return errors.New("one rebuild destination required")
		}
		src, err = rebuildSource(regs[0])
		if err != nil {
			return err
		}
	}
	client, err := connectHitch()
	if err != nil {
		return err
	}
	defer client.Close()
	if role == "searchlight-rebuild" {
		return rebuild(ctx, client, src, regs[0])
	}
	bindings := make(map[string]api.Binding, len(regs))
	for _, reg := range regs {
		db, err := open(ctx, client, reg, role == "searchlight-init")
		if err != nil {
			return fmt.Errorf("open index %q: %w", reg.Name, err)
		}
		bindings[reg.Name] = api.Binding{Backend: db, Readers: reg.Readers, Writers: reg.Writers}
	}
	switch role {
	case "searchlight-init":
		return nil
	case "searchlight-maintain":
		return maintain(ctx, bindings)
	case "searchlight":
		return serve(ctx, bindings)
	default:
		return errors.New("invalid command")
	}
}

func listenerTLS(auth tls.ClientAuthType) (*tls.Config, []string, error) {
	cert, err := tls.LoadX509KeyPair(env("TLS_CERT_FILE"), env("TLS_KEY_FILE"))
	if err != nil {
		return nil, nil, err
	}
	ca, err := roots("TLS_CLIENT_CA_FILE")
	if err != nil {
		return nil, nil, err
	}
	var grants []string
	if raw := env("TLS_METRICS_CLIENT_URIS"); raw != "" && (parse(raw, &grants) != nil || !validGrants(grants)) {
		return nil, nil, errors.New("invalid metrics principals")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: auth, ClientCAs: ca, Certificates: []tls.Certificate{cert}}, grants, nil
}

func maintain(ctx context.Context, bindings map[string]api.Binding) error {
	once := env("MAINTAIN_ONCE")
	if once != "" && once != "true" && once != "false" {
		return errors.New("invalid SEARCHLIGHT_MAINTAIN_ONCE")
	}
	// A continuous worker can expose its own observations without ever
	// mounting the cursor key or granting access to the serving RPCs.
	var metrics *api.MaintenanceMetrics
	var stopped <-chan error
	if addr := env("METRICS_LISTEN_ADDR"); addr != "" && once != "true" {
		config, grants, err := listenerTLS(tls.RequireAndVerifyClientCert)
		if err != nil {
			return err
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		metrics = api.NewMaintenanceMetrics(bindings, grants)
		srv := &http.Server{Handler: metrics, TLSConfig: config, ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
		done := make(chan error, 1)
		go func() { done <- srv.ServeTLS(listener, "", "") }()
		defer srv.Close()
		stopped = done
	}
	for {
		for name, b := range bindings {
			start := time.Now()
			err := b.Backend.Maintain(ctx)
			if metrics != nil {
				metrics.Observe(name, time.Since(start), err)
			}
			if err != nil {
				if once == "true" || errors.Is(err, index.ErrCorrupt) {
					return err
				}
				log.Print("maintenance interrupted, retrying")
			}
		}
		if once == "true" {
			return nil
		}
		select {
		case err := <-stopped:
			return err
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

func serve(ctx context.Context, bindings map[string]api.Binding) error {
	var key [32]byte
	content, err := os.ReadFile(env("CURSOR_KEY_FILE"))
	if err != nil || len(content) != len(key) {
		return errors.New("SEARCHLIGHT_CURSOR_KEY_FILE must contain 32 bytes")
	}
	copy(key[:], content)
	tlsConfig, metrics, err := listenerTLS(tls.VerifyClientCertIfGiven)
	if err != nil {
		return err
	}
	l, err := limits()
	if err != nil {
		return err
	}
	handler := api.New(bindings, key, metrics, l)
	addr := env("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	// Anonymous TLS is permitted only for network-restricted health probes.
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: l.Timeout, WriteTimeout: l.Timeout + 5*time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10,
		TLSConfig: tlsConfig,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServeTLS("", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		handler.Drain()
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := server.Shutdown(shutdown); e != nil {
			_ = server.Close()
			return e
		}
		return nil
	}
}

// Validate both histories before even connecting to Hitch. Opening a fresh
// destination can persist its manifest, so a late epoch check is unsafe.
func rebuildSource(dest registration) (registration, error) {
	var src registration
	if parse(env("REBUILD_SOURCE"), &src) != nil || src.Name != dest.Name || src.Keyspace == dest.Keyspace ||
		src.Epoch == "" || dest.Epoch == "" || src.Epoch == dest.Epoch {
		return registration{}, errors.New("rebuild requires the same index name, distinct Keyspaces and two explicit, distinct epochs")
	}
	if _, err := src.config(); err != nil {
		return registration{}, fmt.Errorf("invalid SEARCHLIGHT_REBUILD_SOURCE: %w", err)
	}
	if _, err := dest.config(); err != nil {
		return registration{}, fmt.Errorf("invalid rebuild destination: %w", err)
	}
	return src, nil
}

// rebuild copies a frozen index, including delete versions. It never changes
// grants or serving routes. The operator must fence both histories throughout.
func rebuild(ctx context.Context, client *sdk.Client, src, dest registration) error {
	source, e := open(ctx, client, src, false)
	if e != nil {
		return e
	}
	target, e := open(ctx, client, dest, true)
	if e != nil {
		return e
	}
	return copyFrozen(ctx, source, target)
}

type inventory interface {
	Walk(context.Context, func(index.Document) error) error
	Get(context.Context, string) (index.Document, error)
}

type destination interface {
	inventory
	Write(context.Context, []index.Document) error
	Maintain(context.Context) error
}

// A resume can only contain exact copies of current source records. A stale
// version, conflicting payload or extra tombstone means a different history.
func checkSubset(ctx context.Context, source, target inventory) (uint64, error) {
	var checked uint64
	err := target.Walk(ctx, func(d index.Document) error {
		old, err := source.Get(ctx, d.ID)
		if err != nil {
			return err
		}
		if old.Version != d.Version || old.Deleted != d.Deleted || !maps.Equal(old.Fields, d.Fields) {
			return index.ErrCorrupt
		}
		checked++
		return nil
	})
	return checked, err
}

func copyFrozen(ctx context.Context, source inventory, target destination) error {
	if _, err := checkSubset(ctx, source, target); err != nil {
		return fmt.Errorf("existing destination does not match frozen source: %w", err)
	}
	batch := make([]index.Document, 0, 32)
	batches := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if e := target.Write(ctx, batch); e != nil {
			return e
		}
		batch = batch[:0]
		batches++
		if batches%8 == 0 {
			return target.Maintain(ctx)
		}
		return nil
	}
	var total uint64
	e := source.Walk(ctx, func(d index.Document) error {
		total++
		batch = append(batch, d)
		if len(batch) == cap(batch) {
			return flush()
		}
		return nil
	})
	if e != nil {
		return e
	}
	if e = flush(); e != nil {
		return e
	}
	if e = target.Maintain(ctx); e != nil {
		return e
	}
	checked, e := checkSubset(ctx, source, target)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if checked != total {
		return index.ErrCorrupt
	}
	log.Printf("verified %d retained IDs, destination remains offline", checked)
	return nil
}
