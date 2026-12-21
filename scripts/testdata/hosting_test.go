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
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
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
		"SEARCHLIGHT_INDEXES":                 `[{"name":"test","keyspace":"main","fields":["body"]}]`,
	}
	cfg, err := hosting.Load(func(name string) (string, bool) { v, ok := env[name]; return v, ok })
	if err != nil || cfg.ClientCAFile() != "clients.pem" || len(cfg.Keyspaces()) != 1 || cfg.Keyspaces()[0] != "main" || len(cfg.MetricsReaders) != 1 || cfg.MetricsReaders[0] != "spiffe://test/metrics" {
		t.Fatalf("invalid settings: %v", err)
	}
}

// scripts/check-hitch.sh runs this binary on the private fixture network.
// Only this disposable consumer mounts both application and storage credentials.
func TestHostedServer(t *testing.T) {
	if os.Getenv("SEARCHLIGHT_TEST_HOSTING") != "1" {
		t.Skip("run scripts/check-hitch.sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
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
	meta, err := standalone.DescribeIndex(ctx, name)
	must(err)
	hmeta, err := hosted.DescribeIndex(ctx, name)
	must(err)
	if !proto.Equal(meta, hmeta) {
		t.Fatal("metadata mismatch")
	}
	epoch := meta.Epoch
	write := func(c *sdk.Client, id string) error {
		_, err := c.Write(ctx, &sdk.WriteRequest{Index: name, Epoch: epoch, Changes: []*sdk.Change{
			sdk.Put(id, 1, &sdk.Field{Name: "body", Text: "hostingexample"}),
		}})
		return err
	}
	code(write(client(endpoint, "sibling-writer"), "host-denied"), connect.CodeUnauthenticated)
	for _, addr := range []string{endpoint, server} {
		code(write(client(addr, "reader"), "host-denied"), connect.CodePermissionDenied)
	}
	_, err = standalone.Get(ctx, &sdk.GetRequest{Index: name, Epoch: epoch, Id: "host-denied"})
	code(err, connect.CodeNotFound)
	must(write(hosted, "host-a"))
	must(write(standalone, "host-b"))
	req := &sdk.GetRequest{Index: name, Epoch: epoch, Id: "host-a"}
	a, err := hosted.Get(ctx, req)
	must(err)
	b, err := standalone.Get(ctx, req)
	must(err)
	if !proto.Equal(a, b) {
		t.Fatal("Get mismatch")
	}
	analyze := &sdk.AnalyzeRequest{Index: name, Epoch: epoch, Text: "hostingexample"}
	ha, err := hosted.Analyze(ctx, analyze)
	must(err)
	sa, err := standalone.Analyze(ctx, analyze)
	must(err)
	if !proto.Equal(ha, sa) {
		t.Fatal("Analyze mismatch")
	}
	size := uint32(1)
	q := &sdk.SearchRequest{Index: name, Epoch: epoch, Text: analyze.Text, PageSize: &size}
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
}
