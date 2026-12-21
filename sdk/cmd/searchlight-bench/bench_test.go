package main

import (
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"
)

func TestCorpusAndJudgments(t *testing.T) {
	docs := make([]article, 512)
	byID := map[string]article{}
	for i := range docs {
		docs[i] = generate(i)
		if _, ok := byID[docs[i].ID]; ok || docs[i] != generate(i) {
			t.Fatalf("duplicate or unstable bulletin %d", i)
		}
		byID[docs[i].ID] = docs[i]
	}
	q := questions(docs)
	want := map[string]int{"rare": 1, "common": 512, "all": 128, "any": 192, "phrase_cjk": 64, "miss": 0}
	for _, v := range q {
		if n, ok := want[v.name]; !ok || len(v.grades) != n {
			t.Fatalf("%s: %d relevant, want %d", v.name, len(v.grades), n)
		}
		delete(want, v.name)
	}
	if len(want) != 0 {
		t.Fatal("missing questions", want)
	}
	if q[4].grades[docs[3].ID] != 0 || q[4].grades[docs[6].ID] != 0 {
		t.Fatal("noncontiguous CJK phrase marked relevant")
	}
	if _, err := q[5].check(byID, nil, nil, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := q[5].check(byID, nil, nil, true, false); err == nil {
		t.Fatal("cursor for empty page")
	}
	page := make([]hit, pageSize)
	for i := range page {
		page[i] = hit{ID: docs[8*i+1].ID, Version: 1, Score: 99}
	}
	if score, err := q[3].check(byID, page, nil, true, false); err != nil || score != 1 {
		t.Fatal(score, err)
	}
	page[0].ID = docs[2].ID
	if score, err := q[3].check(byID, page, nil, true, false); err != nil || !(score > 0 && score < 1) {
		t.Fatal(score, err)
	}
	page[0].ID = docs[0].ID
	if _, err := q[3].check(byID, page, nil, true, false); err == nil {
		t.Fatal("irrelevant hit")
	}
}

func TestPagesAndTitles(t *testing.T) {
	docs := make([]article, 32)
	byID := map[string]article{}
	var hits []hit
	for i := range docs {
		a := generate(i)
		docs[i] = a
		byID[a.ID] = a
		hits = append(hits, hit{a.ID, 1, 50, a.Title})
	}
	q := questions(docs)[1]
	previous := hits[:10]
	page := hits[10:20]
	if _, err := q.check(byID, page, previous, true, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func([]hit){
		func(p []hit) { p[0].Version++ },
		func(p []hit) { p[0].Score++ },
		func(p []hit) { p[0].Title = "unrelated" },
		func(p []hit) { p[0] = previous[0] },
		func(p []hit) { p[0] = p[1] },
		func(p []hit) { p[0], p[1] = p[1], p[0] },
	} {
		p := slices.Clone(page)
		bad(p)
		if _, err := q.check(byID, p, previous, true, true); err == nil || digest(p) == digest(page) {
			t.Fatal("undetected page corruption")
		}
	}
}

func TestReportIncludesFailedAttemptsAndPacing(t *testing.T) {
	var results []sample
	for i := 1; i <= 100; i++ {
		results = append(results, sample{rpcs: 1, docs: 32, duration: time.Duration(i) * time.Millisecond})
	}
	results[99].rpcs = 4
	results[99].rpcErr = errors.New("unavailable")
	results[98].err = errors.New("incorrect result")
	s := summarize("example", 1, results, 10*time.Second, 2*time.Second)
	if s.RPCs != 103 || s.Errors != 2 || s.RPCErrors != 1 || s.FirstError == "" || s.Operations != 100 || s.Documents != 98*32 ||
		s.P50 != 50 || s.P95 != 95 || s.P99 != 99 || s.Ops != 12.25 || s.WallOps != 9.8 || s.Pacing != 2000 {
		t.Fatalf("%+v", s)
	}
}

func TestConcurrentDigestUsesInputOrder(t *testing.T) {
	run := func(i int) sample {
		return sample{rpcs: 1, sum: digest(strconv.Itoa(i)), duration: time.Millisecond, hits: 1, judged: true, ndcg: 1}
	}
	var a, b report
	a.measure("workload", 100, 1, 0, run)
	b.measure("workload", 100, 4, 0, run)
	if a.ResultsSHA != b.ResultsSHA || b.RPCs != 100 || b.Stages[0].NDCG != 1 || b.Stages[0].Precision != .1 {
		t.Fatal(b)
	}
}
