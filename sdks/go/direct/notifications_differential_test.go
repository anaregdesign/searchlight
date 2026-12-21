//go:build leandiff

package direct

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLeanMaintenance(t *testing.T) {
	f, err := os.Open(os.Getenv("SEARCHLIGHT_MAINTENANCE_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	origin := time.Now()
	at := func(ms int) time.Time { return origin.Add(time.Duration(ms) * time.Millisecond) }
	count := 0
	s := bufio.NewScanner(f)
	for s.Scan() {
		if strings.HasPrefix(s.Text(), "stage ") {
			continue
		}
		var enabled, ok, ready bool
		var trace string
		var now, floor, due int
		n, err := fmt.Sscan(s.Text(), &enabled, &ok, &trace, &now, &floor, &due, &ready)
		if err != nil || n != 7 || len(trace) == 0 || trace[0] != 's' {
			t.Fatal(s.Text(), err)
		}
		plans := map[string]*work{"0": {plan: finish(at(17), enabled, ok)}, "1": {}}
		for _, src := range trace[1:] {
			schedule(plans, request{name: string(src)})
		}
		p := plans["0"]
		if !p.earliest.Equal(at(floor)) || !p.due.Equal(at(due)) || p.ready(at(now)) != ready {
			t.Fatalf("%s, got %v", s.Text(), p.plan)
		}
		count++
	}
	if s.Err() != nil || count != 168 {
		t.Fatal(s.Err(), count)
	}
}
