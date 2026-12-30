// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed_test

import (
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

// bothLost stops both routers and moves the clock past their hold-downs.
func bothLost(t *testing.T, rig *feedRig, routers map[string]*router) {
	t.Helper()
	for _, n := range []string{"r05", "r06"} {
		routers[n].mem.Stop()
	}
	for _, n := range []string{"r05", "r06"} {
		name := n
		eventually(t, name+" down", func() bool { return rig.routerStatus(name).State == slfeed.StateDown })
	}
	rig.clock.Advance(31 * time.Second)
	eventually(t, "the topology to freeze", func() bool { return rig.feed.Status().Frozen })
}

// With every router lost past its hold-down the topology is held as it was:
// nothing removed, nothing delivered, and the feed says it is frozen.
func TestWhenEveryRouterIsLostTheTopologyFreezes(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, nil)
	rig.waitBaseline()
	eventually(t, "both up", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateUp && rig.routerStatus("r06").State == slfeed.StateUp
	})
	_, before := rig.rec.calls()
	snaps, _ := rig.rec.calls()

	bothLost(t, rig, routers)
	rig.clock.Advance(10 * time.Minute) // no time limit on the freeze
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links while frozen", n, l)
	}
	if s, b := rig.rec.calls(); s != snaps || b != before {
		t.Errorf("the sink was called while frozen: %d snapshots, %d batches", s, b)
	}
	st := rig.feed.Status()
	if !st.Frozen || st.FrozenSeconds < 10*60 {
		t.Errorf("frozen %v for %v s", st.Frozen, st.FrozenSeconds)
	}
	since, frozen := rig.feed.Frozen()
	if !frozen || since.IsZero() {
		t.Errorf("Frozen() = %v, %v", since, frozen)
	}
	for _, n := range []string{"r05", "r06"} {
		if h := rig.routerStatus(n).Held; h != "lost" {
			t.Errorf("%s is %q: its elements must stay while nothing else is live", n, h)
		}
	}
	// Logged once, as a warning, with when.
	if got := strings.Count(rig.log.String(), "the topology is frozen as it is"); got != 1 {
		t.Errorf("the freeze was logged %d times:\n%s", got, rig.log.String())
	}
}

// A router that returns with a link missing sweeps it at its End, once the
// feed is live again, and the one batch carries only what changed.
func TestARouterReturningAfterAFreezeSweepsWhatItLacks(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, nil)
	rig.waitBaseline()
	eventually(t, "both up", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateUp && rig.routerStatus("r06").State == slfeed.StateUp
	})
	bothLost(t, rig, routers)

	back := startRouter(t, "r05", capture(t))
	back.dump = withoutLink(3, 4)
	rig.subs["r05"].set(back)
	rig.clock.Advance(time.Minute) // past the backoff
	back.sub(t, 1)
	eventually(t, "the freeze to end", func() bool { return !rig.feed.Status().Frozen })
	// Its dump has no r03-r04 link, in either direction; r06's elements, held
	// since the loss, still have it, so it stays until r06's hold-down is
	// settled, which happens now that a router is live.
	rig.clock.Advance(2 * time.Second) // the tick that settles r06's passed hold-down
	eventually(t, "r06's expiry and the sweep", func() bool { _, l := rig.rec.counts(); return l == baselineLinks-2 })
	if rig.feed.Status().Frozen {
		t.Error("still frozen")
	}
	if !strings.Contains(rig.log.String(), "a topology source is live again") {
		t.Errorf("the end of the freeze is not logged:\n%s", rig.log.String())
	}
	if got := strings.Count(rig.log.String(), "a router's first dump ended"); got != 2 {
		t.Errorf("first dumps logged %d times, want once per router (r05 and r06 at the start):\n%s", got, rig.log.String())
	}
}

// A router that returns and has nothing different changes nothing: no batch
// reaches the sink at all, so no path is rechecked.
func TestARouterReturningAfterAFreezeWithNothingChangedChangesNothing(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, nil)
	rig.waitBaseline()
	eventually(t, "both up", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateUp && rig.routerStatus("r06").State == slfeed.StateUp
	})
	snaps, before := rig.rec.calls()
	bothLost(t, rig, routers)

	back := startRouter(t, "r05", capture(t))
	rig.subs["r05"].set(back)
	rig.clock.Advance(time.Minute)
	back.sub(t, 1)
	eventually(t, "the freeze to end", func() bool { return !rig.feed.Status().Frozen })
	rig.clock.Advance(5 * time.Second)
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links", n, l)
	}
	// r06's elements, now past their hold-down, go; r05 holds them all too, so
	// nothing is removed.
	if s, b := rig.rec.calls(); s != snaps || b != before {
		t.Errorf("the sink was called after the return: %d snapshots, %d batches (was %d, %d)", s, b, snaps, before)
	}
}

// One router alone behaves the same way.
func TestASingleRouterFreezesAndReturns(t *testing.T) {
	recs := capture(t)
	r := startRouter(t, "r05", recs)
	rig := startFeed(t, map[string]*router{"r05": r}, nil)
	rig.waitBaseline()
	eventually(t, "up", func() bool { return rig.routerStatus("r05").State == slfeed.StateUp })
	snaps, before := rig.rec.calls()

	r.mem.Stop()
	eventually(t, "down", func() bool { return rig.routerStatus("r05").State == slfeed.StateDown })
	rig.clock.Advance(31 * time.Second)
	eventually(t, "the freeze", func() bool { return rig.feed.Status().Frozen })
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Fatalf("%d nodes, %d links", n, l)
	}

	// It returns with a link missing: swept at its End, and the freeze ends.
	back := startRouter(t, "r05", recs)
	back.dump = withoutLink(3, 4)
	rig.subs["r05"].set(back)
	rig.clock.Advance(time.Minute)
	back.sub(t, 1)
	eventually(t, "the sweep", func() bool { _, l := rig.rec.counts(); return l == baselineLinks-2 })
	eventually(t, "the freeze to end", func() bool { return !rig.feed.Status().Frozen })
	if s, b := rig.rec.calls(); s != snaps || b != before+1 {
		t.Errorf("%d snapshots and %d batches (was %d and %d): the sweep is one batch", s, b, snaps, before)
	}
}
