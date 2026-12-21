package api

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

type lostResponse struct {
	index.Backend
	submissions int
}

func (l *lostResponse) Config() index.Config {
	return index.Config{Name: "articles", Fields: []string{"body"}, Epoch: make([]byte, 16)}
}
func (l *lostResponse) Write(context.Context, []index.Document) error {
	l.submissions++
	return errors.Join(index.ErrUnknown, context.DeadlineExceeded)
}

func TestDirectRejectionAndUnknownOutcome(t *testing.T) {
	b := new(lostResponse)
	const uri = "spiffe://test/writer"
	h := New(map[string]Binding{"main.articles": {Backend: b, Writers: []string{uri}}}, [32]byte{}, nil, Defaults())
	client := func(id string) *sdk.Client {
		t.Helper()
		c, err := sdk.NewClientWithBackend(h.Local(id))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	writer := client(uri)
	makeRequest := func(text string) *sdk.WriteRequest {
		return &sdk.WriteRequest{Namespace: "main", Index: "articles", Epoch: make([]byte, 16), Changes: []*sdk.Change{sdk.Put("a", 1, &sdk.Field{Name: "body", Text: text})}}
	}
	denied := client("spiffe://test/reader")
	ctx := context.WithValue(t.Context(), identityKey{}, uri)
	if _, err := denied.Write(ctx, makeRequest("test")); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatal(err)
	}
	wrong := makeRequest("test")
	wrong.Epoch[0]++
	if _, err := writer.Write(ctx, wrong); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal(err)
	}
	if _, err := writer.Write(ctx, makeRequest(strings.Repeat("x", 4<<20))); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := writer.Write(canceled, makeRequest("test")); connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatal(err)
	}
	if b.submissions != 0 {
		t.Fatal("rejected write reached the backend")
	}
	_, err := writer.Write(ctx, makeRequest("test"))
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable || len(ce.Details()) != 1 {
		t.Fatal(err)
	}
	if _, ok := mustDetail(t, ce).(*pb.CommitOutcomeUnknown); !ok {
		t.Fatal("unknown result lost")
	}
	if b.submissions != 1 || h.reserved.Load() != 0 {
		t.Fatalf("submissions=%d reserved=%d", b.submissions, h.reserved.Load())
	}
}
func mustDetail(t *testing.T, err *connect.Error) any {
	t.Helper()
	d, e := err.Details()[0].Value()
	if e != nil {
		t.Fatal(e)
	}
	return d
}

func TestDirectAndRPCShareAdmission(t *testing.T) {
	started := make(chan struct{})
	b := &probeBackend{search: func(ctx context.Context) error { close(started); <-ctx.Done(); return ctx.Err() }}
	limits := Defaults()
	limits.Search = 1
	h := newProbeHandler(b, limits)
	path, handler := h.RPC()
	if path != "/searchlight.v1.SearchlightService/" {
		t.Fatal(path)
	}
	for _, other := range []string{"/metrics", "/readyz", "/livez"} {
		if code := sendRequest(handler, t.Context(), other, "metrics", nil).Code; code != http.StatusNotFound {
			t.Fatalf("%s leaked through mount: %d", other, code)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.Local("spiffe://test/reader").Search(ctx, connect.NewRequest(&pb.SearchRequest{Namespace: "main", Index: "articles", Epoch: make([]byte, 16), Text: "test"}))
		done <- err
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(5 * time.Second):
		t.Fatal("Direct call did not start")
	}
	if w := sendRequest(handler, t.Context(), rpc.SearchlightServiceSearchProcedure, "reader", searchBody(t)); w.Code != 429 {
		t.Fatalf("concurrent RPC: %d", w.Code)
	}
	requireSamples(t, h,
		`searchlight_rpc_admission_in_flight{pool="search"} 1`,
		`searchlight_rpc_admission_rejections_total{pool="search",reason="overloaded"} 1`,
		`searchlight_rpc_duration_seconds_count{method="Search"} 0`,
		`searchlight_rpc_in_flight{method="Search"} 0`,
		`searchlight_http_request_duration_seconds_count{operation="search",outcome="rejected"} 1`,
	)
	cancel()
	if e := <-done; connect.CodeOf(e) != connect.CodeCanceled || h.reserved.Load() != 0 {
		t.Fatalf("cancellation: %v", e)
	}
	b.search = func(context.Context) error { return nil }
	if w := sendRequest(handler, t.Context(), rpc.SearchlightServiceSearchProcedure, "reader", searchBody(t)); w.Code != 200 || h.reserved.Load() != 0 {
		t.Fatalf("RPC failed to reuse the released Direct slot: %d", w.Code)
	}
}

// A typed nil oneof wrapper is representable in Go but absent on the wire.
// A present Delete with a nil payload instead decodes to an empty Delete.
func TestDirectOneofMatchesWire(t *testing.T) {
	for _, in := range []*pb.Change{
		nil,
		{Operation: (*pb.Change_Put)(nil)},
		{Operation: (*pb.Change_Delete)(nil)},
		{Operation: &pb.Change_Put{}},
		{Operation: &pb.Change_Delete{}},
		{Operation: &pb.Change_Put{Put: &pb.Put{Fields: []*pb.Field{nil}}}},
	} {
		encoded, e := proto.Marshal(in)
		if e != nil {
			t.Fatal(e)
		}
		var msg pb.Change
		if e = proto.Unmarshal(encoded, &msg); e != nil {
			t.Fatal(e)
		}
		expected, werr := convert([]*pb.Change{&msg})
		got, err := convert([]*pb.Change{in})
		if werr != err || !reflect.DeepEqual(got, expected) {
			t.Fatalf("operation %T: Direct %v %v, Remote %v %v", in.GetOperation(), got, err, expected, werr)
		}
	}
}
