// This file also runs in a fresh module outside this repository. Keep imports public.
package consumer_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/anaregdesign/camp/workerpool"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go"
	"github.com/anaregdesign/searchlight/server/hosting"
	"google.golang.org/protobuf/proto"
)

// Compiles the actual consumer against staged or published modules before
// testing that listener settings are not required by the public API.
func TestServingModule(t *testing.T) {
	env := map[string]string{
		"SEARCHLIGHT_HITCH_MODE":              "gateway",
		"SEARCHLIGHT_HITCH_ENDPOINT":          "https://gateway:8443",
		"SEARCHLIGHT_HITCH_CA_FILE":           "hitch.pem",
		"SEARCHLIGHT_HITCH_CERT_FILE":         "client.pem",
		"SEARCHLIGHT_HITCH_KEY_FILE":          "key.pem",
		"SEARCHLIGHT_TLS_CLIENT_CA_FILE":      "clients.pem",
		"SEARCHLIGHT_TLS_METRICS_CLIENT_URIS": `["spiffe://test/metrics"]`,
		"SEARCHLIGHT_CURSOR_KEY_FILE":         "cursor-key",
		"SEARCHLIGHT_INDEXES":                 `[{"name":"test","namespace":"main","fields":["body"]}]`,
	}
	lookup := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	maintenance, err := hosting.LoadMaintenance(lookup)
	if err != nil || !slices.Equal(maintenance.Keyspaces(), []string{"searchlight.main"}) {
		t.Fatal("worker settings", err)
	}
	cfg, err := hosting.Load(lookup)
	if err != nil || cfg.ClientCAFile() != "clients.pem" || len(cfg.Keyspaces()) != 1 || cfg.Keyspaces()[0] != "searchlight.main" || len(cfg.MetricsReaders) != 1 || cfg.MetricsReaders[0] != "spiffe://test/metrics" {
		t.Fatalf("invalid settings: %v", err)
	}
}

