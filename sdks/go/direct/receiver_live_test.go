//go:build live

package direct

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	sdk "github.com/anaregdesign/searchlight/sdks/go"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

type blockedIndex struct {
	index.Backend
	armed            atomic.Bool
	started, release chan struct{}
}

func (b *blockedIndex) Maintain(ctx context.Context) error {
	if b.armed.CompareAndSwap(true, false) {
		close(b.started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-b.release:
		}
	}
	return b.Backend.Maintain(ctx)
}

// The operator is isolated to the fixture. Product code never administers
// assignments. A second Hitch client writes real documents and markers.
func TestLiveReceiver(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	config := func(dir string) hitch.DirectConfig {
		roots := x509.NewCertPool()
		ca, e := os.ReadFile(dir + "/ca.pem")
		must(e)
		if !roots.AppendCertsFromPEM(ca) {
			t.Fatal("issuer")
		}
		cert, e := tls.LoadX509KeyPair(dir+"/cert.pem", dir+"/key.pem")
		must(e)
		c := hitch.DirectConfig{Credentials: hitch.Credentials{Certificate: cert, RootCAs: roots}}
		for i := uint64(1); i <= 3; i++ {
			c.SeedStores = append(c.SeedStores, hitch.SeedStore{StoreID: i, Origin: fmt.Sprintf("https://store-%d:8443", i)})
		}
		return c
	}
	admin, e := hitch.NewDirectMessagingAdmin(config("/operator"))
	must(e)
	defer admin.Close()
	client := func() *hitch.Client {
		c, e := hitch.NewDirectClient(config("/coordinator"))
		must(e)
		t.Cleanup(c.Close)
		return c
	}
	hc := client()
	var regs []Index
	var positions []hitch.AssignmentPosition
	for i := range 9 {
		ns := fmt.Sprintf("t%d", i)
		regs = append(regs, Index{Namespace: ns, Name: "books", MaintenanceEvents: true, Writers: []string{"spiffe://searchlight.test/writer"}, Fields: []string{"body"}})
		positions = append(positions, hitch.AssignmentPosition{Keyspace: index.Keyspace(ns), Subscription: hitch.Subscription{TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup, Consumer: "worker-1"}})
	}
	must(Initialize(ctx, hc, regs))
	service, e := Open(ctx, Config{Hitch: hc, CursorKey: make([]byte, 32), Indexes: regs})
	must(e)
	defer service.Close()
	mux := http.NewServeMux()
	mux.Handle(service.Handler())
	writer := config("/writer").Credentials
	srv := httptest.NewUnstartedServer(mux)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: writer.RootCAs}
	srv.StartTLS()
	defer srv.Close()
	transport := srv.Client().Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{writer.Certificate}
	defer transport.CloseIdleConnections()
	remote, e := sdk.NewClient(&http.Client{Transport: transport}, srv.URL)
	must(e)
	epochs := map[string][]byte{}
	for _, r := range regs {
		info, e := remote.DescribeIndex(ctx, r.Namespace, r.Name)
		must(e)
		epochs[r.Namespace] = info.Epoch
	}
	write := func(id string) {
		for _, r := range regs {
			_, e := remote.Write(ctx, &sdk.WriteRequest{Namespace: r.Namespace, Index: r.Name, Epoch: epochs[r.Namespace], Changes: []*sdk.Change{sdk.Put(id, 1, &sdk.Field{Name: "body", Text: "event"})}})
			must(e)
		}
	}
	handoff := func(rev uint64, worker string) {
		states, e := hc.InspectMany(ctx, positions)
		must(e)
		for i, p := range positions {
			must(states[i].Err)
			state := states[i].State
			_, e = admin.Rebalance(ctx, hitch.RebalancePlan{Keyspace: p.Keyspace, TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup, Reason: "receiver qualification",
				RoutingRevision: state.RoutingRevision, ClusterIncarnation: state.Incarnation, ExpectedRevisions: []uint64{state.Revision}, Revision: rev,
				Workers: []hitch.Worker{{Principal: "client", Consumer: worker}}})
			must(e)
		}
	}
	// This independent observer is never used to discover work by a Receiver.
	verifyRange := func(want uint64, worker string, blocked bool) {
		deadline := time.Now().Add(35 * time.Second)
		for {
			r, err := hc.InspectMany(ctx, positions)
			must(err)
			var pending []string
			for i, x := range r {
				must(x.Err)
				s := x.State
				next := want
				if blocked && i == 0 {
					next--
				}
				if !x.Confirmed || s.Owner != worker || s.NextOffset != next || s.EndOffset != want {
					pending = append(pending, fmt.Sprintf("%d:%s@%d/%d#%d", i, s.Owner, s.NextOffset, s.EndOffset, s.Epoch))
				}
			}
			if len(pending) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("unconfirmed", want, worker, pending)
			}
			time.Sleep(30 * time.Millisecond)
		}
	}
	verify := func(want uint64, worker string) { verifyRange(want, worker, false) }
	handoff(1, "worker-1")
	write("backlog")
	first, e := OpenMaintenance(ctx, client(), regs, nil, "worker-1")
	must(e)
	second, e := OpenMaintenance(ctx, client(), regs, nil, "worker-2")
	must(e)
	binding := first.bindings["t0.books"]
	gate := &blockedIndex{Backend: binding.Backend, started: make(chan struct{}), release: make(chan struct{})}
	binding.Backend = gate
	first.bindings["t0.books"] = binding
	limits := workerpool.DefaultLimits()
	limits.Workers = 2
	pool, e := workerpool.New(limits)
	must(e)
	report := func(e error) { t.Logf("retry %v", e) }
	must(first.RegisterWorkers(pool, report))
	stopped := make(chan error, 1)
	go func() { stopped <- pool.Run(ctx) }()
	standalone, stop := context.WithCancel(ctx)
	defer stop()
	joined := make(chan error, 1)
	go func() { joined <- second.RunWorkers(standalone, report) }()
	verify(1, "worker-1")
	before := runtime.NumGoroutine()
	opens, inspections := first.opens.Load(), first.inspections.Load()
	if opens == 0 || inspections == 0 {
		t.Fatal("missing active allocation")
	}
	time.Sleep(30 * time.Second)
	st := pool.Stats()
	t.Logf("idle=30s goroutines=%d..%d receiver=%d workers=%d bytes=%d opens=%d..%d inspections=%d..%d standby=%d/%d", before, runtime.NumGoroutine(), st.Used.Receivers, st.Used.Workers, st.Used.Bytes, opens, first.opens.Load(), inspections, first.inspections.Load(), second.opens.Load(), second.inspections.Load())
	if first.opens.Load() != opens || first.inspections.Load() != inspections || second.opens.Load() != 0 || second.inspections.Load() != 0 || st.Used.Receivers != 1 {
		t.Fatal("idle churn or standby activation")
	}
	start := time.Now()
	write("idle")
	verify(2, "worker-1")
	t.Logf("post-idle 9 commits through durable ACK %s", time.Since(start))
	gate.armed.Store(true)
	write("blocked")
	select {
	case <-gate.started:
	case <-time.After(5 * time.Second):
		t.Fatal("missing blocked pass")
	}
	verifyRange(3, "worker-1", true)
	close(gate.release)
	verify(3, "worker-1")
	t.Log("eight other Namespaces settled while the ninth pass held one Worker")
	handoff(2, "worker-2")
	write("replacement")
	verify(4, "worker-2")
	pool.Quiesce()
	<-pool.Done()
	must(<-stopped)
	must(first.ReleaseAssignments(ctx))
	if pool.Stats().Used != (workerpool.Cost{}) {
		t.Fatal("leaked pool reservations")
	}
	verify(4, "worker-2")
	stop()
	if err := <-joined; !errors.Is(err, context.Canceled) {
		t.Fatal("standalone join", err)
	}
	verify(4, "")
}
