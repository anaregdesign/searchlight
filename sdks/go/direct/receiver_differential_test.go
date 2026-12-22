//go:build leandiff

package direct

import (
	"bufio"
	"context"
	"fmt"
	"github.com/anaregdesign/camp/workerpool"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLeanReceiver(t *testing.T) {
	f, e := os.Open(os.Getenv("SEARCHLIGHT_RECEIVER_TRACES"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	rows := bufio.NewScanner(f)
	count := 0
	for rows.Scan() {
		count++
		row := rows.Text()
		switch strings.Fields(row)[0] {
		case "slots":
			var n, want int
			if _, e := fmt.Sscanf(row, "slots %d %d", &n, &want); e != nil {
				t.Fatal(e)
			}
			p, e := workerpool.New(workerpool.DefaultLimits())
			if e != nil {
				t.Fatal(e)
			}
			m := receiver(n)
			if e = m.RegisterWorkers(p, nil); e != nil {
				t.Fatal(e)
			}
			if p.Stats().Registered-len(m.bindings) != want {
				t.Fatal(row)
			}
		case "range":
			var trace string
			var owner, cancelled, confirm bool
			var completed, names int
			if _, e := fmt.Sscanf(row, "range %s %t %t %d %d %t", &trace, &owner, &cancelled, &completed, &names, &confirm); e != nil {
				t.Fatal(e)
			}
			if trace == "-" {
				trace = ""
			}
			effective, revoke := context.WithCancel(t.Context())
			ctx, cancel := context.WithCancel(effective)
			acked := false
			b, targets, e := testFeed().prepare(ctx, delivery(trace), func(context.Context, []byte) error { acked = true; return nil }, func() {})
			if !owner {
				revoke()
			}
			if cancelled {
				cancel()
			}
			got := 0
			for _, name := range targets {
				id := map[string]int{"main.a": 1, "main.b": 2}[name]
				got = 10*got + id
				_ = b.finish(completed&id != 0)
			}
			cancel()
			revoke()
			if got != names || acked != confirm || (e != nil) != (names == 0) {
				t.Fatal(row, got, acked, e)
			}
		case "gap":
			var ns, want int
			if _, e := fmt.Sscanf(row, "gap %d %d", &ns, &want); e != nil {
				t.Fatal(e)
			}
			feeds := map[int]*subscription{1: testFeed(), 2: {targets: map[uint32]markerTarget{1: {name: "second.a"}}}}
			var actual []int
			feeds[ns].gap(func(name string) {
				actual = append(actual, map[string]int{"main.a": 11, "main.b": 12, "second.a": 21}[name])
			})
			slices.Sort(actual)
			got := 0
			for _, i := range actual {
				got = 100*got + i
			}
			if got != want {
				t.Fatal(row, got)
			}
		default:
			t.Fatal(row)
		}
	}
	if rows.Err() != nil || count != 119 {
		t.Fatal(count, rows.Err())
	}
}