// scripts/check-hitch.sh runs this binary on the private fixture network.
// Only this disposable consumer mounts both application and storage credentials.
func TestHostedServer(t *testing.T) {
	if os.Getenv("SEARCHLIGHT_TEST_HOSTING") != "1" {
		t.Skip("run scripts/check-hitch.sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	code := func(err error, want connect.Code) {
		t.Helper()
		if err == nil || connect.CodeOf(err) != want {
			t.Fatalf("got %v want %s", err, want)
		}
	}
	roots := func(roles ...string) *x509.CertPool {
		pool := x509.NewCertPool()
		for _, role := range roles {
			raw, err := os.ReadFile("/" + role + "/ca.pem")
			must(err)
			if !pool.AppendCertsFromPEM(raw) {
				t.Fatalf("missing root for %s", role)
			}
		}
		return pool
	}
	pair := func(role string) tls.Certificate {
		dir := "/" + role
		cert, err := tls.LoadX509KeyPair(dir+"/cert.pem", dir+"/key.pem")
		must(err)
		return cert
	}
	workerConfig, err := hosting.LoadMaintenance(os.LookupEnv)
	must(err)
	if !slices.Equal(workerConfig.Keyspaces(), []string{"searchlight.main", "searchlight.preview"}) {
		t.Fatal("maintenance registration")
	}
	worker, err := hosting.OpenMaintenance(ctx, workerConfig)
	must(err)
	t.Cleanup(func() { must(worker.Close()) })
	done := make(chan error, 1)
	pool, err := workerpool.New(workerpool.DefaultLimits())
	must(err)
	t.Cleanup(func() {
		pool.Drain()
		<-pool.Done()
	})
	must(worker.RegisterWorkers(pool))
	go func() { done <- pool.Run(ctx) }()
	<-pool.Started()
	if !pool.Ready() {
		t.Fatal("shared pool did not start")
	}
	observer := observeMaintenance(t, must)
	cfg, err := hosting.Load(os.LookupEnv)
	must(err)
	if cfg.ClientCAFile() != "/tls/ca.pem" || len(cfg.Keyspaces()) != 2 {
		t.Fatal("missing product inputs")
	}
	open := func() (*hosting.Runtime, string) {
		rt, err := hosting.Open(ctx, cfg)
		must(err)
		t.Cleanup(func() { must(rt.Close()) })
		if !rt.Ready(ctx) {
			t.Fatal("runtime not ready")
		}
		mux := http.NewServeMux()
		path, handler := rt.Handler()
		if path != "/searchlight.v1.SearchlightService/" {
			t.Fatal(path)
		}
		mux.Handle(path, handler)
		mux.Handle("/searchlight/metrics", http.StripPrefix("/searchlight", rt.Metrics()))
		srv := httptest.NewUnstartedServer(mux)
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{pair("tls")}, MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots("tls", "sibling-writer")}
		srv.StartTLS()
		t.Cleanup(srv.Close)
		return rt, srv.URL
	}
	client := func(endpoint, role string) *sdk.Client {
		c, err := sdk.Open(endpoint, "/tls/ca.pem", "/"+role+"/cert.pem", "/"+role+"/key.pem")
		must(err)
		t.Cleanup(c.CloseIdleConnections)
		return c
	}
	get := func(endpoint, path, role string, want int) string {
		t.Helper()
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots("tls"), Certificates: []tls.Certificate{pair(role)}, MinVersion: tls.VersionTLS13}}
		defer tr.CloseIdleConnections()
		hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
		res, err := hc.Get(endpoint + path)
		must(err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		must(err)
		if res.StatusCode != want || want != 200 && strings.Contains(string(data), "searchlight_") {
			t.Fatalf("%s %s: HTTP %d, wanted %d", path, role, res.StatusCode, want)
		}
		return string(data)
	}
	const server = "https://server:8080"
	const name = "secondary"
	rt, endpoint := open()
	hosted := client(endpoint, "writer")
	standalone := client(server, "writer")
	reader := client(endpoint, "reader")
	meta, err := standalone.DescribeIndex(ctx, "main", name)
	must(err)
	hmeta, err := hosted.DescribeIndex(ctx, "main", name)
	must(err)
	if !proto.Equal(meta, hmeta) {
		t.Fatal("metadata mismatch")
	}
	epoch := meta.Epoch
	write := func(c *sdk.Client, id string) error {
		_, err := c.Write(ctx, &sdk.WriteRequest{Namespace: "main", Index: name, Epoch: epoch, Changes: []*sdk.Change{
			sdk.Put(id, 1, &sdk.Field{Name: "body", Text: "hostingexample"}),
		}})
		return err
	}
	code(write(client(endpoint, "sibling-writer"), "host-denied"), connect.CodeUnauthenticated)
	for _, addr := range []string{endpoint, server} {
		code(write(client(addr, "reader"), "host-denied"), connect.CodePermissionDenied)
	}
	_, err = standalone.Get(ctx, &sdk.GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: "host-denied"})
	code(err, connect.CodeNotFound)
	must(write(hosted, "host-a"))
	must(write(standalone, "host-b"))
	// Two indexes share one Group. A second Namespace uses the same
	// index name and its own Group. Reuse one document ID on all three.
	for _, ns := range []string{"main", "preview"} {
		other, err := hosted.DescribeIndex(ctx, ns, "articles")
		must(err)
		_, err = hosted.Write(ctx, &sdk.WriteRequest{Namespace: ns, Index: "articles", Epoch: other.Epoch, Changes: []*sdk.Change{
			// Tombstones leave the ranking corpus for TestIntegration unchanged.
			sdk.Delete("host-a", 1),
		}})
		must(err)
	}
	// A hosted writer and an independently connected worker share only
	// Hitch. Denied calls and the unmodified standalone writer emit nothing.
	observer("searchlight.main", 2)
	observer("searchlight.preview", 1)
	req := &sdk.GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: "host-a"}
	a, err := hosted.Get(ctx, req)
	must(err)
	b, err := standalone.Get(ctx, req)
	must(err)
	if !proto.Equal(a, b) {
		t.Fatal("Get mismatch")
	}
	analyze := &sdk.AnalyzeRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "hostingexample"}
	ha, err := hosted.Analyze(ctx, analyze)
	must(err)
	sa, err := standalone.Analyze(ctx, analyze)
	must(err)
	if !proto.Equal(ha, sa) {
		t.Fatal("Analyze mismatch")
	}
	size := uint32(1)
	q := &sdk.SearchRequest{Namespace: "main", Index: name, Epoch: epoch, Text: analyze.Text, PageSize: &size}
	_, err = reader.Search(ctx, q)
	must(err)
	_, err = client(endpoint, "metrics").Search(ctx, q)
	code(err, connect.CodePermissionDenied)
	first, err := hosted.Search(ctx, q)
	must(err)
	same, err := standalone.Search(ctx, q)
	must(err)
	if len(first.NextCursor) == 0 || !proto.Equal(first, same) {
		t.Fatal("first page mismatch")
	}
	q.Cursor = first.NextCursor
	_, err = reader.Search(ctx, q)
	code(err, connect.CodeInvalidArgument)
	next, err := standalone.Search(ctx, q)
	must(err)
	for _, p := range []string{"/metrics", "/readyz", "/livez"} {
		get(endpoint, p, "metrics", 404)
	}
	get(endpoint, "/searchlight/metrics", "sibling-metrics", 401)
	for _, addr := range []string{endpoint, server} {
		path := "/metrics"
		if addr == endpoint {
			path = "/searchlight/metrics"
		}
		get(addr, path, "reader", 403)
		body := get(addr, path, "metrics", 200)
		for _, sample := range []string{`searchlight_rpc_admission_capacity{pool="search"} 8`, `searchlight_rpc_admission_in_flight{pool="write"} 0`, `searchlight_rpc_requests_total{code="ok",method="Search"}`} {
			if !strings.Contains(body, sample) {
				t.Fatalf("missing sample %s on %s", sample, addr)
			}
		}
	}
	rt.Drain()
	if rt.Ready(ctx) {
		t.Fatal("draining runtime ready")
	}
	_, err = hosted.Get(ctx, req)
	code(err, connect.CodeUnavailable)
	must(rt.Close())
	must(rt.Close())
	_, fresh := open()
	page, err := client(fresh, "writer").Search(ctx, q)
	must(err)
	if len(page.Hits) != 1 || !proto.Equal(page, next) {
		t.Fatal("cursor failed across hosts or reopen")
	}
	pool.Drain()
	<-pool.Done()
	must(worker.ReleaseAssignments(ctx))
	must(worker.Close())
	must(worker.Close())
	if err := <-done; err != nil {
		t.Fatal("shutdown", err)
	}
	// Commit while no subscriber is running. A new worker must take the
	// lease, recompute from durable state and consume the missed notification.
	must(write(client(fresh, "writer"), "host-c"))
	replacement, err := hosting.OpenMaintenance(ctx, workerConfig)
	must(err)
	defer replacement.Close()
	must(replacement.Once(ctx))
	go func() { done <- replacement.RunWorkers(ctx) }()
	observer("searchlight.main", 3)
	must(replacement.Close())
	if err := <-done; err != context.Canceled {
		t.Fatal("replacement", err)
	}
}

