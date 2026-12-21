package app

import (
	"context"
	"errors"
	"testing"

	"github.com/anaregdesign/searchlight/server/internal/config"
)

func TestOnlyLongRunningRolesAcceptGracefulShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, role := range []string{"searchlight-init", "searchlight-rebuild", "searchlight-maintain"} {
		cfg := config.Config{Command: role, MaintainOnce: true}
		for _, err := range []error{nil, context.Canceled} {
			if !errors.Is(commandResult(ctx, cfg, err), context.Canceled) {
				t.Fatalf("%s reported successful completion", role)
			}
		}
	}
	if err := maintain(ctx, nil, config.Config{Command: config.Maintain}); err != nil {
		t.Fatal(err)
	}
	errOperational := errors.New("operational error")
	for _, role := range []string{"searchlight", "searchlight-maintain"} {
		cfg := config.Config{Command: role}
		if err := commandResult(ctx, cfg, nil); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(commandResult(ctx, cfg, errOperational), errOperational) {
			t.Fatal("shutdown suppressed an operational error")
		}
	}
}
