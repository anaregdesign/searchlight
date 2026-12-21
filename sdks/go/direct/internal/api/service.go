// Package api converts authenticated calls to index operations.
package api

import (
	"bytes"
	"context"
	"errors"

	"connectrpc.com/connect"
	hitch "github.com/anaregdesign/hitch/sdk"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/prometheus/client_golang/prometheus"
)

type Binding struct {
	Backend          index.Backend
	Readers, Writers []string
}

type service struct {
	indexes  map[string]Binding
	signer   cursorSigner
	analysis *prometheus.HistogramVec
}

type identityKey struct{}

func principal(ctx context.Context) string {
	id, _ := ctx.Value(identityKey{}).(string)
	return id
}

func access(set []string, id string) bool {
	for _, uri := range set {
		if uri == id {
			return true
		}
	}
	return false
}

func (s *service) authorize(ctx context.Context, namespace, name string, epoch []byte, describe, write bool) (index.Backend, error) {
	id := principal(ctx)
	if id == "" {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("client certificate required"))
	}
	if len(name) > 63 {
		return nil, status(index.ErrLimit)
	}
	if !index.ValidNamespace(namespace) || !index.ValidName(name) {
		return nil, status(index.ErrInvalid)
	}
	b := s.indexes[index.Qualified(namespace, name)]
	if !access(b.Writers, id) && (write || !access(b.Readers, id)) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("grant required"))
	}
	if b.Backend == nil {
		return nil, status(index.ErrMissing)
	}
	if !describe {
		if len(epoch) != 16 {
			return nil, status(index.ErrInvalid)
		}
		if !bytes.Equal(epoch, b.Backend.Config().Epoch) {
			return nil, status(index.ErrStale)
		}
	}
	return b.Backend, nil
}

func status(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, index.ErrUnknown) || errors.Is(err, hitch.ErrUnknownCommit) {
		e := connect.NewError(connect.CodeUnavailable, index.ErrUnknown)
		if detail, makeErr := connect.NewErrorDetail(&pb.CommitOutcomeUnknown{}); makeErr == nil {
			e.AddDetail(detail)
		}
		return e
	}
	for _, mapping := range []struct {
		target error
		code   connect.Code
	}{
		{context.DeadlineExceeded, connect.CodeDeadlineExceeded}, {context.Canceled, connect.CodeCanceled},
		{index.ErrInvalid, connect.CodeInvalidArgument}, {index.ErrLimit, connect.CodeResourceExhausted},
		{index.ErrMissing, connect.CodeNotFound}, {index.ErrExists, connect.CodeAlreadyExists},
		{index.ErrStale, connect.CodeFailedPrecondition}, {index.ErrAborted, connect.CodeAborted},
		{index.ErrCorrupt, connect.CodeDataLoss}, {hitch.ErrResourceExhausted, connect.CodeResourceExhausted},
		{hitch.ErrReadViewChanged, connect.CodeAborted}, {hitch.ErrTransactionConflict, connect.CodeAborted},
	} {
		if errors.Is(err, mapping.target) {
			return connect.NewError(mapping.code, mapping.target)
		}
	}
	return connect.NewError(connect.CodeUnavailable, errors.New("storage unavailable"))
}

func (s *service) DescribeIndex(ctx context.Context, r *connect.Request[pb.DescribeIndexRequest]) (*connect.Response[pb.DescribeIndexResponse], error) {
	b, err := s.authorize(ctx, r.Msg.Namespace, r.Msg.Index, nil, true, false)
	if err != nil {
		return nil, err
	}
	c := b.Config()
	return connect.NewResponse(&pb.DescribeIndexResponse{Epoch: c.Epoch, Fields: c.Fields, Analyzer: index.Analyzer, Limits: &pb.Limits{
		Changes: 32, DocumentBytes: 48 << 10, DocumentUnits: 8192, QueryBytes: 4096, QueryUnits: 64, TermBytes: 256, PageSize: 100, ProjectedPageSize: index.ProjectedPageSize, CursorBytes: 4096, MessageBytes: 4 << 20, IdBytes: 128, Fields: 16,
	}}), nil
}

func convert(changes []*pb.Change) ([]index.Document, error) {
	if len(changes) > 32 {
		return nil, index.ErrLimit
	}
	docs := make([]index.Document, len(changes))
	for i, c := range changes {
		d := index.Document{ID: c.GetId(), Version: c.GetVersion()}
		// Match Protobuf's treatment of an absent oneof and an empty payload
		// even for Go inputs that have never been serialized.
		switch op := c.GetOperation().(type) {
		case *pb.Change_Delete:
			if op == nil {
				return nil, index.ErrInvalid
			}
			d.Deleted = true
		case *pb.Change_Put:
			if op == nil {
				return nil, index.ErrInvalid
			}
			fields := op.Put.GetFields()
			if len(fields) > 16 {
				return nil, index.ErrLimit
			}
			d.Fields = make(map[string]string, len(fields))
			for _, f := range fields {
				if !index.ValidName(f.GetName()) {
					return nil, index.ErrInvalid
				}
				if _, dup := d.Fields[f.Name]; dup {
					return nil, index.ErrInvalid
				}
				d.Fields[f.Name] = f.Text
			}
		default:
			return nil, index.ErrInvalid
		}
		docs[i] = d
	}
	return docs, nil
}

