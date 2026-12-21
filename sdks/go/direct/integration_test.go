package direct_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
	"google.golang.org/protobuf/proto"
)

// The test runs inside the private fixture network. Only this process has
// both the scoped Hitch credentials and the application writer certificate.
func TestDirectRemote(t *testing.T) {
	if os.Getenv("SEARCHLIGHT_TEST_PARITY") != "1" {
		t.Skip("run scripts/check-hitch.sh")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	want := func(err error, code connect.Code) {
		t.Helper()
		if err == nil || connect.CodeOf(err) != code {
			t.Fatalf("want %v, got %v", code, err)
		}
	}
	read := func(path string) []byte { t.Helper(); v, err := os.ReadFile(path); check(err); return v }
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(read("/hitch/ca.pem")) {
		t.Fatal("invalid root")
	}
	pair, err := tls.LoadX509KeyPair("/hitch/cert.pem", "/hitch/key.pem")
	check(err)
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
			check(e)
			c.SeedStores = append(c.SeedStores, hitch.SeedStore{StoreID: n, Origin: origin})
		}
		hc, err = hitch.NewDirectClient(c)
	case "gateway":
		hc, err = hitch.NewGatewayClient(hitch.GatewayConfig{Credentials: credentials, Endpoint: os.Getenv("SEARCHLIGHT_HITCH_ENDPOINT")})
	default:
		t.Fatal("missing Hitch route")
	}
	check(err)
	defer hc.Close()
	cfg := direct.Config{Hitch: hc, CursorKey: read("/cursor-key")}
	check(json.Unmarshal([]byte(os.Getenv("SEARCHLIGHT_INDEXES")), &cfg.Indexes))
	rt, err := direct.Open(ctx, cfg)
	check(err)
	defer rt.Close()
	const name = "secondary"
	const prefix = "spiffe://searchlight-fixture/"
	local, err := rt.NewClient(prefix + "writer")
	check(err)
	defer local.CloseIdleConnections()
	reader, err := rt.NewClient(prefix + "reader")
	check(err)
	remote, err := sdk.Open("https://server:8080", "/writer/ca.pem", "/writer/cert.pem", "/writer/key.pem")
	check(err)
	defer remote.CloseIdleConnections()
	meta, err := local.DescribeIndex(ctx, "main", name)
	check(err)
	other, err := remote.DescribeIndex(ctx, "main", name)
	check(err)
	if !proto.Equal(meta, other) {
		t.Fatal("index descriptions differ")
	}
	// Mutating configuration and returned slices must not change grants or metadata.
	cfg.Indexes[1].Writers[0] = prefix + "reader"
	cfg.CursorKey[0] ^= 1
	meta.Epoch[0] ^= 1
	meta.Fields[0] = "changed"
	epoch := other.Epoch
	const text = "東京駅 shared"
	change := func(id string) *sdk.Change { return sdk.Put("route-"+id, 1, &sdk.Field{Name: "body", Text: text}) }
	write := func(c *sdk.Client, d *sdk.Change) error {
		_, e := c.Write(ctx, &sdk.WriteRequest{Namespace: "main", Index: name, Epoch: epoch, Changes: []*sdk.Change{d}})
		return e
	}
	want(write(reader, change("1")), connect.CodePermissionDenied)
	checkRouteParity(t, func(id, route, op string) error {
		c := local
		if route == "remote" {
			c = remote
		}
		d := change(id)
		switch op {
		case "invalid":
			d.Version = 0
			return write(c, d)
		case "write":
			return write(c, d)
		default:
			got, e := c.Get(ctx, &sdk.GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: d.Id})
			if e == nil && !proto.Equal(got.Document, d) {
				t.Fatalf("unexpected document %v", got.Document)
			}
			return e
		}
	})
	a := &sdk.AnalyzeRequest{Namespace: "main", Index: name, Epoch: epoch, Text: text}
	left, e := local.Analyze(ctx, a)
	check(e)
	right, e := remote.Analyze(ctx, a)
	check(e)
	if !proto.Equal(left, right) {
		t.Fatal("analysis drift")
	}
	one := uint32(1)
	q := &sdk.SearchRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "shared", PageSize: &one, ReturnFields: []string{"body"}}
	first, e := local.Search(ctx, q)
	check(e)
	same, e := remote.Search(ctx, q)
	check(e)
	if len(first.NextCursor) == 0 || len(first.Hits) != 1 || !proto.Equal(first, same) {
		t.Fatalf("first page differs: %v / %v", first, same)
	}
	q.Cursor = first.NextCursor
	_, e = reader.Search(ctx, q)
	want(e, connect.CodeInvalidArgument)
	next, e := remote.Search(ctx, q)
	check(e)
	again, e := local.Search(ctx, q)
	check(e)
	if len(next.Hits) != 1 || next.Hits[0].Id == first.Hits[0].Id || !proto.Equal(next, again) {
		t.Fatalf("continuation differs: %v / %v", next, again)
	}
	check(rt.Close())
	_, e = local.Get(ctx, &sdk.GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: "route-1"})
	want(e, connect.CodeUnavailable)
	if _, e = rt.NewClient(prefix + "reader"); e == nil {
		t.Fatal("reopened drained runtime")
	}
	// The caller still owns the Hitch connection. Reopen with original grants.
	cfg.Indexes[1].Writers[0] = prefix + "writer"
	cfg.CursorKey[0] ^= 1
	fresh, e := direct.Open(ctx, cfg)
	check(e)
	defer fresh.Close()
	local, e = fresh.NewClient(prefix + "writer")
	check(e)
	again, e = local.Search(ctx, q)
	check(e)
	if !proto.Equal(again, next) {
		t.Fatalf("lost cursor after restart: %v", again)
	}
}
