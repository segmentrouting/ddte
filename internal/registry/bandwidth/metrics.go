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