func (s *service) Write(ctx context.Context, r *connect.Request[pb.WriteRequest]) (*connect.Response[pb.WriteResponse], error) {
	b, err := s.authorize(ctx, r.Msg.Namespace, r.Msg.Index, r.Msg.Epoch, false, true)
	if err != nil {
		return nil, err
	}
	docs, e := convert(r.Msg.Changes)
	if e != nil {
		return nil, status(e)
	}
	if e = index.ValidateBatch(b.Config(), docs); e != nil {
		return nil, status(e)
	}
	if e = b.Write(ctx, docs); e != nil {
		return nil, status(e)
	}
	return connect.NewResponse(&pb.WriteResponse{}), nil
}

func (s *service) Get(ctx context.Context, r *connect.Request[pb.GetRequest]) (*connect.Response[pb.GetResponse], error) {
	b, err := s.authorize(ctx, r.Msg.Namespace, r.Msg.Index, r.Msg.Epoch, false, false)
	if err != nil {
		return nil, err
	}
	if err = index.ValidateID(r.Msg.Id); err != nil {
		return nil, status(err)
	}
	doc, e := b.Get(ctx, r.Msg.Id)
	if e != nil {
		return nil, status(e)
	}
	c := &pb.Change{Id: doc.ID, Version: doc.Version}
	if doc.Deleted {
		c.Operation = &pb.Change_Delete{Delete: &pb.Delete{}}
	} else {
		p := &pb.Put{}
		for _, name := range b.Config().Fields {
			if v, ok := doc.Fields[name]; ok {
				p.Fields = append(p.Fields, &pb.Field{Name: name, Text: v})
			}
		}
		c.Operation = &pb.Change_Put{Put: p}
	}
	return connect.NewResponse(&pb.GetResponse{Document: c}), nil
}

func (s *service) Analyze(ctx context.Context, r *connect.Request[pb.AnalyzeRequest]) (*connect.Response[pb.AnalyzeResponse], error) {
	if _, err := s.authorize(ctx, r.Msg.Namespace, r.Msg.Index, r.Msg.Epoch, false, false); err != nil {
		return nil, err
	}
	atoms, e := s.analyze("analyze", r.Msg.Text)
	if e != nil {
		return nil, status(e)
	}
	out := &pb.AnalyzeResponse{}
	for _, a := range atoms {
		out.Atoms = append(out.Atoms, &pb.Atom{Width: uint32(a.Width), Terms: a.Terms})
	}
	return connect.NewResponse(out), nil
}

func (s *service) Search(ctx context.Context, r *connect.Request[pb.SearchRequest]) (*connect.Response[pb.SearchResponse], error) {
	req := r.Msg
	b, err := s.authorize(ctx, req.Namespace, req.Index, req.Epoch, false, false)
	if err != nil {
		return nil, err
	}
	q := index.Query{Limit: 20, ReturnFields: req.ReturnFields}
	switch req.Mode {
	case pb.Mode_MODE_UNSPECIFIED, pb.Mode_MODE_ALL:
		q.Mode = index.All
	case pb.Mode_MODE_ANY:
		q.Mode = index.Any
	case pb.Mode_MODE_PHRASE:
		q.Mode = index.Phrase
	default:
		return nil, status(index.ErrInvalid)
	}
	if req.PageSize != nil {
		if *req.PageSize == 0 || *req.PageSize > 100 {
			return nil, status(index.ErrInvalid)
		}
		q.Limit = int(*req.PageSize)
	}
	if err := index.ValidateProjection(b.Config().Fields, q.ReturnFields, q.Limit); err != nil {
		return nil, status(err)
	}
	q.Atoms, err = s.analyze("search", req.Text)
	if err != nil {
		return nil, status(err)
	}
	scope := cursorScope{principal(ctx), index.Qualified(req.Namespace, req.Index), b.Config().ID, req.Text, req.Epoch, q.Mode, q.Limit, q.ReturnFields}
	if len(req.Cursor) > 0 {
		if err = s.signer.read(scope, req.Cursor, &q); err != nil {
			return nil, status(err)
		}
	}
	page, e := b.Search(ctx, q)
	if e != nil {
		return nil, status(e)
	}
	result := &pb.SearchResponse{}
	if len(q.ReturnFields) != 0 && len(page.Fields) != len(page.Hits) {
		return nil, status(index.ErrCorrupt)
	}
	for i, h := range page.Hits {
		hit := &pb.Hit{Id: h.ID, Version: h.Version, ScoreNanos: h.Score}
		for _, name := range q.ReturnFields {
			if text, ok := page.Fields[i][name]; ok {
				hit.Fields = append(hit.Fields, &pb.Field{Name: name, Text: text})
			}
		}
		result.Hits = append(result.Hits, hit)
	}
	if page.More {
		if len(page.Hits) == 0 {
			return nil, status(index.ErrCorrupt)
		}
		result.NextCursor = s.signer.sign(scope, page.Generations, page.Hits[len(page.Hits)-1])
	}
	return connect.NewResponse(result), nil
}
