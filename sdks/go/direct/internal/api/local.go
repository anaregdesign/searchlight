package api

import (
	"context"

	"connectrpc.com/connect"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

// local binds the host-verified identity once. The caller cannot replace it
// with request metadata. No listener, HTTP client or wire encoding is used.
type local struct {
	h  *Handler
	id string
}

func (h *Handler) Local(id string) rpc.SearchlightServiceClient {
	return local{h, id}
}

func invoke[A, B any, Request interface {
	*A
	proto.Message
}](ctx context.Context, c local, path string, req *connect.Request[A], run func(context.Context, *connect.Request[A]) (*connect.Response[B], error)) (*connect.Response[B], error) {
	ctx, release, err := c.h.admit(ctx, c.id, c.h.ops[path])
	if err != nil {
		return nil, err
	}
	defer release()
	// All generated request messages implement proto.Message.
	if proto.Size(Request(req.Msg)) > 4<<20 {
		return nil, status(index.ErrLimit)
	}
	return run(ctx, req)
}

func (c local) DescribeIndex(ctx context.Context, req *connect.Request[pb.DescribeIndexRequest]) (*connect.Response[pb.DescribeIndexResponse], error) {
	return invoke(ctx, c, rpc.SearchlightServiceDescribeIndexProcedure, req, c.h.service.DescribeIndex)
}

func (c local) Write(ctx context.Context, req *connect.Request[pb.WriteRequest]) (*connect.Response[pb.WriteResponse], error) {
	return invoke(ctx, c, rpc.SearchlightServiceWriteProcedure, req, c.h.service.Write)
}

func (c local) Get(ctx context.Context, req *connect.Request[pb.GetRequest]) (*connect.Response[pb.GetResponse], error) {
	return invoke(ctx, c, rpc.SearchlightServiceGetProcedure, req, c.h.service.Get)
}

func (c local) Analyze(ctx context.Context, req *connect.Request[pb.AnalyzeRequest]) (*connect.Response[pb.AnalyzeResponse], error) {
	return invoke(ctx, c, rpc.SearchlightServiceAnalyzeProcedure, req, c.h.service.Analyze)
}

func (c local) Search(ctx context.Context, req *connect.Request[pb.SearchRequest]) (*connect.Response[pb.SearchResponse], error) {
	return invoke(ctx, c, rpc.SearchlightServiceSearchProcedure, req, c.h.service.Search)
}
