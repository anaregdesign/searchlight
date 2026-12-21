package direct

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

var (
	errMarker = errors.New("invalid maintenance delivery")
	errPass   = errors.New("maintenance pass failed")
)

type receive func(context.Context) (*hitch.Delivery, func(context.Context, []byte) error, error)
type markerTarget struct {
	name     string
	validate func([]byte, []byte) bool
}
type subscription struct {
	receive receive
	targets map[uint32]markerTarget
	retry   time.Duration
}

// Keep the same Consumer when the pool rotates the stream. Closing a stream
// never relinquishes an assignment or extends an outstanding range.
func newSubscription(space *hitch.Keyspace) *subscription {
	consumer := "searchlight-" + rand.Text()
	return &subscription{targets: make(map[uint32]markerTarget), receive: func(ctx context.Context) (*hitch.Delivery, func(context.Context, []byte) error, error) {
		sub := hitch.Subscription{TopicID: store.MaintenanceTopic, Group: "searchlight-maintain", Consumer: consumer, MaxInFlight: 1}
		state, err := space.Inspect(ctx, sub)
		if err != nil {
			return nil, nil, err
		}
		if state.OffsetExpired || state.NextOffset < state.OldestOffset {
			return nil, nil, hitch.ErrOffsetExpired
		}
		if state.Partitions != 1 || state.GetPolicy().GetProtected() {
			return nil, nil, errMarker
		}
		sub.ClusterIncarnation, sub.Generation = state.Incarnation, state.Generation
		// Bound idle waits, including reconnect. A pending delivery uses the
		// durable position. Never infer completion from an empty frame.
		limit := 350 * time.Millisecond
		if state.NextOffset < state.EndOffset {
			limit = 3 * time.Second
		}
		receiveCtx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		stream, err := space.Subscribe(receiveCtx, sub, nil, 8, 128<<10)
		if err != nil {
			return nil, nil, err
		}
		defer stream.Close()
		for {
			d, err := stream.Receive()
			if err != nil {
				if errors.Is(receiveCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil && state.NextOffset == state.EndOffset {
					return nil, nil, nil
				}
				return nil, nil, err
			}
			if len(d.Events) == 0 {
				continue
			}
			return d, func(ackCtx context.Context, token []byte) error {
				_, err := space.Ack(ackCtx, sub, token)
				return err
			}, nil
		}
	}}
}

// Validate the entire range before scheduling any target. The same opaque
// token is used once, after every distinct target has completed.
func (s *subscription) consume(ctx context.Context, d *hitch.Delivery, pass func(string) error, ack func(context.Context, []byte) error) error {
	if d == nil || len(d.Events) == 0 {
		return nil
	}
	if len(d.AckToken) == 0 || d.OffsetExpired || len(d.Events) > 8 {
		return errMarker
	}
	names := make([]string, 0, len(d.Events))
	seen := map[string]bool{}
	for i, ev := range d.Events {
		pub := ev.GetPublication()
		target, ok := s.targets[store.MarkerHandle(pub.GetKey())]
		if !ok || pub.TopicId != store.MaintenanceTopic || ev.Offset != d.NextOffset+uint64(i) || !target.validate(pub.Key, pub.Payload) {
			return errMarker
		}
		if !seen[target.name] {
			seen[target.name] = true
			names = append(names, target.name)
		}
	}
	for _, name := range names {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := pass(name); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ack(ctx, d.AckToken)
}
