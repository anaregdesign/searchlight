package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"maps"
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
	err := run(ctx, role)
	cancel()
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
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
	client, err := connectHitch()
	if err != nil {
		return err
	}
	defer client.Close()
	if role == "searchlight-rebuild" {
		if len(regs) != 1 {
			return errors.New("one rebuild destination required")
		}
		return rebuild(ctx, client, regs[0])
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

func maintain(ctx context.Context, bindings map[string]api.Binding) error {
	once := env("MAINTAIN_ONCE")
	if once != "" && once != "true" && once != "false" {
		return errors.New("invalid SEARCHLIGHT_MAINTAIN_ONCE")
	}
	for {
		for _, b := range bindings {
			err := b.Backend.Maintain(ctx)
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
		case <-ctx.Done():
			return ctx.Err()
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
	cert, err := tls.LoadX509KeyPair(env("TLS_CERT_FILE"), env("TLS_KEY_FILE"))
	if err != nil {
		return err
	}
	roots, err := roots("TLS_CLIENT_CA_FILE")
	if err != nil {
		return err
	}
	var metrics []string
	if raw := env("TLS_METRICS_CLIENT_URIS"); raw != "" && (parse(raw, &metrics) != nil || !validGrants(metrics)) {
		return errors.New("invalid metrics principals")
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
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.VerifyClientCertIfGiven, ClientCAs: roots, Certificates: []tls.Certificate{cert}},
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

// rebuild copies a frozen index, including delete versions. It never changes
// grants or serving routes. The operator must fence both histories throughout.
func rebuild(ctx context.Context, client *sdk.Client, dest registration) error {
	var src registration
	if parse(env("REBUILD_SOURCE"), &src) != nil || src.Name != dest.Name || src.Keyspace == dest.Keyspace || src.Epoch == "" {
		return errors.New("set SEARCHLIGHT_REBUILD_SOURCE with the same index, explicit epoch and a distinct Keyspace")
	}
	source, e := open(ctx, client, src, false)
	if e != nil {
		return e
	}
	target, e := open(ctx, client, dest, true)
	if e != nil {
		return e
	}
	if bytes.Equal(source.Config().Epoch, target.Config().Epoch) {
		return errors.New("rebuild must use a new epoch")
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
	var total, checked uint64
	e = source.Walk(ctx, func(d index.Document) error {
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
	e = target.Walk(ctx, func(d index.Document) error {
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
	if e != nil {
		return e
	}
	if checked != total {
		return index.ErrCorrupt
	}
	log.Printf("verified %d retained IDs, destination remains offline", checked)
	return nil
}
