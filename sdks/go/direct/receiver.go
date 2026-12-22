package direct

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	"connectrpc.com/connect"
	hitch "github.com/anaregdesign/hitch/sdk"
)

// watch owns one allocation at a time, including when it is empty.
// Joining before replacement fences the completion of old in-flight tasks:
// they may finish a local pass but cannot ACK on a newer session.
func (m *Maintenance) watch(ctx context.Context, d *dispatcher) error {
	ctx, stop := context.WithCancel(ctx)
	var positions []hitch.AssignmentPosition
	var feeds []*subscription
	for _, ns := range slices.Sorted(maps.Keys(m.feeds)) {
		f := m.feeds[ns]
		positions = append(positions, f.position)
		feeds = append(feeds, f)
	}
	watch, err := m.client.WatchAssignments(ctx, positions)
	if err != nil {
		stop()
		return err
	}
	updates := make(chan *hitch.AssignmentSnapshot)
	ended := make(chan error, 1)
	go func() {
		for {
			next, err := watch.Receive()
			if err != nil {
				ended <- err
				return
			}
			select {
			case updates <- next:
			case <-ctx.Done():
				ended <- ctx.Err()
				return
			}
		}
	}()
	var done chan error
	var revoke context.CancelFunc
	join := func() {
		if done != nil {
			revoke()
			<-done
			done = nil
		}
	}
	defer func() {
		stop()
		join()
		watch.Close()
		if ended != nil {
			<-ended
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			ended = nil
			return err
		case err := <-done:
			revoke()
			done = nil
			return err
		case s := <-updates:
			join()
			if len(s.Assigned) == 0 {
				continue
			}
			done, revoke = m.startAllocation(ctx, d, feeds, s.Assigned)
		}
	}
}

func (m *Maintenance) startAllocation(ctx context.Context, d *dispatcher, feeds []*subscription, assigned []int) (chan error, context.CancelFunc) {
	session, revoke := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { err := m.receive(session, d, feeds, assigned); revoke(); done <- err }()
	return done, revoke
}

func (m *Maintenance) inspect(ctx context.Context, p []hitch.AssignmentPosition) ([]hitch.AssignmentResult, error) {
	m.inspections.Add(1)
	r, err := m.client.InspectMany(ctx, p)
	if err != nil {
		return nil, err
	}
	for i, v := range r {
		if v.Err != nil {
			return nil, v.Err
		}
		state, pin := v.State, p[i].Subscription
		if !v.Confirmed || state == nil || state.Partitions != 1 || state.GetPolicy().GetProtected() ||
			state.RoutingRevision != pin.RoutingRevision || !bytes.Equal(state.Incarnation, pin.ClusterIncarnation) {
			return nil, errMarker
		}
	}
	return r, nil
}

func expired(s *hitch.ClusterInspectResponse) bool {
	return s.OffsetExpired || s.NextOffset < s.OldestOffset
}

