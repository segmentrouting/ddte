// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package feed is the contract between the TE agent's topology builder and
// the sources that feed it: the platform's topology service today, IOS XR's
// Service Layer (roadmap item 1a, package 4) and a recorded capture (item 24)
// next. It holds only the two interfaces, so a source can implement them
// without importing the agent.
package feed

import (
	"context"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Feed is one source of topology. It delivers a snapshot and then changes to a
// Sink, and the agent's builder runs one feed at a time.
type Feed interface {
	// Name labels the feed in readiness, logs and metrics: "platform",
	// "service-layer", "recorded".
	Name() string
	// Sequenced reports whether the feed numbers its own snapshots and
	// changes, as the platform's topology service does. A feed that does not
	// delivers them with sequence 0, and the builder assigns the agent's own,
	// which is why a client must compare sequence numbers only within one
	// epoch.
	Sequenced() bool
	// Follow delivers the topology to sink until ctx ends, and returns
	// ctx.Err() then. It reconnects, resubscribes and backs off by itself: a
	// failure it can recover from is not returned. It never calls sink from
	// more than one goroutine at a time.
	Follow(ctx context.Context, sink Sink) error
}

// Sink receives a feed's topology. The agent's builder is the one
// implementation; its calls run the agent's path checks, so a feed hands over
// everything it already has in one call rather than one element at a time.
type Sink interface {
	// Sequence is the sequence of the last snapshot or change the sink holds:
	// a Sequenced feed resumes its change stream from it, plus one.
	Sequence() uint64
	// Snapshot replaces everything the sink holds with elements. seq is the
	// feed's sequence for the snapshot, or 0 for a feed that has none. The
	// first call makes the agent ready for this feed.
	Snapshot(seq uint64, elements []*topologypb.Element) error
	// Changes applies changes in order, as one batch. A change of a Sequenced
	// feed carries its sequence; any other carries 0. A batch is the net
	// effect of what the feed has received together, so a link that went
	// down and up inside it is not reported.
	Changes(changes []*topologypb.TopologyChange) error
}

// Detailer is what a feed implements to say what it is doing, which the
// agent shows in its readiness message while it waits for a topology: for
// example which router has refused its login.
type Detailer interface {
	Detail() string
}

// Freezer is implemented by a feed that can lose every one of its sources.
// While it has no live source it keeps the topology it last built (nothing is
// removed, nothing is recomputed) and reports that here, so the agent can say
// so and refuse new path computations.
type Freezer interface {
	// Frozen reports whether the feed is frozen, and since when.
	Frozen() (since time.Time, frozen bool)
}
