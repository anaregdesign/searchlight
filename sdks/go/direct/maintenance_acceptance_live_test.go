//go:build live

package direct

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	sdk "github.com/anaregdesign/searchlight/sdks/go"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
	"github.com/prometheus/client_golang/prometheus"
)

func acceptanceClient(t *testing.T) *hitch.Client {
	t.Helper()
	ca, err := os.ReadFile("/coordinator/ca.pem")
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid fixture CA")
	}
	cert, err := tls.LoadX509KeyPair("/coordinator/cert.pem", "/coordinator/key.pem")
	if err != nil {
		t.Fatal(err)
	}
	cfg := hitch.DirectConfig{Credentials: hitch.Credentials{Certificate: cert, RootCAs: roots}}
	for i := uint64(1); i <= 3; i++ {
		cfg.SeedStores = append(cfg.SeedStores, hitch.SeedStore{StoreID: i, Origin: fmt.Sprintf("https://store-%d:8443", i)})
	}
	client, err := hitch.NewDirectClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestLiveMaintenanceRelease(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	client := acceptanceClient(t)
	regs := make([]Index, 10)
	positions := make([]hitch.AssignmentPosition, len(regs))
	for i := range regs {
		ns := fmt.Sprintf("idle%d", i)
		regs[i] = Index{Namespace: ns, Name: "release", Fields: []string{"body"}, MaintenanceEvents: true,
			Writers: []string{"spiffe://searchlight.test/writer"}, Readers: []string{"spiffe://searchlight.test/writer"}}
		positions[i] = hitch.AssignmentPosition{Keyspace: index.Keyspace(ns), Subscription: hitch.Subscription{
			TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup, Consumer: "release-worker",
		}}
	}
	must(Initialize(ctx, client, regs))
	service, err := Open(ctx, Config{Hitch: client, CursorKey: make([]byte, 32), Indexes: regs})
	must(err)
	defer service.Close()
	writer, err := service.NewClient("spiffe://searchlight.test/writer")
	must(err)
	for _, reg := range regs {
		info, err := writer.DescribeIndex(ctx, reg.Namespace, reg.Name)
		must(err)
		for i := range 8 {
			_, err = writer.Write(ctx, &sdk.WriteRequest{Namespace: reg.Namespace, Index: reg.Name, Epoch: info.Epoch,
				Changes: []*sdk.Change{sdk.Put(fmt.Sprintf("document-%d", i), 1, &sdk.Field{Name: "body", Text: "event"})}})
			must(err)
		}
	}
	worker, err := OpenMaintenance(ctx, client, regs, nil, "release-worker")
	must(err)
	limits := workerpool.DefaultLimits()
	limits.Workers = 1
	pool, err := workerpool.New(limits)
	must(err)
	must(worker.RegisterWorkers(pool, func(err error) { t.Logf("maintenance retry: %v", err) }))
	joined := make(chan error, 1)
	go func() { joined <- pool.Run(ctx) }()
	defer func() { pool.Quiesce(); <-pool.Done() }()
	inspect := func() []hitch.AssignmentResult {
		t.Helper()
		states, err := client.InspectMany(ctx, positions)
		must(err)
		for i, result := range states {
			if !result.Confirmed || result.Err != nil {
				t.Fatalf("%s: inspect unconfirmed: %v", positions[i].Keyspace, result.Err)
			}
		}
		return states
	}
	waitACK := func(i int, end uint64) {
		t.Helper()
		space, err := client.Keyspace(positions[i].Keyspace)
		must(err)
		for {
			s, err := space.Inspect(ctx, positions[i].Subscription)
			must(err)
			if s.Owner == "release-worker" && s.NextOffset == end && s.EndOffset == end {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: native ACK %d not confirmed: %v", positions[i].Keyspace, end, ctx.Err())
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	for i, reg := range regs {
		waitACK(i, 8)
		info, err := writer.DescribeIndex(ctx, reg.Namespace, reg.Name)
		must(err)
		_, err = writer.Write(ctx, &sdk.WriteRequest{Namespace: reg.Namespace, Index: reg.Name, Epoch: info.Epoch,
			Changes: []*sdk.Change{sdk.Put("after-start", 1, &sdk.Field{Name: "body", Text: "event"})}})
		must(err)
		waitACK(i, 9)
	}
	before := inspect()
	pool.Drain()
	must(<-joined)
	cleanup, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	releaseErr := worker.ReleaseAssignments(cleanup)
	for i, result := range inspect() {
		s := result.State
		if s.Owner != "" || s.Epoch != before[i].State.Epoch+1 || s.NextOffset != 9 || s.EndOffset != 9 {
			t.Errorf("%s: after joined release owner=%q epoch=%d (was %d) offsets=%d/%d",
				positions[i].Keyspace, s.Owner, s.Epoch, before[i].State.Epoch, s.NextOffset, s.EndOffset)
		}
	}
	must(releaseErr)
	if !t.Failed() {
		t.Log("ten Namespaces reached native ACK and released ownership after pool join")
	}
}

func TestLiveMaintenancePolicy(t *testing.T) {
	hc := acceptanceClient(t)
	registration := func(ns string, events bool) []Index {
		return []Index{{Namespace: ns, Name: "books", Fields: []string{"body"}, MaintenanceEvents: events,
			Writers: []string{"spiffe://searchlight.test/writer"}, Readers: []string{"spiffe://searchlight.test/reader"}}}
	}
	for _, ns := range []string{"missingtopic", "wrongtopic"} {
		t.Run(ns, func(t *testing.T) {
			plain := registration(ns, false)
			if err := Initialize(t.Context(), hc, plain); err != nil {
				t.Fatal(err)
			}
			plainWriter, err := Open(t.Context(), Config{Hitch: hc, Indexes: plain, CursorKey: make([]byte, 32)})
			if err != nil {
				t.Fatal(err)
			}
			defer plainWriter.Close()
			plainWorker, err := OpenMaintenance(t.Context(), hc, plain, nil, "polling-policy")
			if err != nil || len(plainWorker.feeds) != 0 {
				t.Fatal("polling required replay or registered a Receiver", err)
			}
			regs := registration(ns, true)
			if err := Initialize(t.Context(), hc, regs); err == nil {
				t.Fatal("initializer accepted invalid Topic")
			}
			if rt, err := Open(t.Context(), Config{Hitch: hc, Indexes: regs, CursorKey: make([]byte, 32)}); err == nil {
				rt.Close()
				t.Fatal("writer accepted invalid Topic")
			}
			if _, err := OpenMaintenance(t.Context(), hc, regs, nil, "policy"); err == nil {
				t.Fatal("worker accepted invalid Topic")
			}
			t.Log("maintenance_events=true rejected by initializer, writer and worker; polling initialization succeeds without replay validation")
		})
	}
	if _, err := OpenMaintenance(t.Context(), hc, registration("notgranted", false), nil, "policy"); !errors.Is(err, hitch.ErrPermissionDenied) {
		t.Fatal("Keyspace grant not independently enforced", err)
	}
	for _, ns := range []string{"policyok", "deniedpub"} {
		t.Run(ns, func(t *testing.T) {
			regs := registration(ns, true)
			if err := Initialize(t.Context(), hc, regs); err != nil {
				t.Fatal(err)
			}
			rt, err := Open(t.Context(), Config{Hitch: hc, Indexes: regs, CursorKey: make([]byte, 32)})
			if err != nil {
				t.Fatal(err)
			}
			defer rt.Close()
			worker, err := OpenMaintenance(t.Context(), hc, regs, nil, "policy")
			if err != nil || len(worker.feeds) != 1 {
				t.Fatal("same enabled registration not opened", err)
			}
			client, err := rt.NewClient("spiffe://searchlight.test/writer")
			if err != nil {
				t.Fatal(err)
			}
			meta, err := client.DescribeIndex(t.Context(), ns, "books")
			if err != nil {
				t.Fatal(err)
			}
			request := &sdk.WriteRequest{Namespace: ns, Index: "books", Epoch: meta.Epoch,
				Changes: []*sdk.Change{sdk.Put("policy", 1, &sdk.Field{Name: "body", Text: "notification"})}}
			reader, err := rt.NewClient("spiffe://searchlight.test/reader")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = reader.Write(t.Context(), request); connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatal("application grant not enforced independently", err)
			}
			_, err = client.Write(t.Context(), request)
			get := &sdk.GetRequest{Namespace: ns, Index: "books", Epoch: meta.Epoch, Id: "policy"}
			space, spaceErr := hc.Keyspace("searchlight." + ns)
			if spaceErr != nil {
				t.Fatal(spaceErr)
			}
			state, inspectErr := space.Inspect(t.Context(), hitch.Subscription{TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup})
			if inspectErr != nil {
				t.Fatal(inspectErr)
			}
			if ns == "deniedpub" {
				if err == nil || state.EndOffset != 0 {
					t.Fatal("denied publication downgraded or published", err, state.EndOffset)
				}
				if _, err := client.Get(t.Context(), get); connect.CodeOf(err) != connect.CodeNotFound {
					t.Fatal("denied publication committed document", err)
				}
				t.Logf("publisher grant rejected Write; document absent; Topic end=%d; no notification-free fallback", state.EndOffset)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := client.Get(t.Context(), get); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				topic, err := space.TopicMetadata(ctx, store.MaintenanceTopic)
				if err != nil {
					t.Fatal(err)
				}
				sub := hitch.Subscription{TopicID: store.MaintenanceTopic, Group: store.MaintenanceGroup, Consumer: "policy-observer",
					RoutingRevision: topic.Revision, ClusterIncarnation: topic.Incarnation}
				stream, err := space.Subscribe(ctx, sub, nil, 8, 128<<10)
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				for {
					frame, err := stream.Receive()
					if err != nil {
						t.Fatal(err)
					}
					if len(frame.Events) == 0 {
						continue
					}
					batch, names, err := worker.feeds[ns].prepare(ctx, frame, func(ctx context.Context, token []byte) error {
						_, err := space.Ack(ctx, sub, token)
						return err
					}, func() {})
					if err != nil || len(names) != 1 || names[0] != ns+".books" {
						t.Fatal("enabled writer omitted valid notification", names, err)
					}
					if err := worker.Once(ctx); err != nil {
						t.Fatal(err)
					}
					if err := batch.finish(true); err != nil {
						t.Fatal(err)
					}
					t.Logf("same maintenance_events=true registration used for initialization/writer/worker; validated_events=%d native_ACK=1", len(frame.Events))
					break
				}
			}
		})
	}
}

func TestLiveMaintenanceMissedEvent(t *testing.T) {
	hc := acceptanceClient(t)
	regs := []Index{{Namespace: "missedevent", Name: "books", Fields: []string{"body"}, MaintenanceEvents: true}}
	if err := Initialize(t.Context(), hc, regs); err != nil {
		t.Fatal(err)
	}
	writer, err := openIndex(t.Context(), hc, regs[0], false)
	if err != nil {
		t.Fatal(err)
	}
	m, err := OpenMaintenance(t.Context(), hc, regs, nil, "missed")
	if err != nil {
		t.Fatal(err)
	}
	realBackend := m.bindings["missedevent.books"].Backend
	type operation struct {
		run  func(context.Context) error
		done chan error
	}
	operations := make(chan operation)
	replies := make(chan error)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		for op := range operations {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			op.done <- op.run(ctx)
			cancel()
		}
	}()
	defer func() { close(operations); <-joined }()
	var calls atomic.Int32
	binding := m.bindings["missedevent.books"]
	binding.Backend = maintenanceFunction{Backend: realBackend, run: func(context.Context) error {
		operations <- operation{realBackend.Maintain, replies}
		err := <-replies
		calls.Add(1)
		return err
	}}
	m.bindings["missedevent.books"] = binding
	// Deliberately discard every notification, not the durable index heads.
	m.listen = func(ctx context.Context, _ *dispatcher) error { <-ctx.Done(); return ctx.Err() }
	synctest.Test(t, func(t *testing.T) {
		p := startPool(t, m)
		time.Sleep(time.Second)
		operations <- operation{func(ctx context.Context) error {
			for version := uint64(1); version <= 8; version++ {
				if err := writer.Write(ctx, []index.Document{{ID: "remote", Version: version, Fields: map[string]string{"body": fmt.Sprint(version)}}}); err != nil {
					return err
				}
			}
			return nil
		}, replies}
		if err := <-replies; err != nil {
			t.Fatal(err)
		}
		time.Sleep(29*time.Second - time.Nanosecond)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("unexpected notification or early reconciliation")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		runs := realBackend.(*store.Store).Stats()["runs"]
		if calls.Load() != 2 || runs == 0 || runs >= 8 {
			t.Fatal("missed notifications prevented compaction", calls.Load(), runs)
		}
		p.Quiesce()
		<-p.Done()
		t.Logf("remote_writes=8 delivered_notifications=0 startup_passes=1 reconciliation_at=30s passes=2 remaining_runs=%d", runs)
	})
}

type maintenanceFunction struct {
	index.Backend
	run func(context.Context) error
}

func (b maintenanceFunction) Maintain(ctx context.Context) error { return b.run(ctx) }

type maintenanceCall struct {
	backend index.Backend
	done    chan error
}

type instantaneousMaintenance struct {
	index.Backend
	requests chan<- maintenanceCall
	replies  chan error
	calls    atomic.Int32
}

func (b *instantaneousMaintenance) Maintain(context.Context) error {
	b.requests <- maintenanceCall{b.Backend, b.replies}
	err := <-b.replies
	b.calls.Add(1)
	return err
}

// Keep real Hitch I/O and its clocks outside the synctest bubble. Each real
// Maintain completes before the Step returns, at zero scheduler-clock cost.
// This measures logical reads, not transport traffic or real process latency.
func TestLiveMaintenanceIdleCounts(t *testing.T) {
	hc := acceptanceClient(t)
	regs := make([]Index, 10)
	for i := range regs {
		regs[i] = Index{Namespace: fmt.Sprintf("idle%d", i), Name: "books", Fields: []string{"body"}, MaintenanceEvents: true}
	}
	if err := Initialize(t.Context(), hc, regs); err != nil {
		t.Fatal(err)
	}
	for _, events := range []bool{false, true} {
		for _, namespaces := range []int{1, 10} {
			for _, processes := range []int{1, 2} {
				t.Run(fmt.Sprintf("events=%t/namespaces=%d/processes=%d", events, namespaces, processes), func(t *testing.T) {
					reg := prometheus.NewRegistry()
					selected := append([]Index(nil), regs[:namespaces]...)
					for i := range selected {
						selected[i].MaintenanceEvents = events
					}
					var runtimes []*Maintenance
					var probes []*instantaneousMaintenance
					requests := make(chan maintenanceCall)
					joined := make(chan struct{})
					go func() {
						defer close(joined)
						for call := range requests {
							ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
							call.done <- call.backend.Maintain(ctx)
							cancel()
						}
					}()
					defer func() { close(requests); <-joined }()
					for process := range processes {
						m, err := OpenMaintenance(t.Context(), acceptanceClient(t), selected, nil, fmt.Sprintf("idle-%d", process))
						if err != nil {
							t.Fatal(err)
						}
						for name, binding := range m.bindings {
							binding.Backend.(*store.Store).RegisterMetrics(prometheus.WrapRegistererWith(
								prometheus.Labels{"target": name, "process": fmt.Sprint(process)}, reg))
							probe := &instantaneousMaintenance{Backend: binding.Backend, requests: requests, replies: make(chan error)}
							binding.Backend = probe
							m.bindings[name] = binding
							probes = append(probes, probe)
						}
						// Assignment/transport traffic is a separate live test.
						m.listen = func(ctx context.Context, _ *dispatcher) error { <-ctx.Done(); return ctx.Err() }
						runtimes = append(runtimes, m)
					}
					synctest.Test(t, func(t *testing.T) {
						var pools []*workerpool.Pool
						var results []<-chan error
						for _, m := range runtimes {
							p, err := workerpool.New(workerpool.Limits{Workers: 1, Receivers: 1, Streams: 1, Controls: 1, Queue: 1, Registrations: 11, Bytes: 24 << 20})
							if err != nil {
								t.Fatal(err)
							}
							if err = m.RegisterWorkers(p, func(err error) { t.Error(err) }); err != nil {
								t.Fatal(err)
							}
							pools = append(pools, p)
						}
						time.Sleep(30 * time.Second)
						synctest.Wait()
						for _, probe := range probes {
							if probe.calls.Load() != 0 {
								t.Fatal("autonomous work before pool start")
							}
						}
						start := time.Now()
						for _, p := range pools {
							done := make(chan error, 1)
							results = append(results, done)
							go func() { done <- p.Run(t.Context()) }()
						}
						synctest.Wait()
						time.Sleep(30*time.Second + time.Millisecond)
						synctest.Wait()
						want := int32(31)
						if events {
							want = 2
						}
						for _, probe := range probes {
							if probe.calls.Load() != want {
								t.Fatal("passes per target", probe.calls.Load(), want)
							}
						}
						counts := map[string]uint64{}
						families, err := reg.Gather()
						if err != nil {
							t.Fatal(err)
						}
						for _, family := range families {
							if family.GetName() != "searchlight_hitch_request_duration_seconds" {
								continue
							}
							for _, metric := range family.Metric {
								if metric.GetHistogram().GetSampleCount() != uint64(want) {
									t.Fatal("SDK calls per target and operation", metric)
								}
								for _, label := range metric.Label {
									if label.GetName() == "operation" {
										counts[label.GetValue()] += metric.GetHistogram().GetSampleCount()
									}
								}
							}
						}
						total := uint64(want) * uint64(namespaces*processes)
						if len(counts) != 2 || counts["batch_get"] != total || counts["scan"] != total || time.Since(start) != 30*time.Second+time.Millisecond {
							t.Fatal("actual maintenance SDK calls", counts, total, time.Since(start))
						}
						for _, p := range pools {
							used := workerpool.Cost{}
							if events {
								used = workerpool.Cost{Receivers: 1, Bytes: receiverBytes}
							}
							if p.Stats().Used != used {
								t.Fatal("idle Worker or reservation held", p.Stats())
							}
							p.Quiesce()
							<-p.Done()
							if p.Stats().Used != (workerpool.Cost{}) {
								t.Fatal("reservations leaked")
							}
						}
						for _, done := range results {
							if err := <-done; err != nil {
								t.Fatal(err)
							}
						}
						time.Sleep(time.Minute)
						synctest.Wait()
						for _, probe := range probes {
							if probe.calls.Load() != want {
								t.Fatal("autonomous work after join")
							}
						}
						t.Logf("events=%t namespaces=%d process_runtimes=%d clock=30.001s passes_per_target=%d batch_get=%d scan=%d before_start=0 after_join=0 assignment=excluded probes=0 transport=excluded bytes_per_pool=25165824 workers_per_pool=1",
							events, namespaces, processes, want, counts["batch_get"], counts["scan"])
					})
				})
			}
		}
	}
}
