package api

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"
)

func TestHandlerCode(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "ok"},
		{fmt.Errorf("wrapped: %w", context.Canceled), "canceled"},
		{fmt.Errorf("wrapped: %w", context.DeadlineExceeded), "deadline_exceeded"},
		{connect.NewError(connect.CodeAborted, context.DeadlineExceeded), "aborted"},
		{connect.NewError(connect.Code(777), context.Canceled), "unknown"},
		{fmt.Errorf("private details"), "unknown"},
	} {
		if got := handlerCode(tc.err); got != tc.want {
			t.Errorf("handlerCode(%v) = %s, want %s", tc.err, got, tc.want)
		}
	}
}
