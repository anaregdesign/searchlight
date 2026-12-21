// Test the npm client with the generated Go handlers on a loopback mTLS server.
// Replies are deterministic, with the request wire contract checked on every call.
package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"google.golang.org/protobuf/proto"
)

func require[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func main() {
	identity := x509.Certificate{
		SerialNumber: big.NewInt(42), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		URIs:        []*url.URL{require(url.Parse("spiffe://test/writer"))},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	key := require(ecdsa.GenerateKey(elliptic.P256(), rand.Reader))
	der := require(x509.CreateCertificate(rand.Reader, &identity, &identity, &key.PublicKey, key))
	trusted := x509.NewCertPool()
	trusted.AddCert(require(x509.ParseCertificate(der)))

	_, handler := rpc.NewSearchlightServiceHandler(&peer{}, connect.WithRequireConnectProtocolHeader())
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/proto" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS13, ClientCAs: trusted, ClientAuth: tls.RequireAndVerifyClientCert,
	}
	server.StartTLS()
	defer server.Close()
	asPEM := func(kind string, data []byte) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}))
	}
	options := map[string]string{
		"baseUrl": server.URL,
		"ca":      asPEM("CERTIFICATE", server.Certificate().Raw),
		"cert":    asPEM("CERTIFICATE", der),
		"key":     asPEM("PRIVATE KEY", require(x509.MarshalPKCS8PrivateKey(key))),
	}
	if err := json.NewEncoder(os.Stdout).Encode(options); err != nil {
		panic(err)
	}
	io.Copy(io.Discard, os.Stdin)
}

const (
	indexName = "articles"
	version   = 1<<53 + 1
	phrase    = "東京駅 GO"
)

var (
	epoch   = []byte("test-index-epoch")
	cursor  = []byte{0, 255, 254, 0, 13}
	body    = &pb.Field{Name: "body", Text: "東京駅, Go"}
	station = &pb.Change{Id: "station", Version: version, Operation: &pb.Change_Put{Put: &pb.Put{Fields: []*pb.Field{body}}}}
	removed = &pb.Change{Id: "removed", Version: ^uint64(0), Operation: &pb.Change_Delete{Delete: &pb.Delete{}}}
)

type peer struct{ uncertain atomic.Bool }

func unexpected() error {
	return connect.NewError(connect.CodeInvalidArgument, errors.New("wrong fixture input"))
}

func (*peer) DescribeIndex(_ context.Context, r *connect.Request[pb.DescribeIndexRequest]) (*connect.Response[pb.DescribeIndexResponse], error) {
	if r.Msg.Namespace != "main" || r.Msg.Index != indexName {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("grant required"))
	}
	return connect.NewResponse(&pb.DescribeIndexResponse{
		Epoch: epoch, Fields: []string{"body", "title"}, Analyzer: "mixed-1",
		Limits: &pb.Limits{PageSize: 100, ProjectedPageSize: 64},
	}), nil
}

func (p *peer) Write(_ context.Context, r *connect.Request[pb.WriteRequest]) (*connect.Response[pb.WriteResponse], error) {
	msg := r.Msg
	if msg.Namespace != "main" || msg.Index != indexName || !bytes.Equal(msg.Epoch, epoch) {
		return nil, unexpected()
	}
	if len(msg.Changes) == 1 && proto.Equal(msg.Changes[0], removed) {
		if p.uncertain.Swap(true) {
			return nil, unexpected()
		}
		err := connect.NewError(connect.CodeUnavailable, errors.New("write interrupted"))
		err.AddDetail(require(connect.NewErrorDetail(&pb.CommitOutcomeUnknown{})))
		return nil, err
	}
	if len(msg.Changes) != 2 || !proto.Equal(msg.Changes[0], station) || !proto.Equal(msg.Changes[1], removed) {
		return nil, unexpected()
	}
	return connect.NewResponse(&pb.WriteResponse{}), nil
}

func (*peer) Get(_ context.Context, r *connect.Request[pb.GetRequest]) (*connect.Response[pb.GetResponse], error) {
	if r.Msg.Namespace != "main" || r.Msg.Index != indexName {
		return nil, unexpected()
	}
	if !bytes.Equal(r.Msg.Epoch, epoch) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("stale epoch"))
	}
	for _, change := range []*pb.Change{station, removed} {
		if change.Id == r.Msg.Id {
			return connect.NewResponse(&pb.GetResponse{Document: change}), nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, errors.New("unseen id"))
}

func (*peer) Analyze(_ context.Context, r *connect.Request[pb.AnalyzeRequest]) (*connect.Response[pb.AnalyzeResponse], error) {
	if !proto.Equal(r.Msg, &pb.AnalyzeRequest{Namespace: "main", Index: indexName, Epoch: epoch, Text: "Ｇｏ東京駅"}) {
		return nil, unexpected()
	}
	return connect.NewResponse(&pb.AnalyzeResponse{Atoms: []*pb.Atom{
		{Width: 1, Terms: []string{"Wgo"}},
		{Width: 3, Terms: []string{"B東京", "B京駅"}},
	}}), nil
}

func (*peer) Search(_ context.Context, r *connect.Request[pb.SearchRequest]) (*connect.Response[pb.SearchResponse], error) {
	m := r.Msg
	if m.Namespace != "main" || m.Index != indexName || !bytes.Equal(m.Epoch, epoch) || m.Text != phrase {
		return nil, unexpected()
	}
	first := &pb.Hit{Id: station.Id, Version: version, ScoreNanos: 863046216}
	if m.PageSize == nil && m.Mode == pb.Mode_MODE_UNSPECIFIED && len(m.ReturnFields) == 0 && len(m.Cursor) == 0 {
		return connect.NewResponse(&pb.SearchResponse{Hits: []*pb.Hit{first}}), nil
	}
	if m.GetPageSize() != 1 || m.Mode != pb.Mode_MODE_PHRASE || !slices.Equal(m.ReturnFields, []string{"title", "body"}) {
		return nil, unexpected()
	}
	if len(m.Cursor) == 0 {
		first.Fields = []*pb.Field{{Name: "title", Text: ""}, body}
		return connect.NewResponse(&pb.SearchResponse{Hits: []*pb.Hit{first}, NextCursor: cursor}), nil
	}
	if !bytes.Equal(m.Cursor, cursor) {
		return nil, unexpected()
	}
	last := &pb.Hit{Id: "city", Version: 1, ScoreNanos: 1, Fields: []*pb.Field{body}}
	return connect.NewResponse(&pb.SearchResponse{Hits: []*pb.Hit{last}}), nil
}
