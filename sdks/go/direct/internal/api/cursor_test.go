package api

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func TestAuthenticatedContinuation(t *testing.T) {
	key := cursorSigner{1}
	scope := cursorScope{"writer", "main.articles", 1, strings.Repeat(" ", 4094) + "go", make([]byte, 16), index.Any, 20, []string{"body", "title"}}
	gens := make([]uint64, 16)
	gens[15] = ^uint64(0)
	last := index.Hit{ID: strings.Repeat("a", 128), Score: ^uint64(0)}
	token := key.sign(scope, gens, last)
	var q index.Query
	if len(token) > 4096 || key.read(scope, token, &q) != nil || !slices.Equal(q.Generations, gens) || *q.After != last {
		t.Fatal(q)
	}
	for i := range token {
		b := bytes.Clone(token)
		b[i] ^= 1
		if key.read(scope, b, &q) != index.ErrInvalid || key.read(scope, token[:i], &q) != index.ErrInvalid {
			t.Fatal("accepted corrupted cursor", i)
		}
	}
	for i := range 10 {
		s := scope
		want := index.ErrInvalid
		switch i {
		case 8:
			s.index = "preview.articles"
		case 9:
			s.indexID++
		case 0:
			s.principal = "reader"
		case 1:
			s.index = "other"
		case 2:
			s.text = "go"
		case 3:
			s.mode = index.All
		case 4:
			s.limit++
		case 6:
			s.fields = []string{"title", "body"}
		case 7:
			s.fields = nil
		case 5:
			s.epoch = bytes.Repeat([]byte{1}, 16)
			want = index.ErrStale
		}
		if err := key.read(s, token, &q); err != want {
			t.Fatal(i, err)
		}
	}
}

func TestUnknownWinsOverDeadline(t *testing.T) {
	err := status(errors.Join(context.DeadlineExceeded, index.ErrUnknown))
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable || len(ce.Details()) != 1 {
		t.Fatal(err)
	}
	detail, e := ce.Details()[0].Value()
	if _, ok := detail.(*pb.CommitOutcomeUnknown); !ok || e != nil {
		t.Fatal(e, detail)
	}
}
