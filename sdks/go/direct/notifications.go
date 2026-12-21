package direct

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

type request struct {
	name string
	err  error
	done chan bool
}

type subscription func(context.Context, func() bool) error

// Request one pass per delivered range. Cancellation must also interrupt a
// sender waiting for its turn or a reader waiting for the pass to finish.
func watch(ctx context.Context, feed subscription, name string, out chan<- request) {
	pass := func(err error) bool {
		r := request{name, err, make(chan bool, 1)}
		select {
		case out <- r:
		case <-ctx.Done():
			return false
		}
		select {
		case ok := <-r.done:
			return ok
		case <-ctx.Done():
			return false
		}
	}
	backoff := time.Second
	for ctx.Err() == nil {
		err := feed(ctx, func() bool {
			// A live delivery ends any prior reconnect backoff.
			backoff = time.Second
			return pass(nil)
		})
		if ctx.Err() != nil {
			return
		}
		// Expired Group offsets cannot be reset by an ordinary subscriber.
		// Re-read authoritative heads and stages even if no event is available.
		if !errors.Is(err, errPass) {
			pass(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
			backoff = min(8*time.Second, 2*backoff)
		}
	}
}

var errPass = errors.New("maintenance pass failed")

func newSubscription(space *hitch.Keyspace) subscription {
	consumer := "searchlight-" + rand.Text()
	return func(ctx context.Context, pass func() bool) error {
		sub := hitch.Subscription{TopicID: store.MaintenanceTopic, Group: "searchlight-maintain", Consumer: consumer}
		state, err := space.Inspect(ctx, sub)
		if err != nil {
			return err
		}
		if state.OffsetExpired || state.NextOffset < state.OldestOffset {
			return hitch.ErrOffsetExpired
		}
		sub.ClusterIncarnation, sub.Generation = state.Incarnation, state.Generation
		stream, err := space.Subscribe(ctx, sub, nil, 128, 128<<10)
		if err != nil {
			return err
		}
		defer stream.Close()
		return consume(ctx, stream.Receive, pass, func(token []byte) error {
			_, err := space.Ack(ctx, sub, token)
			return err
		})
	}
}

func consume(ctx context.Context, receive func() (*hitch.Delivery, error), pass func() bool, ack func([]byte) error) error {
	for ctx.Err() == nil {
		d, err := receive()
		if err != nil {
			return err
		}
		if len(d.Events) == 0 {
			continue
		}
		if !pass() {
			return errPass
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ack(d.AckToken); err != nil {
			return err
		}
	}
	return ctx.Err()
}
