// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// event is a reservation the registry released without the holder asking.
// The transaction that released it writes the row in reservation_events and
// hands the event to the bus after the commit.
type event struct {
	id    int64
	owner ownerKey
	// preempting is the setup priority of the reservation that preempted this
	// one; nil when no reservation did (an expiry, or a capacity cut).
	preempting *uint8
	links      []string
	reason     commonpb.Reason
}

// record writes the event's row, in the caller's transaction, and fills in its
// id. changedBy names who released the reservation.
func (e *event) record(ctx context.Context, tx pgx.Tx, changedBy string, now time.Time) error {
	var pp *int16
	if e.preempting != nil {
		v := int16(*e.preempting)
		pp = &v
	}
	err := tx.QueryRow(ctx, `
		INSERT INTO reservation_events (owner_kind, owner_key, preempting_priority, link_keys, reason, changed_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		e.owner.Kind, e.owner.Key, pp, e.links, int16(e.reason), changedBy, now).Scan(&e.id)
	if err != nil {
		return fmt.Errorf("record a released reservation: %w", err)
	}
	return nil
}

// proto is the event as WatchPreemptions sends it.
func (e event) proto() (*registrypb.WatchPreemptionsResponse, error) {
	o, err := e.owner.owner()
	if err != nil {
		return nil, err
	}
	r := &registrypb.WatchPreemptionsResponse{Owner: o, LinkKeys: e.links, Reason: e.reason}
	if e.preempting != nil {
		p := uint32(*e.preempting)
		r.PreemptingPriority = &p
	}
	return r, nil
}

// eventBus fans released-reservation events out to the WatchPreemptions
// streams. Publishing never blocks: a stream that falls behind is dropped, and
// its agent reconnects and calls Confirm.
//
// Events go from the committing request to the subscribers in memory, after
// the commit. They are not read back from reservation_events, because rows
// become visible in commit order, not id order, and a reader that resumes
// from the highest id it saw can skip a row that commits later with a lower
// one. The table is the durable record; an event lost between the commit and
// the delivery (the process stopping) is what Confirm on reconnect covers.
type eventBus struct {
	max int

	mu     sync.Mutex
	subs   map[*eventSub]struct{}
	closed bool
}

func newEventBus(limit int) *eventBus {
	return &eventBus{max: limit, subs: map[*eventSub]struct{}{}}
}

// eventSub is one WatchPreemptions stream's queue.
type eventSub struct {
	max  int
	wake chan struct{}

	mu      sync.Mutex
	queue   []*registrypb.WatchPreemptionsResponse
	dropped bool
}

// subscribe returns a queue that receives every event published from now on.
func (b *eventBus) subscribe() (*eventSub, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, unavailable("the registry is shutting down")
	}
	s := &eventSub{max: b.max, wake: make(chan struct{}, 1)}
	b.subs[s] = struct{}{}
	return s, nil
}

func (b *eventBus) leave(s *eventSub) {
	b.mu.Lock()
	delete(b.subs, s)
	b.mu.Unlock()
}

// publish queues the events for every subscriber. It returns how many
// subscribers it dropped because their queue was full.
func (b *eventBus) publish(evs []event) (dropped int) {
	if len(evs) == 0 {
		return 0
	}
	msgs := make([]*registrypb.WatchPreemptionsResponse, 0, len(evs))
	for _, e := range evs {
		m, err := e.proto()
		if err != nil {
			continue // an owner key the registry wrote itself cannot fail to read
		}
		msgs = append(msgs, m)
	}
	b.mu.Lock()
	subs := make([]*eventSub, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()
	for _, s := range subs {
		if !s.offer(msgs) {
			dropped++
		}
	}
	return dropped
}

// close ends every subscription; a stream that finds it closed returns cleanly.
func (b *eventBus) close() {
	b.mu.Lock()
	b.closed = true
	subs := make([]*eventSub, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()
	for _, s := range subs {
		s.signal()
	}
}

func (b *eventBus) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// offer queues msgs; it reports false, and marks the stream dropped, if that
// would pass the bound.
func (s *eventSub) offer(msgs []*registrypb.WatchPreemptionsResponse) bool {
	s.mu.Lock()
	if s.dropped {
		s.mu.Unlock()
		return false
	}
	if len(s.queue)+len(msgs) > s.max {
		s.dropped = true
		s.queue = nil
		s.mu.Unlock()
		s.signal()
		return false
	}
	s.queue = append(s.queue, msgs...)
	s.mu.Unlock()
	s.signal()
	return true
}

func (s *eventSub) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// take returns the queued events, and whether the stream was dropped.
func (s *eventSub) take() (msgs []*registrypb.WatchPreemptionsResponse, dropped bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msgs, s.queue = s.queue, nil
	return msgs, s.dropped
}

// WatchPreemptions streams the reservations the registry releases without the
// holder asking: preempted, expired after end_time, or cut by a lasting
// capacity drop. Every subscriber gets every event created after it
// subscribed, and filters for the owners its agent serves.
//
// There is no resume cursor. After any connect or reconnect, an agent calls
// Confirm for the reservations it holds and treats any the registry reports
// missing as released.
func (s *Service) WatchPreemptions(_ *registrypb.WatchPreemptionsRequest, stream registrypb.BandwidthService_WatchPreemptionsServer) error {
	sub, err := s.events.subscribe()
	if err != nil {
		return err
	}
	s.metrics.watcherJoined()
	defer func() {
		s.events.leave(sub)
		s.metrics.watcherLeft()
	}()
	ctx := stream.Context()
	// Headers tell the client the subscription is live. Nothing else says so
	// when there is nothing to send, and a client that confirms its
	// reservations after reconnecting must do it after this point, or a
	// preemption in between is lost.
	if err := stream.SendHeader(nil); err != nil {
		return err
	}
	for {
		msgs, dropped := sub.take()
		if dropped {
			s.log.Warn("a preemption stream fell behind and was dropped; its agent reconnects and confirms")
			return failure(codes.ResourceExhausted, commonpb.Reason_REASON_RESOURCE_EXHAUSTED,
				"the stream fell behind and was closed; reconnect, then call Confirm for the reservations you hold")
		}
		for _, m := range msgs {
			if err := stream.Send(m); err != nil {
				return err
			}
			s.metrics.eventStreamed()
		}
		if len(msgs) > 0 {
			continue
		}
		if s.events.isClosed() {
			return nil
		}
		select {
		case <-sub.wake:
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		}
	}
}

// count is the number of subscribers.
func (b *eventBus) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}
