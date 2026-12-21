// Package sdk accesses Searchlight in process or over ConnectRPC with binary Protobuf.
// Clients are safe for concurrent use and do not retry ambiguous writes.
package sdk

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
)

type (
	DescribeIndexResponse = pb.DescribeIndexResponse
	Limits                = pb.Limits
	Field                 = pb.Field
	Change                = pb.Change
	WriteRequest          = pb.WriteRequest
	WriteResponse         = pb.WriteResponse
	GetRequest            = pb.GetRequest
	GetResponse           = pb.GetResponse
	AnalyzeRequest        = pb.AnalyzeRequest
	AnalyzeResponse       = pb.AnalyzeResponse
	Atom                  = pb.Atom
	SearchRequest         = pb.SearchRequest
	SearchResponse        = pb.SearchResponse
	Hit                   = pb.Hit
	Mode                  = pb.Mode
	CommitOutcomeUnknown  = pb.CommitOutcomeUnknown
)

const (
	All    = pb.Mode_MODE_ALL
	Any    = pb.Mode_MODE_ANY
	Phrase = pb.Mode_MODE_PHRASE
)

func Put(id string, version uint64, fields ...*Field) *Change {
	return &Change{Id: id, Version: version, Operation: &pb.Change_Put{Put: &pb.Put{Fields: fields}}}
}

func Delete(id string, version uint64) *Change {
	return &Change{Id: id, Version: version, Operation: &pb.Change_Delete{Delete: &pb.Delete{}}}
}

type Client struct {
	http    *http.Client
	service rpc.SearchlightServiceClient
}

// Open loads a PEM trust bundle and client identity. The Server authorizes the
// single URI SAN on the leaf certificate.
func Open(endpoint, caFile, certFile, keyFile string) (*Client, error) {
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("invalid CA bundle")
	}
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	// The Go TLS compatibility setting x509keypairleaf=0 leaves Leaf nil.
	if pair.Leaf == nil {
		pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return nil, err
		}
	}
	if len(pair.Leaf.URIs) != 1 {
		return nil, errors.New("a single client URI SAN is required")
	}
	tr := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{pair}}}
	return NewClient(&http.Client{Transport: tr}, endpoint)
}

// NewClient uses a copy of the caller's mTLS client with redirects disabled.
func NewClient(httpClient *http.Client, endpoint string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || httpClient == nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawPath != "" || strings.ContainsAny(endpoint, "?#") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("an HTTPS origin and HTTP client are required")
	}
	if u.Port() != "" {
		if p, e := strconv.ParseUint(u.Port(), 10, 16); e != nil || p == 0 {
			return nil, errors.New("invalid endpoint port")
		}
	}
	hc := *httpClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{&hc, rpc.NewSearchlightServiceClient(&hc, strings.TrimSuffix(endpoint, "/"), connect.WithReadMaxBytes(4<<20), connect.WithSendMaxBytes(4<<20))}, nil
}

// NewClientWithBackend binds the common operations to a typed backend.
// Applications normally call Open, NewClient or direct.Runtime.NewClient.
func NewClientWithBackend(backend rpc.SearchlightServiceClient) (*Client, error) {
	if backend == nil {
		return nil, errors.New("a Searchlight backend is required")
	}
	return &Client{service: backend}, nil
}

// CloseIdleConnections releases Remote connections. The host owns a Direct runtime.
func (c *Client) CloseIdleConnections() {
	if c.http != nil {
		c.http.CloseIdleConnections()
	}
}

func call[A, B any](ctx context.Context, fn func(context.Context, *connect.Request[A]) (*connect.Response[B], error), req *A) (*B, error) {
	if req == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("request required"))
	}
	r, err := fn(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return r.Msg, nil
}

func (c *Client) DescribeIndex(ctx context.Context, namespace, name string) (*DescribeIndexResponse, error) {
	return call(ctx, c.service.DescribeIndex, &pb.DescribeIndexRequest{Namespace: namespace, Index: name})
}

// Write publishes a complete batch. A missing response can leave an unknown
// outcome even without a CommitOutcomeUnknown detail. Preserve the exact batch.
func (c *Client) Write(ctx context.Context, req *WriteRequest) (*WriteResponse, error) {
	return call(ctx, c.service.Write, req)
}
func (c *Client) Get(ctx context.Context, req *GetRequest) (*GetResponse, error) {
	return call(ctx, c.service.Get, req)
}
func (c *Client) Analyze(ctx context.Context, req *AnalyzeRequest) (*AnalyzeResponse, error) {
	return call(ctx, c.service.Analyze, req)
}
func (c *Client) Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error) {
	return call(ctx, c.service.Search, req)
}
