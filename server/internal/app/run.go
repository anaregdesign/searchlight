package app

import (
	"context"
	"crypto/tls"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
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

func run(ctx context.Context, role string) error {
	regs, err := registrations()
	if err != nil {
		return err
	}
	var src direct.Index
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
	switch role {
	case "searchlight-rebuild":
		return direct.Rebuild(ctx, client, src, regs[0])
	case "searchlight-init":
		return direct.Initialize(ctx, client, regs)
	case "searchlight-maintain":
		return maintain(ctx, client, regs)
	case "searchlight":
		return serve(ctx, client, regs)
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
	if raw := env("TLS_METRICS_CLIENT_URIS"); raw != "" && parse(raw, &grants) != nil {
		return nil, nil, errors.New("invalid metrics principals")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: auth, ClientCAs: ca, Certificates: []tls.Certificate{cert}}, grants, nil
}

func maintain(ctx context.Context, client *sdk.Client, regs []direct.Index) error {
	once := env("MAINTAIN_ONCE")
	if once != "" && once != "true" && once != "false" {
		return errors.New("invalid SEARCHLIGHT_MAINTAIN_ONCE")
	}
	if ctx.Err() != nil && once != "true" {
		return nil
	}
	addr := env("METRICS_LISTEN_ADDR")
	var config *tls.Config
	var grants []string
	var err error
	if addr != "" && once != "true" {
		config, grants, err = listenerTLS(tls.RequireAndVerifyClientCert)
		if err != nil {
			return err
		}
	}
	worker, err := direct.OpenMaintenance(ctx, client, regs, grants)
	if err != nil {
		return err
	}
	if once == "true" {
		return worker.Once(ctx)
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	var stopped <-chan error
	if addr != "" {
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: worker.Metrics(), TLSConfig: config, ReadHeaderTimeout: 5 * time.Second,
			ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
		done := make(chan error, 1)
		go func() { done <- srv.ServeTLS(listener, "", ""); cancel() }()
		defer srv.Close()
		stopped = done
	}
	err = worker.RunWorkers(work, func(error) { log.Print("maintenance interrupted, retrying") })
	if errors.Is(err, context.Canceled) && work.Err() != nil {
		select {
		case failure := <-stopped:
			return failure
		default:
			return nil
		}
	}
	return err
}

func serve(ctx context.Context, client *sdk.Client, regs []direct.Index) error {
	content, err := os.ReadFile(env("CURSOR_KEY_FILE"))
	if err != nil || len(content) != 32 {
		return errors.New("SEARCHLIGHT_CURSOR_KEY_FILE must contain 32 bytes")
	}

	tlsConfig, metrics, err := listenerTLS(tls.VerifyClientCertIfGiven)
	if err != nil {
		return err
	}
	l, err := limits()
	if err != nil {
		return err
	}
	rt, err := direct.Open(ctx, direct.Config{Hitch: client, Indexes: regs, CursorKey: content, MetricsReaders: metrics, Limits: l})
	if err != nil {
		return err
	}
	defer rt.Close()
	handler := http.NewServeMux()
	handler.Handle(rt.Handler())
	handler.Handle("/", rt.Operations())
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
		_ = rt.Close()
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
func rebuildSource(dest direct.Index) (direct.Index, error) {
	var src direct.Index
	if err := parse(env("REBUILD_SOURCE"), &src); err != nil {
		return direct.Index{}, err
	}
	return src, direct.ValidateRebuild(src, dest)
}
