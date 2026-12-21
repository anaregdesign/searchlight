// Command searchlight-bench runs a fixed workload on a fresh articles index.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/anaregdesign/searchlight/sdks/go"
)

const indexName = "articles"

type runner struct {
	ctx        context.Context
	client     *sdk.Client
	epoch      []byte
	docs       map[string]article
	prior      []hit
	cursor     []byte
	answers    map[string]string
	projection bool
}

func (b *runner) get(id string) (*sdk.Change, error) {
	res, err := b.client.Get(b.ctx, &sdk.GetRequest{Namespace: "main", Index: indexName, Epoch: b.epoch, Id: id})
	if err != nil {
		return nil, err
	}
	return res.Document, nil
}

func (b *runner) write(changes []*sdk.Change) sample {
	start := time.Now()
	_, err := b.client.Write(b.ctx, &sdk.WriteRequest{Namespace: "main", Index: indexName, Epoch: b.epoch, Changes: changes})
	return sample{duration: time.Since(start), rpcs: 1, rpcErr: err, docs: len(changes), sum: digest(changes)}
}

func (b *runner) verify(a article, version uint64, deleted bool) sample {
	start := time.Now()
	d, err := b.get(a.ID)
	x := sample{duration: time.Since(start), rpcs: 1, rpcErr: err}
	if err != nil {
		return x
	}
	ok := d.GetId() == a.ID && d.GetVersion() == version
	if deleted {
		ok = ok && d.GetDelete() != nil
	} else {
		fields := d.GetPut().GetFields()
		ok = ok && len(fields) == 2 && fields[0].Name == "body" && fields[0].Text == a.Body && fields[1].Name == "title" && fields[1].Text == a.Title
	}
	if !ok {
		x.err = fmt.Errorf("incorrect Get for %s at v%d", a.ID, version)
	}
	x.sum = digest(d)
	return x
}

func (b *runner) search(q question, save, second, render bool) sample {
	size := uint32(q.limit)
	req := &sdk.SearchRequest{Namespace: "main", Index: indexName, Epoch: b.epoch, Mode: q.mode, Text: q.text, PageSize: &size}
	var prior []hit
	if second {
		req.Cursor = b.cursor
		prior = b.prior
	}
	if render && b.projection {
		req.ReturnFields = []string{"title"}
	}
	x := sample{rpcs: 1}
	start := time.Now()
	res, err := b.client.Search(b.ctx, req)
	x.duration = time.Since(start)
	if err != nil {
		x.rpcErr = err
		return x
	}
	page := make([]hit, len(res.Hits))
	for i, h := range res.Hits {
		page[i] = hit{ID: h.Id, Version: h.Version, Score: h.ScoreNanos}
		if render && b.projection {
			if len(h.Fields) != 1 || h.Fields[0].Name != "title" {
				x.err = errors.New("missing or unexpected projected fields")
				return x
			}
			page[i].Title = h.Fields[0].Text
		} else if len(h.Fields) > 0 {
			x.err = errors.New("unrequested fields")
			return x
		}
		if render && !b.projection {
			x.rpcs++
			d, e := b.get(h.Id)
			x.duration = time.Since(start)
			if e != nil {
				x.rpcErr = e
				return x
			}
			if d.GetId() != h.Id || d.GetVersion() != h.Version {
				x.err = fmt.Errorf("Get version or ID mismatch for %s", h.Id)
				return x
			}
			for _, f := range d.GetPut().GetFields() {
				if f.Name == "title" {
					page[i].Title = f.Text
				}
			}
		}
	}
	x.hits = len(page)
	x.judged = !second && q.ideal > 0
	x.ndcg, x.err = q.check(b.docs, page, prior, len(res.NextCursor) > 0, render)
	x.sum = digest(page)
	// The corpus is frozen throughout the reads. Compaction may change
	// physical blocks, but repeated searches must reproduce every score.
	key := q.name
	if second {
		key = "page_two"
	}
	if render && key == "common" {
		key = "render_titles"
		for i, h := range page {
			h.Title = ""
			if i >= len(b.prior) || b.prior[i] != h {
				x.err = errors.New("rendering changed the ordered hits")
				break
			}
		}
	}
	if save {
		b.answers[key] = x.sum
	} else if want, ok := b.answers[key]; ok && want != x.sum {
		x.err = fmt.Errorf("inconsistent ordered hits for %s", key)
	}
	if save && key == "common" {
		b.cursor = res.NextCursor
		b.prior = page
	}
	return x
}

