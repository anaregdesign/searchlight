// Package app assembles the Server and offline commands from typed settings and mounted files.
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
	"github.com/anaregdesign/searchlight/server/hosting"
	"github.com/anaregdesign/searchlight/server/internal/config"
	"github.com/anaregdesign/searchlight/server/internal/transport"
)

// Main owns signals and process exits. Operational roles use separate entry points.
func Main(role string) {
	if len(os.Args) != 1 {
		log.Fatalf("%s accepts no command-line arguments", role)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var err error
	if role == config.Server {
		err = serve(ctx, os.LookupEnv)
	} else {
		var cfg config.Config
		if cfg, err = config.Load(role, os.LookupEnv); err == nil {
			err = commandResult(ctx, cfg, run(ctx, cfg))
		}
	}
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}

// A signal during a one-shot job must not look like a completed operation.
// Serving and continuous maintenance return nil after graceful shutdown.
func commandResult(ctx context.Context, cfg config.Config, err error) error {
	if err != nil {
		return err
	}
	if cfg.Command == config.Server || cfg.Command == config.Maintain && !cfg.MaintainOnce {
		return nil
	}
	return ctx.Err()
}

func run(ctx context.Context, cfg config.Config) error {
	client, err := transport.ConnectHitch(cfg.Hitch)
	if err != nil {
		return err
	}
	defer client.Close()
	switch cfg.Command {
	case config.Rebuild:
		return direct.Rebuild(ctx, client, cfg.RebuildSource, cfg.Indexes[0])
	case config.Initialize:
		return direct.Initialize(ctx, client, cfg.Indexes)
	case config.Maintain:
		return maintain(ctx, client, cfg)
	default:
		return errors.New("invalid command")
	}
}

func maintain(ctx context.Context, client *sdk.Client, cfg config.Config) error {
	if ctx.Err() != nil && !cfg.MaintainOnce {
		return nil
	}
	var tlsConfig *tls.Config
	var err error
	if cfg.Address != "" {
		tlsConfig, err = transport.ListenerTLS(cfg.TLS, tls.RequireAndVerifyClientCert)
		if err != nil {
			return err
		}
	}
	worker, err := direct.OpenMaintenance(ctx, client, cfg.Indexes, cfg.MetricsReaders)
	if err != nil {
		return err
	}
	if cfg.MaintainOnce {
		return worker.Once(ctx)
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	var stopped <-chan error
	if cfg.Address != "" {
		listener, err := net.Listen("tcp", cfg.Address)
		if err != nil {
			return err
		}
		srv := &http.Server{Handler: worker.Metrics(), TLSConfig: tlsConfig, ReadHeaderTimeout: 5 * time.Second,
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

func serve(ctx context.Context, lookup config.Lookup) error {
	cfg, err := hosting.Load(lookup)
	if err != nil {
		return err
	}
	address, files, err := config.LoadListener(lookup)
	if err != nil {
		return err
	}
	files.CA = cfg.ClientCAFile()
	tlsConfig, err := transport.ListenerTLS(files, tls.VerifyClientCertIfGiven)
	if err != nil {
		return err
	}
	rt, err := hosting.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer rt.Close()
	handler := http.NewServeMux()
	handler.Handle(rt.Handler())
	handler.Handle("/metrics", rt.Metrics())
	handler.Handle("/livez", rt.Probes())
	handler.Handle("/readyz", rt.Probes())
	// Anonymous TLS is permitted only for network-restricted health probes.
	server := &http.Server{Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: cfg.Limits.Timeout, WriteTimeout: cfg.Limits.Timeout + 5*time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10,
		TLSConfig: tlsConfig,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServeTLS("", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		rt.Drain()
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if e := server.Shutdown(shutdown); e != nil {
			_ = server.Close()
			return e
		}
		return nil
	}
}