func (m *Maintenance) receive(ctx context.Context, d *dispatcher, feeds []*subscription, assigned []int) error {
	positions := make([]hitch.AssignmentPosition, len(assigned))
	for i, j := range assigned {
		positions[i] = feeds[j].position
	}
	states, err := m.inspect(ctx, positions)
	if err != nil {
		return err
	}
	var active []*subscription
	var members []hitch.SubscriptionMember
	for i, j := range assigned {
		state := states[i].State
		if expired(state) {
			d.expired(feeds[j])
			continue
		}
		sub := positions[i].Subscription
		sub.Generation, sub.ExpectedAssignmentEpoch = state.Generation, &state.Epoch
		active = append(active, feeds[j])
		members = append(members, hitch.SubscriptionMember{Keyspace: positions[i].Keyspace, Subscription: sub, MaxEvents: 8, MaxBytes: 128 << 10})
	}
	if len(members) == 0 {
		<-ctx.Done()
		return ctx.Err()
	}
	m.opens.Add(1)
	set, err := m.client.SubscribeMany(ctx, members, hitch.SubscriptionLimits{MaxEvents: 512, MaxInFlight: 64, MaxBytes: receiverBytes})
	if err != nil {
		return err
	}
	// On cancellation retire queued ranges before opening another set.
	// Claimed tasks are bounded by the Worker budget and check their context.
	defer func() {
		for _, f := range active {
			for _, target := range f.targets {
				if pending := d.jobs[target.name].pending.Swap(nil); pending != nil {
					d.report(pending.finish(false))
				}
			}
		}
		set.Close()
	}()
	for {
		frame, err := set.Receive()
		if errors.Is(err, io.EOF) {
			<-ctx.Done()
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		feed, sub := active[frame.Index], members[frame.Index].Subscription
		if errors.Is(frame.Err, hitch.ErrOffsetExpired) || frame.Delivery.GetOffsetExpired() {
			frame.Release()
			d.expired(feed)
			continue
		}
		if frame.Err != nil {
			if connect.CodeOf(frame.Err) != connect.CodeAborted {
				return frame.Err
			}
			r, err := m.inspect(ctx, []hitch.AssignmentPosition{feed.position})
			if err != nil {
				return err
			}
			state := r[0].State
			if expired(state) {
				d.expired(feed)
				continue
			}
			if state.Generation != sub.Generation {
				return frame.Err
			}
			if err := set.Refresh(frame.Index, state.Epoch); err != nil {
				return err
			}
			continue
		}
		body := frame.Delivery
		if body == nil || body.AssignmentEpoch == 0 || !bytes.Equal(body.Incarnation, sub.ClusterIncarnation) {
			frame.Release()
			return errMarker
		}
		epoch := body.AssignmentEpoch
		sub.ExpectedAssignmentEpoch = &epoch
		feed.observed.Store(&hitch.AssignmentPosition{Keyspace: feed.position.Keyspace, Subscription: sub})
		d.recovered = true
		if len(body.Events) == 0 {
			frame.Release()
			continue
		}
		err = d.dispatch(ctx, feed, frame, func(ackCtx context.Context, token []byte) error {
			_, e := feed.space.Ack(ackCtx, sub, token)
			return e
		})
		if err != nil {
			d.report(err)
		}
	}
}

// ReleaseAssignments conditionally relinquishes only epochs observed on
// actual frames. Call after joining the shared pool, before closing Hitch.
func (m *Maintenance) ReleaseAssignments(ctx context.Context) error {
	if p := m.pool.Load(); p != nil {
		select {
		case <-p.Done():
		default:
			return errActive
		}
	}
	var observed []hitch.AssignmentPosition
	for _, feed := range m.feeds {
		if pin := feed.observed.Load(); pin != nil {
			observed = append(observed, *pin)
		}
	}
	if len(observed) == 0 {
		return nil
	}
	checked, err := m.inspect(ctx, observed)
	if err != nil {
		return err
	}
	var release []hitch.AssignmentPosition
	for i, r := range checked {
		if owns(observed[i].Subscription, r.State) {
			release = append(release, observed[i])
		}
	}
	if len(release) == 0 {
		return nil
	}
	results, err := m.client.ReleaseAssignments(ctx, release)
	if err != nil {
		return err
	}
	var uncertain []hitch.AssignmentPosition
	for i, r := range results {
		if !r.Confirmed {
			uncertain = append(uncertain, release[i])
		}
	}
	if len(uncertain) == 0 {
		return nil
	}
	checked, err = m.inspect(ctx, uncertain)
	if err != nil {
		return err
	}
	for i, r := range checked {
		if owns(uncertain[i].Subscription, r.State) {
			return errors.New("maintenance assignment release unconfirmed")
		}
	}
	return nil
}

func owns(pin hitch.Subscription, state *hitch.ClusterInspectResponse) bool {
	return state.Owner == pin.Consumer && state.Generation == pin.Generation &&
		pin.ExpectedAssignmentEpoch != nil && state.Epoch == *pin.ExpectedAssignmentEpoch &&
		state.RoutingRevision == pin.RoutingRevision && bytes.Equal(state.Incarnation, pin.ClusterIncarnation)
}
