package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

func TestOnlyLongRunningRolesAcceptGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, role := range []string{"searchlight-init", "searchlight-rebuild", "searchlight-maintain"} {
		t.Setenv("SEARCHLIGHT_MAINTAIN_ONCE", "true")
		for _, err := range []error{nil, context.Canceled} {
			if !errors.Is(commandResult(ctx, role, err), context.Canceled) {
				t.Fatalf("%s reported successful completion", role)
			}
		}
	}
	t.Setenv("SEARCHLIGHT_MAINTAIN_ONCE", "false")
	if err := maintain(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	errOperational := errors.New("operational error")
	for _, role := range []string{"searchlight", "searchlight-maintain"} {
		if err := commandResult(ctx, role, nil); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(commandResult(ctx, role, errOperational), errOperational) {
			t.Fatal("shutdown suppressed an operational error")
		}
	}
}

func TestRebuildRequiresDistinctExplicitHistories(t *testing.T) {
	source := direct.Index{Name: "articles", Keyspace: "old", Epoch: strings.Repeat("a", 32), Fields: []string{"body"}}
	target := direct.Index{Name: "articles", Keyspace: "new", Epoch: strings.Repeat("b", 32), Fields: []string{"body"}}
	for _, test := range []struct {
		name   string
		change func(*direct.Index, *direct.Index)
	}{
		{"valid", nil},
		{"unbound source", func(s, d *direct.Index) { s.Epoch = "" }},
		{"unbound target", func(s, d *direct.Index) { d.Epoch = "" }},
		{"same epoch", func(s, d *direct.Index) { d.Epoch = s.Epoch }},
		{"invalid source", func(s, d *direct.Index) { s.Epoch = "abc" }},
		{"invalid target", func(s, d *direct.Index) { d.Epoch = strings.Repeat("B", 32) }},
		{"same Keyspace", func(s, d *direct.Index) { d.Keyspace = s.Keyspace }},
		{"different index", func(s, d *direct.Index) { s.Name = "other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, d := source, target
			if test.change != nil {
				test.change(&s, &d)
			}
			body, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("SEARCHLIGHT_REBUILD_SOURCE", string(body))
			if _, err := rebuildSource(d); (err != nil) != (test.change != nil) {
				t.Fatalf("unexpected validation result %v", err)
			}
		})
	}
}
