// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import "sync"

// Metrics counts what the bandwidth registry does. The counters only grow. A
// request is counted once it has finished, so a request that failed to commit
// leaves no trace here. Snapshot reads them.
//
// The project has no metrics exporter yet (OpenTelemetry is the chosen stack,
// and not yet a dependency), so these are plain counters for an exporter to
// read; their names are provisional.
type Metrics struct {
	mu                 sync.Mutex
	requests           map[string]uint64 // by method
	admissions         map[string]uint64 // by method
	refusals           map[string]uint64 // by reason, one per refused request per link reason
	preemptions        uint64            // reservations preempted
	capacityChanges    map[string]uint64 // by reporting agent
	oversubscribedSeen uint64            // links a capacity report left holding more than its capacity

	watchers            int64  // streams connected now, both kinds
	watchersDropped     uint64 // streams closed because they fell behind
	messagesSent        uint64 // WatchAvailable messages
	eventsStreamed      uint64 // WatchPreemptions messages
	reservationsExpired uint64 // released because their end_time passed
	eventsPruned        uint64 // reservation_events rows deleted after the retention
}

// Snapshot is a copy of the counters.
type Snapshot struct {
	// Requests counts calls by method (Reserve, Resize, Move, Release, Confirm).
	Requests map[string]uint64
	// Admissions counts requests that changed or confirmed a reservation, by
	// method.
	Admissions map[string]uint64
	// Refusals counts refused requests by the reason a link gave: no_capacity,
	// oversubscribed or capacity. A request refused on several links for
	// different reasons counts under each.
	Refusals map[string]uint64
	// Preemptions counts reservations released because a stronger request
	// needed their bandwidth.
	Preemptions uint64
	// CapacityChanges counts changes of a link's capacity, by the agent that
	// reported the new value.
	CapacityChanges map[string]uint64
	// OversubscribedLinks counts the times a capacity report left a link
	// holding more than its capacity.
	OversubscribedLinks uint64
	// Watchers is the number of WatchAvailable and WatchPreemptions streams
	// connected now.
	Watchers int64
	// WatchersDropped counts streams closed because they fell behind.
	WatchersDropped uint64
	// MessagesSent counts WatchAvailable messages, snapshots included.
	MessagesSent uint64
	// EventsStreamed counts WatchPreemptions messages, one per event and
	// subscriber.
	EventsStreamed uint64
	// ReservationsExpired counts reservations released because their end_time
	// passed.
	ReservationsExpired uint64
	// EventsPruned counts reservation_events rows deleted after the retention.
	EventsPruned uint64
}

// NewMetrics returns zeroed counters.
func NewMetrics() *Metrics {
	return &Metrics{
		requests: map[string]uint64{}, admissions: map[string]uint64{},
		refusals: map[string]uint64{}, capacityChanges: map[string]uint64{},
	}
}

// Snapshot returns a copy of the counters.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := func(in map[string]uint64) map[string]uint64 {
		out := make(map[string]uint64, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	return Snapshot{
		Requests: cp(m.requests), Admissions: cp(m.admissions), Refusals: cp(m.refusals),
		Preemptions: m.preemptions, CapacityChanges: cp(m.capacityChanges),
		OversubscribedLinks: m.oversubscribedSeen,
		Watchers:            m.watchers, WatchersDropped: m.watchersDropped, MessagesSent: m.messagesSent,
		EventsStreamed: m.eventsStreamed, ReservationsExpired: m.reservationsExpired, EventsPruned: m.eventsPruned,
	}
}

// outcome is what one finished request adds to the counters.
type outcome struct {
	method          string
	admitted        bool
	refusalReasons  []string
	preemptions     int
	capacityChanges int
	agent           string
	oversubscribed  int
	// events are the reservations the transaction released without the
	// holder asking, published after it commits.
	events []event
}

func (m *Metrics) record(o outcome) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.requests[o.method]++
	if o.admitted {
		m.admissions[o.method]++
	}
	for _, r := range o.refusalReasons {
		m.refusals[r]++
	}
	m.preemptions += uint64(o.preemptions)
	if o.capacityChanges > 0 {
		m.capacityChanges[o.agent] += uint64(o.capacityChanges)
	}
	m.oversubscribedSeen += uint64(o.oversubscribed)
}

func (m *Metrics) watcherJoined() { m.mu.Lock(); m.watchers++; m.mu.Unlock() }
func (m *Metrics) watcherLeft()   { m.mu.Lock(); m.watchers--; m.mu.Unlock() }
func (m *Metrics) watcherDropped() {
	m.mu.Lock()
	m.watchersDropped++
	m.mu.Unlock()
}
func (m *Metrics) watchersDroppedN(n int) {
	m.mu.Lock()
	m.watchersDropped += uint64(n)
	m.mu.Unlock()
}
func (m *Metrics) messageSent()   { m.mu.Lock(); m.messagesSent++; m.mu.Unlock() }
func (m *Metrics) eventStreamed() { m.mu.Lock(); m.eventsStreamed++; m.mu.Unlock() }
func (m *Metrics) expired(n int) {
	m.mu.Lock()
	m.reservationsExpired += uint64(n)
	m.mu.Unlock()
}
func (m *Metrics) pruned(n int) {
	m.mu.Lock()
	m.eventsPruned += uint64(n)
	m.mu.Unlock()
}

// preempted counts reservations released by the sweep because a link's
// capacity stayed below what was held; requests count theirs in record.
func (m *Metrics) preempted(n int) {
	m.mu.Lock()
	m.preemptions += uint64(n)
	m.mu.Unlock()
}
