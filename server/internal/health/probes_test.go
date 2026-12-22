package health

import (
	"bufio"
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	_ "embed"
)

//go:embed testdata/probes.txt
var cases string

func TestPrivateProbes(t *testing.T) {
	rows := bufio.NewScanner(strings.NewReader(cases))
	n := 0
	for rows.Scan() {
		var verb, path string
		var drain, passed bool
		var want int
		if _, err := fmt.Sscan(rows.Text(), &verb, &path, &drain, &passed, &want); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		if drain {
			cancel()
		}
		calls := 0
		p := &probes{ctx: ctx, check: func(context.Context) bool { calls++; return passed }}
		w := httptest.NewRecorder()
		p.ServeHTTP(w, httptest.NewRequest(verb, path, nil))
		cancel()
		if w.Code != want || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" || (want == 405 && w.Header().Get("Allow") != "GET, HEAD") {
			t.Fatalf("%s: got %d %v body=%q", rows.Text(), w.Code, w.Header(), w.Body.String())
		}
		if (calls == 1) != (path == "/readyz" && !drain && want != 405) {
			t.Fatalf("%s: calls=%d", rows.Text(), calls)
		}
		n++
	}
	if rows.Err() != nil || n != 60 {
		t.Fatalf("read %d cases: %v", n, rows.Err())
	}
}

func TestCheckLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, drain := context.WithCancel(t.Context())
		defer drain()
		calls := 0
		unblock := make(chan struct{})
		p := &probes{ctx: ctx, check: func(context.Context) bool {
			calls++
			if calls == 1 {
				<-unblock
			}
			return true
		}}
		canceled, cancel := context.WithCancel(ctx)
		defer cancel()
		done := make(chan bool, 2)
		go func() { done <- p.ready(canceled) }()
		synctest.Wait()
		go func() { done <- p.ready(ctx) }()
		synctest.Wait()
		cancel()
		if <-done {
			t.Fatal("canceled caller ready")
		}
		time.Sleep(2 * time.Second)
		if <-done || p.ready(ctx) || calls != 1 {
			t.Fatal("late or concurrent check admitted")
		}
		close(unblock)
		synctest.Wait()
		time.Sleep(time.Second - time.Nanosecond)
		if p.ready(ctx) {
			t.Fatal("late success reused")
		}
		time.Sleep(time.Nanosecond)
		if !p.ready(ctx) || !p.ready(ctx) || calls != 2 {
			t.Fatal("failed recovery or duplicate check")
		}
		drain()
		if p.ready(ctx) {
			t.Fatal("cached success during drain")
		}
	})
}
