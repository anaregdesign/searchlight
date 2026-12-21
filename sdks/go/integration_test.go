package sdk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
)

func TestIntegration(t *testing.T) {
	base, peer, root := os.Getenv("SEARCHLIGHT_TEST_URL"), os.Getenv("SEARCHLIGHT_TEST_PEER_URL"), os.Getenv("SEARCHLIGHT_TEST_DIR")
	if base == "" {
		t.Skip("use scripts/check-hitch.sh against disposable Stores")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	client := func(origin, role string) *Client {
		t.Helper()
		dir := filepath.Join(root, role)
		c, err := Open(origin, filepath.Join(dir, "ca.pem"), filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.CloseIdleConnections)
		return c
	}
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
	writer, reader := client(base, "writer"), client(peer, "reader")
	const name = "articles"
	meta, e := writer.DescribeIndex(ctx, "main", name)
	check(e)
	if len(meta.Epoch) != 16 || !slices.Equal(meta.Fields, []string{"body", "title"}) || meta.Analyzer != "mixed-1" || meta.GetLimits().GetDocumentUnits() != 8192 || meta.GetLimits().GetProjectedPageSize() != 64 {
		t.Fatal(meta)
	}
	epoch := meta.Epoch
	field := func(text string) *Field { return &Field{Name: "body", Text: text} }
	get := func(id string) *Change {
		t.Helper()
		r, err := reader.Get(ctx, &GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: id})
		check(err)
		return r.Document
	}
	write := func(changes ...*Change) error {
		_, err := writer.Write(ctx, &WriteRequest{Namespace: "main", Index: name, Epoch: epoch, Changes: changes})
		return err
	}
	search := func(text string, mode Mode) []string {
		t.Helper()
		r, err := reader.Search(ctx, &SearchRequest{Namespace: "main", Index: name, Epoch: epoch, Mode: mode, Text: text})
		check(err)
		ids := make([]string, len(r.Hits))
		for i, h := range r.Hits {
			ids[i] = h.Id
		}
		return ids
	}
	verify := func() {
		t.Helper()
		if d := get("c"); d.Version != 2 || d.GetDelete() == nil {
			t.Fatal("missing tombstone", d)
		}
		if d := get("a"); d.Version != 2 || d.GetPut().Fields[0].Text != "猫" {
			t.Fatal("replacement lost", d)
		}
		if ids := search("term0999", All); !slices.Equal(ids, []string{"large"}) {
			t.Fatal(ids)
		}
		if ids := search("東京駅 go", Phrase); !slices.Equal(ids, []string{"station"}) {
			t.Fatal(ids)
		}
		req := &SearchRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "京", ReturnFields: []string{"title", "body"}}
		projected, err := reader.Search(ctx, req)
		check(err)
		if len(projected.Hits) != 3 {
			t.Fatalf("projected %d hits", len(projected.Hits))
		}
		for _, hit := range projected.Hits {
			want := get(hit.Id)
			if want.Version != hit.Version {
				t.Fatal("projection version mismatch")
			}
			fields := slices.Clone(want.GetPut().Fields)
			slices.Reverse(fields)
			if !slices.EqualFunc(fields, hit.Fields, func(a, b *Field) bool { return proto.Equal(a, b) }) {
				t.Fatalf("projection for %s: got %v, want %v", hit.Id, hit.Fields, fields)
			}
		}
		if len(search("京", All)) != 3 {
			t.Fatal("one-character search failed")
		}
		if len(search("東京駅", All)) != 2 {
			t.Fatal("noncontiguous bigrams matched")
		}
		if ids := search("STRASSE العربية 서울역", All); !slices.Equal(ids, []string{"mixed"}) {
			t.Fatal(ids)
		}
	}
	preview, e := reader.DescribeIndex(ctx, "preview", name)
	if e != nil || bytes.Equal(preview.Epoch, epoch) {
		t.Fatal("Namespace identity", e)
	}
	if _, err := reader.DescribeIndex(ctx, "", name); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("empty Namespace", err)
	}
	if _, err := reader.DescribeIndex(ctx, "main.article", name); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal("raw Keyspace", err)
	}
	if _, err := reader.Get(ctx, &GetRequest{Namespace: "preview", Index: name, Epoch: epoch, Id: "a"}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatal("stale history", err)
	}
	if _, err := writer.Write(ctx, &WriteRequest{Namespace: "preview", Index: name, Epoch: preview.Epoch, Changes: []*Change{Put("a", 1, &Field{Name: "body", Text: "preview"})}}); err != nil {
		t.Fatal(err)
	}
	result, err := reader.Get(ctx, &GetRequest{Namespace: "preview", Index: name, Epoch: preview.Epoch, Id: "a"})
	if err != nil || result.GetDocument().GetPut().GetFields()[0].Text != "preview" {
		t.Fatal("preview read", err)
	}
	if os.Getenv("SEARCHLIGHT_TEST_RESTART") == "1" {
		verify()
		return
	}
	_, e = client(base, "unknown").DescribeIndex(ctx, "main", name)
	want(e, connect.CodePermissionDenied)
	_, e = reader.Write(ctx, &WriteRequest{Namespace: "main", Index: name, Epoch: epoch, Changes: []*Change{Delete("a", 1)}})
	want(e, connect.CodePermissionDenied)
	_, e = reader.Get(ctx, &GetRequest{Namespace: "main", Index: name, Epoch: bytes.Repeat([]byte{42}, 16), Id: "a"})
	want(e, connect.CodeFailedPrecondition)
	_, e = reader.Analyze(ctx, &AnalyzeRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "!!!"})
	want(e, connect.CodeInvalidArgument)
	analysis, e := reader.Analyze(ctx, &AnalyzeRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "Ｇｏ東京駅"})
	check(e)
	if len(analysis.Atoms) != 2 || !slices.Equal(analysis.Atoms[1].Terms, []string{"B東京", "B京駅"}) {
		t.Fatal(analysis)
	}
	want(write(Put("a", 1, field("x"), field("y"))), connect.CodeInvalidArgument)
	want(write(Put("x", 1, field(strings.Repeat("a", 257)))), connect.CodeResourceExhausted)
	initial := []*Change{Put("a", 1, field("猫 go go")), Put("b", 1, field("go 赤")), Put("c", 1, field("犬"))}
	check(write(initial...))
	req := &SearchRequest{Namespace: "main", Index: name, Epoch: epoch, Text: "GO", PageSize: proto.Uint32(1)}
	page, e := writer.Search(ctx, req)
	check(e)
	if len(page.Hits) != 1 || page.Hits[0].Id != "a" || page.Hits[0].ScoreNanos != 566579717 || len(page.NextCursor) == 0 {
		t.Fatal(page)
	}
	if len(page.Hits[0].Fields) != 0 {
		t.Fatal("unrequested fields")
	}
	project := proto.CloneOf(req)
	project.ReturnFields = []string{"body"}
	withBody, err := writer.Search(ctx, project)
	check(err)
	if len(withBody.Hits) != 1 || len(withBody.Hits[0].Fields) != 1 || !proto.Equal(withBody.Hits[0].Fields[0], field("猫 go go")) || len(withBody.NextCursor) == 0 {
		t.Fatal("invalid projection", withBody)
	}
	project.Cursor = withBody.NextCursor
	project.ReturnFields = []string{"title"}
	_, err = writer.Search(ctx, project)
	want(err, connect.CodeInvalidArgument)
	project.ReturnFields = []string{"body"}
	lastProjected, err := writer.Search(ctx, project)
	check(err)
	if len(lastProjected.Hits) != 1 || len(lastProjected.Hits[0].Fields) != 1 || !proto.Equal(lastProjected.Hits[0].Fields[0], field("go 赤")) {
		t.Fatal("invalid projection on second page", lastProjected)
	}
	project.Cursor = nil
	for _, names := range [][]string{{"body", "body"}, {"unknown"}} {
		project.ReturnFields = names
		_, err = reader.Search(ctx, project)
		want(err, connect.CodeInvalidArgument)
	}
	project.ReturnFields = make([]string, 17)
	_, err = reader.Search(ctx, project)
	want(err, connect.CodeResourceExhausted)
	project.ReturnFields = []string{"body"}
	project.PageSize = proto.Uint32(65)
	_, err = reader.Search(ctx, project)
	want(err, connect.CodeInvalidArgument)
	check(write(initial...))
	req.Cursor = page.NextCursor
	_, e = reader.Search(ctx, req)
	want(e, connect.CodeInvalidArgument)
	req.Cursor[0] ^= 1
	_, e = writer.Search(ctx, req)
	want(e, connect.CodeInvalidArgument)
	req.Cursor[0] ^= 1
	last, e := client(peer, "writer").Search(ctx, req)
	check(e)
	if len(last.Hits) != 1 || last.Hits[0].Id != "b" || last.Hits[0].ScoreNanos != 470003629 || len(last.NextCursor) > 0 {
		t.Fatal(last)
	}
	want(write(Put("d", 1, field("ghost")), Put("b", 1, field("conflict"))), connect.CodeAlreadyExists)
	_, e = reader.Get(ctx, &GetRequest{Namespace: "main", Index: name, Epoch: epoch, Id: "d"})
	want(e, connect.CodeNotFound)
	check(write(Put("a", 2, field("猫"))))
	_, e = writer.Search(ctx, req)
	want(e, connect.CodeFailedPrecondition)
	req.Cursor = nil
	score := func(n uint64) {
		t.Helper()
		r, err := reader.Search(ctx, req)
		check(err)
		if len(r.Hits) != 1 || r.Hits[0].Id != "b" || r.Hits[0].ScoreNanos != n {
			t.Fatal(r)
		}
	}
	score(814273342)
	check(write(Delete("c", 2)))
	score(609969519)
	want(write(initial[2]), connect.CodeFailedPrecondition)
	meta2, e := reader.DescribeIndex(ctx, "main", "secondary")
	check(e)
	if bytes.Equal(meta2.Epoch, epoch) {
		t.Fatal("epoch reuse")
	}
	_, e = reader.Get(ctx, &GetRequest{Namespace: "main", Index: "secondary", Epoch: meta2.Epoch, Id: "b"})
	want(e, connect.CodeNotFound)
	var text strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&text, "term%04d ", i)
	}
	check(write(Put("station", 1, field("東京駅, GO")), Put("split", 1, field("東京 京駅")), Put("two", 1, field("go"), &Field{Name: "title", Text: "東京駅"}), Put("large", 1, field(text.String())), Put("mixed", 1, field("Straße العربية 서울역"))))
	verify()
	for _, role := range []string{"reader", "metrics"} {
		hc := client(base, role).http
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/metrics", nil)
		check(err)
		res, err := hc.Do(request)
		check(err)
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		check(err)
		if role == "reader" && res.StatusCode != 403 || role == "metrics" && (res.StatusCode != 200 || !bytes.Contains(body, []byte(`searchlight_rpc_requests_total{code="ok",method="Search"}`)) || bytes.Contains(body, []byte("term0999"))) {
			t.Fatalf("metrics grant %s: %v", role, res.Status)
		}
	}
}
