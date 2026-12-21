package hosting

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func TestMaintenanceConfiguration(t *testing.T) {
	env := map[string]string{
		"SEARCHLIGHT_HITCH_MODE": "gateway", "SEARCHLIGHT_HITCH_ENDPOINT": "https://gateway:8443",
		"SEARCHLIGHT_HITCH_CA_FILE": "ca.pem", "SEARCHLIGHT_HITCH_CERT_FILE": "cert.pem", "SEARCHLIGHT_HITCH_KEY_FILE": "key.pem",
		"SEARCHLIGHT_INDEXES":         `[{"name":"a","fields":["body"],"keyspace":"app/a","maintenance_events":true},{"name":"b","fields":["body"],"keyspace":"app/b"}]`,
		"SEARCHLIGHT_CURSOR_KEY_FILE": "", "SEARCHLIGHT_METRICS_LISTEN_ADDR": "invalid", "SEARCHLIGHT_MAINTAIN_ONCE": "invalid",
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	cfg, err := LoadMaintenance(lookup)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Keyspaces()[0] = "other"
	if !slices.Equal(cfg.Keyspaces(), []string{"app/a", "app/b"}) {
		t.Fatal("bad scopes")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = OpenMaintenance(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled Open", err)
	}
	if _, err = LoadMaintenance(nil); err == nil {
		t.Fatal("missing lookup accepted")
	}
	for _, value := range []string{`[]`, `[{"name":"a","fields":["x"],"keyspace":"a","maintenance_events":"false"}]`, `[{"name":"a","fields":["x"],"keyspace":"a"},{"name":"b","fields":["x"],"keyspace":"a"}]`} {
		env["SEARCHLIGHT_INDEXES"] = value
		if _, err = LoadMaintenance(lookup); err == nil {
			t.Fatal(value)
		}
	}
}

func TestCloseJoinsWorker(t *testing.T) {
	started := make(chan struct{})
	exited := make(chan struct{})
	var released atomic.Int32
	m := own(nil, func() {
		select {
		case <-exited:
		default:
			t.Error("client released early")
		}
		released.Add(1)
	})
	done := make(chan error, 1)
	go func() {
		done <- m.execute(t.Context(), func(ctx context.Context) error { close(started); <-ctx.Done(); close(exited); return ctx.Err() })
	}()
	<-started
	if err := m.execute(t.Context(), nil); err == nil {
		t.Fatal("overlap")
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := m.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if !errors.Is(<-done, context.Canceled) || released.Load() != 1 || m.execute(t.Context(), nil) == nil {
		t.Fatal("close")
	}
}
