// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package sources tracks which sources hold which elements of a topology.
//
// A component that gets its topology from several sources (two route
// reflectors, a Service Layer feed and the platform's feed) keeps, per source,
// the set of elements that source has sent. An element exists while at least
// one source holds it. A source's Start marks everything it holds; its End
// removes what it did not send again since. A source whose session is lost
// keeps its elements for a hold-down, so a reconnect does not flap the
// topology. Where sources disagree about one element, the kind of source
// decides by priority, and among sources of one kind the most recent change
// wins. See docs/archive/proposals/topology-feeds.md, section 2, and
// docs/archive/proposals/service-layer-feed.md, package 1.
//
// The package knows nothing about topology: keys and values are opaque, and
// the owner says when two values are equal. A Tracker is not safe for
// concurrent use and starts no goroutines or timers. The owner calls it from
// one goroutine, and tells it the time through the clock it was given by
// calling Advance, which is where hold-downs expire.
package sources