// Observe the durable subscription through the public Hitch API, without
// inspecting worker internals or deriving success from polling alone.
func observeMaintenance(t *testing.T, must func(error)) func(string, uint64) {
	read := func(path string) []byte { t.Helper(); v, err := os.ReadFile(path); must(err); return v }
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(read("/hitch/ca.pem")) {
		t.Fatal("invalid root")
	}
	pair, err := tls.LoadX509KeyPair("/hitch/cert.pem", "/hitch/key.pem")
	must(err)
	credentials := hitch.Credentials{Certificate: pair, RootCAs: pool}
	var hc *hitch.Client
	switch os.Getenv("SEARCHLIGHT_HITCH_MODE") {
	case "direct":
		c := hitch.DirectConfig{Credentials: credentials}
		for entry := range strings.SplitSeq(os.Getenv("SEARCHLIGHT_HITCH_SEEDS"), ",") {
			id, origin, ok := strings.Cut(entry, "=")
			if !ok {
				t.Fatal("expected explicit seed IDs")
			}
			n, e := strconv.ParseUint(id, 10, 64)
			must(e)
			c.SeedStores = append(c.SeedStores, hitch.SeedStore{StoreID: n, Origin: origin})
		}
		hc, err = hitch.NewDirectClient(c)
	case "gateway":
		hc, err = hitch.NewGatewayClient(hitch.GatewayConfig{Credentials: credentials, Endpoint: os.Getenv("SEARCHLIGHT_HITCH_ENDPOINT")})
	default:
		t.Fatal("missing Hitch route")
	}
	must(err)

	t.Cleanup(hc.Close)
	return func(name string, want uint64) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
		defer cancel()
		space, err := hc.Keyspace(name)
		must(err)
		for {
			state, err := space.Inspect(ctx, hitch.Subscription{TopicID: "searchlight-maintenance", Group: "searchlight-maintain"})
			must(err)
			if state.NextOffset == want && state.EndOffset == want {
				return
			}
			if state.NextOffset > want || state.EndOffset > want || ctx.Err() != nil {
				t.Fatalf("%s acknowledged %d end %d want %d", name, state.NextOffset, state.EndOffset, want)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}
