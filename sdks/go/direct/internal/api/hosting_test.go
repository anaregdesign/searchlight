//go:build leandiff

package api

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect"
	rpc "github.com/anaregdesign/searchlight/pb/searchlight/v1/searchlightv1connect"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func TestLeanHostingRuntime(t *testing.T) {
	data, err := os.ReadFile(os.Getenv("SEARCHLIGHT_HOSTING_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	var probes, traces int
	seen := map[string]bool{}
	for _, row := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if seen[row] {
			t.Fatal("duplicate case", row)
		}
		seen[row] = true
		f := strings.Fields(row)
		switch f[0] {
		case "probe":
			probes++
			yes := &probeBackend{ready: func(context.Context) error { return nil }}
			last := &probeBackend{ready: func(context.Context) error {
				if f[4] == "false" {
					return index.ErrCorrupt
				}
				return nil
			}}
			h := New(map[string]Binding{"main.articles": {Backend: yes}, "other": {Backend: last}}, [32]byte{}, nil, Defaults())
			n, err := strconv.Atoi(f[1])
			if err != nil || n > cap(h.probes) {
				t.Fatal(row)
			}
			for range n {
				h.probes <- struct{}{}
			}
			ctx, cancel := context.WithCancel(t.Context())
			if f[2] == "true" {
				cancel()
			}
			if f[3] == "true" {
				h.Drain()
			}
			result := h.Ready(ctx)
			cancel()
			if strconv.FormatBool(result) != f[5] || len(h.probes) != n {
				t.Fatal(row)
			}
		case "steps":
			traces++
			limits := Defaults()
			limits.Write, err = strconv.Atoi(f[1])
			if err != nil || len(f) != 6 {
				t.Fatal(row)
			}
			limits.WorkingBytes = 384 << 20
			if limits.Write == 1 {
				limits.WorkingBytes = 768 << 20
			}
			h := newProbeHandler(&probeBackend{}, limits)
			op := h.ops[rpc.SearchlightServiceWriteProcedure]
			var active []func()
			for _, step := range f[2:] {
				switch step[0] {
				case 'r':
					_, release, err := h.admit(t.Context(), "spiffe://test/reader", op)
					if err == nil {
						active = append(active, release)
					} else {
						want := connect.CodeResourceExhausted
						if h.Draining() {
							want = connect.CodeUnavailable
						}
						if connect.CodeOf(err) != want {
							t.Fatal(row, err)
						}
					}
				case 'f':
					if len(active) > 0 {
						active[0]()
						active = active[1:]
					}
				case 'd':
					h.Drain()
				default:
					t.Fatal(row)
				}
				drain := 0
				if h.Draining() {
					drain = 1
				}
				if fmt.Sprintf("%d%d", len(op.pool), drain) != step[1:] || len(op.pool) != len(active) || h.reserved.Load() != int64(len(active))*(384<<20) {
					t.Fatalf("%s diverged at %s", row, step)
				}
			}
			for _, release := range active {
				release()
			}
		default:
			if f[0] != "config" && f[0] != "trust" {
				t.Fatal(row)
			}
		}
	}
	if probes != 24 || traces != 162 {
		t.Fatalf("incomplete probe/admission corpus: %d/%d", probes, traces)
	}
}
