package main

import (
	"fmt"
	"sync"
	"time"

	"github.com/anaregdesign/searchlight/sdks/go"
)

// Equal-length status revisions and alternating escalation tickets keep N,
// total document length and the stable readers' term statistics unchanged.
// A concurrent lookup may observe either publication without score drift.
func incident(round int) article {
	return article{ID: "incident", Title: "Service incident tracking",
		Body: fmt.Sprintf("Current investigation code incident%08d. Engineers have updated the status page.", round)}
}

func escalation(round int) article {
	return article{ID: fmt.Sprintf("queue%d", round%2), Title: "Escalation handover",
		Body: fmt.Sprintf("Active routing label queue%08d. The next shift owns this request.", round)}
}

var issues = []string{"refund", "activation", "password", "shipping", "invoice", "delivery"}

func ticket(i int) article {
	if i == 0 {
		return incident(0)
	}
	if i == 1 {
		return escalation(0)
	}
	id := fmt.Sprintf("case%08d", i)
	return article{ID: id, Topic: i, Title: fmt.Sprintf("Customer %s request · %s", issues[i%len(issues)], id),
		Body: []string{"Please confirm the revised date by email.", "La demande est en cours de traitement.", "受付番号を添えてお問い合わせください。"}[i%3]}
}

func (b *runner) confirm(round int) sample {
	version := uint64(round + 1)
	start := time.Now()
	newCode := exact(fmt.Sprintf("incident%08d", round), "incident", version)
	oldCode := question{name: "old", text: fmt.Sprintf("incident%08d", round-1), mode: sdk.All, limit: 1}
	retired := question{name: "retired", text: fmt.Sprintf("queue%08d", round-1), mode: sdk.All, limit: 1}
	checks := []sample{
		b.verify(incident(round), version, false),
		b.verify(escalation(round-1), version, true),
		b.lookup(newCode, false),
		b.lookup(oldCode, false),
		b.lookup(retired, false),
	}
	x := sample{duration: time.Since(start), judged: true, ndcg: checks[2].ndcg}
	var sums []string
	for _, c := range checks {
		x.rpcs += c.rpcs
		x.hits += c.hits
		if c.rpcErr != nil {
			x.rpcErrors++
			x.err = c.rpcErr
		}
		if c.err != nil {
			x.err = c.err
		}
		sums = append(sums, c.sum)
	}
	x.sum = digest(sums)
	return x
}

func (r *report) support(b *runner, docs []article) {
	draw := order(len(docs) - 2)
	live := make([]sample, 0, 4*r.Samples)
	confirmed := make([]sample, 0, r.Samples)
	var elapsed, checks, paused time.Duration
	for i := 1; i <= r.Samples; i++ {
		version := uint64(i + 1)
		changes := []*sdk.Change{incident(i).put(version), sdk.Delete(escalation(i-1).ID, version), escalation(i).put(version)}
		var results [4]sample
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Go(func() { <-start; results[0] = b.write(changes) })
		for j := range 3 {
			a := docs[2+draw[(3*(i-1)+j)%len(draw)]]
			q := exact(issues[a.Topic%len(issues)]+" "+a.ID, a.ID, 1)
			wg.Go(func() { <-start; results[j+1] = b.search(q, false, false, false) })
		}
		t := time.Now()
		close(start)
		wg.Wait()
		elapsed += time.Since(t)
		live = append(live, results[:]...)
		if results[0].rpcErr != nil {
			break
		}
		check := b.confirm(i)
		checks += check.duration
		confirmed = append(confirmed, check)
		if i%8 == 0 || i == r.Samples {
			t = time.Now()
			time.Sleep(1250 * time.Millisecond)
			paused += time.Since(t)
		}
	}
	r.record(summarize("live_updates", 4, live, elapsed+paused, paused))
	if len(confirmed) > 0 {
		r.record(summarize("verify_updates", 1, confirmed, checks, 0))
	}
}
