package api

import (
	"fmt"
	"strings"
	"testing"

	pb "github.com/anaregdesign/searchlight/pb/searchlight/v1"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"google.golang.org/protobuf/proto"
)

// The largest legal projected page must always fit in a single message,
// independent of the requested field order or UTF-8 byte distribution.
func TestProjectedPageBound(t *testing.T) {
	var fields []*pb.Field
	for i := range 16 {
		fields = append(fields, &pb.Field{Name: fmt.Sprintf("f%062d", i), Text: strings.Repeat("x", 3072)})
	}
	page := &pb.SearchResponse{NextCursor: make([]byte, 4096)}
	for i := range index.ProjectedPageSize {
		page.Hits = append(page.Hits, &pb.Hit{Id: fmt.Sprintf("%0128d", i), Version: ^uint64(0), ScoreNanos: ^uint64(0), Fields: fields})
	}
	if size := proto.Size(page); size > 4<<20 {
		t.Fatalf("projected page exceeds RPC limit: %d bytes", size)
	}
}