func (r *report) run() error {
	dir := filepath.Join(os.Getenv("SEARCHLIGHT_TEST_DIR"), "writer")
	if os.Getenv("SEARCHLIGHT_TEST_DIR") == "" {
		return errors.New("missing SEARCHLIGHT_TEST_DIR")
	}
	c, err := sdk.Open(os.Getenv("SEARCHLIGHT_TEST_URL"), filepath.Join(dir, "ca.pem"), filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	r.RPCs++
	meta, err := c.DescribeIndex(ctx, "main", indexName)
	if err != nil {
		return err
	}
	b := runner{ctx: ctx, client: c, epoch: meta.Epoch, docs: map[string]article{}, answers: map[string]string{}, projection: r.Projection}
	makeDoc := map[string]func(int) article{"transit": generate, "catalog": product, "manuals": manual, "support": ticket}[r.Scenario]
	docs := make([]article, r.Documents)
	puts := make([]*sdk.Change, r.Documents)
	for i := range docs {
		docs[i] = makeDoc(i)
		puts[i] = docs[i].put(1)
		b.docs[docs[i].ID] = docs[i]
	}
	r.CorpusSHA = corpusDigest(docs)

	if !r.measure("ingest", (r.Documents+31)/32, 1, 16, func(i int) sample {
		return b.write(puts[i*32 : min(len(puts), (i+1)*32)])
	}) {
		return nil
	}
	switch r.Scenario {
	case "catalog":
		r.catalog(&b, docs)
	case "manuals":
		r.manuals(&b, docs)
	case "support":
		r.support(&b, docs)
	default:
		r.transit(&b, docs)
	}
	return nil
}

func (r *report) transit(b *runner, docs []article) {
	queries := questions(docs)
	for j, name := range []string{"write", "replace", "delete"} {
		version := uint64(j + 1)
		extra := make([]article, r.Samples)
		for i := range extra {
			extra[i] = generate(r.Documents + i + j)
			extra[i].ID = fmt.Sprintf("update%08d", i)
		}
		if !r.measure(name, r.Samples, 1, 8, func(i int) sample {
			d := extra[i].put(version)
			if version == 3 {
				d = sdk.Delete(extra[i].ID, version)
			}
			return b.write([]*sdk.Change{d})
		}) {
			return
		}
		if !r.measure("verify_"+name, r.Samples, 1, 0, func(i int) sample { return b.verify(extra[i], version, version == 3) }) {
			return
		}
	}
	for _, q := range queries {
		if !r.measure(q.name, r.Samples, 1, 0, func(i int) sample {
			return b.search(q, i == 0, false, false)
		}) {
			return
		}
	}
	common := queries[1]
	if !r.measure("page_two", r.Samples, 1, 0, func(i int) sample { return b.search(common, i == 0, true, false) }) {
		return
	}
	if !r.measure("render_titles", r.Samples, 1, 0, func(i int) sample { return b.search(common, i == 0, false, true) }) {
		return
	}
	r.measure("concurrent", 4*r.Samples, 4, 0, func(i int) sample { return b.search(queries[i%len(queries)], false, false, false) })
	return
}

func parseOptions(args []string) (report, error) {
	r := report{SchemaVersion: 1, WorkloadVersion: 1}
	flags := flag.NewFlagSet("searchlight-bench", flag.ContinueOnError)
	flags.StringVar(&r.Scenario, "scenario", "transit", "transit, catalog, manuals or support")
	flags.IntVar(&r.Documents, "documents", 512, "initial document count (32..100000, manuals up to 8192)")
	flags.IntVar(&r.Samples, "samples", 40, "query samples per serial stage or rounds in support")
	flags.BoolVar(&r.Projection, "projection", false, "render titles via Search return_fields instead of serial Get calls")
	if err := flags.Parse(args); err != nil {
		return r, err
	}
	switch r.Scenario {
	case "transit", "catalog", "support":
	case "manuals":
		if r.Documents > 8192 {
			return r, errors.New("manuals accepts at most 8192 documents")
		}
	default:
		return r, errors.New("unknown scenario")
	}
	if flags.NArg() != 0 || r.Documents < 32 || r.Documents > 100000 || r.Samples < 1 || r.Samples > 10000 {
		return r, errors.New("expected 32..100000 documents and 1..10000 samples")
	}
	return r, nil
}

func main() {
	r, err := parseOptions(os.Args[1:])
	if err == flag.ErrHelp {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := r.run(); err != nil {
		r.Errors++
		r.Error = err.Error()
	}
	if err := json.NewEncoder(os.Stdout).Encode(r); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if r.Errors != 0 {
		os.Exit(1)
	}
}
