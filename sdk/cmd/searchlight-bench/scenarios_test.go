package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestScenarioFlags(t *testing.T) {
	r, err := parseOptions(nil)
	if err != nil || r.Scenario != "transit" || r.Documents != 512 || r.Samples != 40 || r.Projection {
		t.Fatal(r, err)
	}
	for _, name := range []string{"transit", "catalog", "manuals", "support"} {
		r, err := parseOptions([]string{"-scenario=" + name, "-documents=32", "-samples=1", "-projection"})
		if err != nil || r.SchemaVersion != 1 || r.WorkloadVersion != 1 || r.Scenario != name || r.Samples != 1 || r.Documents != 32 || !r.Projection {
			t.Fatal(r, err)
		}
	}
	for _, args := range [][]string{{"-scenario=unknown"}, {"-scenario=manuals", "-documents=8193"}, {"-samples=0"}, {"-documents=31"}, {"extra"}} {
		if _, err := parseOptions(args); err == nil {
			t.Fatal("unexpectedly accepted", args)
		}
	}
}

func TestStableGenerators(t *testing.T) {
	var transit []article
	for i := range 512 {
		transit = append(transit, generate(i))
	}
	if got := corpusDigest(transit); got != digest(transit) || got != "ab87a8244e5d26056e195160a425beda80c83ae57a9d71ab6f28acfc432103ca" {
		t.Fatal("changed transit benchmark", got)
	}
	for _, n := range []int{32, 73, 512} {
		draw := order(n)
		if !slices.Equal(draw, order(n)) || slices.IsSorted(draw) {
			t.Fatal("unstable or sequential draw")
		}
		slices.Sort(draw)
		for i, j := range draw {
			if i != j {
				t.Fatal("missing document", i)
			}
		}
	}
}

func TestCatalogRankingAndLargerPage(t *testing.T) {
	var docs []article
	inventory := map[string]article{}
	var page []hit
	for i := range 32 {
		d := product(i)
		docs = append(docs, d)
		inventory[d.ID] = d
		if len(page) < 20 {
			page = append(page, hit{d.ID, 1, 99, d.Title})
		}
	}
	groups, attrs, titles := catalogQueries(docs)
	for i, expected := range []int{16, 8, 4, 4} {
		if len(groups[i].grades) != expected || len(titles[i].grades) != 32 {
			t.Fatal(groups[i], titles[i])
		}
		for _, a := range docs {
			all := strings.ToLower(a.Title + " " + a.Body)
			grade := 0
			for _, term := range strings.Fields(attrs[i].text) {
				if strings.Contains(all, term) {
					grade++
				}
			}
			if grade != attrs[i].grades[a.ID] {
				t.Fatal(a.ID, attrs[i].text, grade)
			}
		}
	}
	q := titles[0]
	ndcg, err := q.check(inventory, page, nil, true, true)
	if err != nil || !(ndcg > 0 && ndcg < 1) {
		t.Fatal(ndcg, err)
	}
	s := summarize("catalog_titles", 1, []sample{{hits: 20, judged: true, ndcg: ndcg}}, time.Second, 0)
	if s.Hits != 20 || s.Precision != 1 {
		t.Fatal(s)
	}
	page[19].Title = "stale"
	if _, err = q.check(inventory, page, nil, true, true); err == nil {
		t.Fatal("tail title unchecked")
	}
}

func TestManualSizeAndPhraseGroups(t *testing.T) {
	var counts [4]int
	total := 0
	for i := range 1024 {
		a := manual(i)
		total += len(a.Body)
		if len(a.Body) < 9<<10 || len(a.Body) > 16<<10 || !strings.Contains(a.Body, fmt.Sprintf("Fault%08d. Protocol%06d 検査 手順", i, a.Topic)) {
			t.Fatal(i, len(a.Body))
		}
		if i < 22 {
			counts[a.Topic]++
		}
		// Bound this generator's token count by counting every non-ASCII
		// rune separately plus each maximal ASCII alphanumeric sequence.
		n := 0
		word := false
		for _, c := range a.Title + " " + a.Body {
			next := c <= unicode.MaxASCII && (unicode.IsDigit(c) || unicode.IsLetter(c))
			if c > unicode.MaxASCII || (next && !word) {
				n++
			}
			word = next
		}
		if n > 8192 {
			t.Fatal(i, n)
		}
	}
	if counts != [4]int{1, 3, 7, 11} || total <= 8<<20 {
		t.Fatal(counts, total)
	}
	t.Logf("manual bytes across 1024 bodies: %d", total)
}

func TestSupportHandover(t *testing.T) {
	active := ticket(1)
	for i := 1; i <= 35; i++ {
		old, next := escalation(i-1), escalation(i)
		if active != old || old.ID == next.ID || old.Body == next.Body || len(old.Body) != len(next.Body) {
			t.Fatal(i, active, old, next)
		}
		previous, current := incident(i-1), incident(i)
		if previous.ID != current.ID || previous.Body == current.Body || len(previous.Body) != len(current.Body) {
			t.Fatal(i, previous, current)
		}
		active = next
	}
	for i := 2; i < 32; i++ {
		a := ticket(i)
		if !strings.Contains(a.Title, a.ID) || !strings.Contains(a.Title, issues[i%len(issues)]) {
			t.Fatal(a)
		}
	}
}
