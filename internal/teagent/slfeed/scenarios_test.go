// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

func twoRouters(t *testing.T) map[string]*router {
	t.Helper()
	recs := capture(t)
	return map[string]*router{"r05": startRouter(t, "r05", recs), "r06": startRouter(t, "r06", recs)}
}

// The feed is ready after the first End from any one router, and both routers'
// dumps give the one topology the capture describes.
func TestTwoRoutersGiveOneTopology(t *testing.T) {
	rig := startFeed(t, twoRouters(t), nil)
	rig.waitBaseline()
	eventually(t, "both routers up", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateUp && rig.routerStatus("r06").State == slfeed.StateUp
	})
	st := rig.feed.Status()
	if !st.Ready || st.Routers[0].Sessions != 1 || !st.Routers[0].HaveEnd {
		t.Errorf("status %+v", st)
	}
	// One snapshot, delivered at the first End; the second router's dump only
	// confirms what the first said.
	if snaps, _ := rig.rec.calls(); snaps != 1 {
		t.Errorf("%d snapshots, want 1", snaps)
	}
}

// One of two routers stopping changes nothing, at once or after its hold-down.
func TestOneRouterStoppedChangesNothing(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, nil)
	rig.waitBaseline()
	eventually(t, "both up", func() bool { return rig.routerStatus("r06").State == slfeed.StateUp })
	_, before := rig.rec.calls()

	routers["r06"].mem.Stop() // the router goes away
	eventually(t, "r06 seen down", func() bool { return rig.routerStatus("r06").State == slfeed.StateDown })
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links just after r06 stopped", n, l)
	}
	if h := rig.routerStatus("r06").Held; h != "lost" {
		t.Errorf("r06's elements are %q, want held (lost)", h)
	}
	rig.clock.Advance(29 * time.Second)
	if h := rig.routerStatus("r06").Held; h != "lost" {
		t.Errorf("r06 expired before the hold-down: %q", h)
	}
	rig.clock.Advance(2 * time.Second) // past 30 s
	eventually(t, "r06's hold-down to pass", func() bool { return rig.routerStatus("r06").Held == "expired" })
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links after r06's hold-down: r05 still reports them all", n, l)
	}
	if _, after := rig.rec.calls(); after != before {
		t.Errorf("%d batches delivered after r06 stopped, want none", after-before)
	}
	// The loss and the end of the hold-down are each reported once, by name.
	for _, want := range []string{"a router is lost", "the hold-down passed"} {
		if got := strings.Count(rig.log.String(), want); got != 1 || !strings.Contains(rig.log.String(), "r06") {
			t.Errorf("the log says %q %d times, want once:\n%s", want, got, rig.log.String())
		}
	}
	if rig.routerStatus("r05").State != slfeed.StateUp {
		t.Errorf("r05 is %s", rig.routerStatus("r05").State)
	}
}

// A router that returns with a link missing from its snapshot removes the link
// only if the other router lacks it too.
func TestARouterReturningWithALinkMissing(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, nil)
	rig.waitBaseline()
	eventually(t, "both up", func() bool { return rig.routerStatus("r06").State == slfeed.StateUp })

	// r06 goes away, and comes back without the link r03 to r04 (both MTs).
	routers["r06"].mem.Stop()
	eventually(t, "r06 down", func() bool { return rig.routerStatus("r06").State == slfeed.StateDown })
	back := startRouter(t, "r06", capture(t))
	back.dump = withoutLink(3, 4)
	rig.subs["r06"].set(back)
	rig.clock.Advance(time.Second) // the feed's backoff
	back.sub(t, 1)
	eventually(t, "r06 up again", func() bool {
		s := rig.routerStatus("r06")
		return s.State == slfeed.StateUp && s.Sessions == 2
	})
	if _, l := rig.rec.counts(); l != baselineLinks {
		t.Fatalf("%d links: the link r05 still reports was removed when r06 returned without it", l)
	}

	// r05 then withdraws it too (the capture's DELETEs of r03's side), and now
	// neither reports it.
	var del []slapi.Record
	for _, r := range routers["r05"].live() {
		if r.Time.Format("15:04:05") >= "04:15:41" && r.Time.Format("15:04:05") < "04:15:43" {
			del = append(del, r)
		}
	}
	s5 := routers["r05"].sub(t, 1)
	for _, r := range del {
		if err := s5.Send(r.Msg); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "the link to be gone", func() bool { _, l := rig.rec.counts(); return l == baselineLinks-2 })
}

// A periodic resubscribe closes the stream and opens another, whose Start and
// End sweep; when nothing changed it changes nothing, and is not a loss.
func TestThePeriodicResubscribeChangesNothingWhenNothingChanged(t *testing.T) {
	routers := twoRouters(t)
	rig := startFeed(t, routers, func(c *slfeed.Config) { c.Resubscribe = 10 * time.Minute })
	rig.waitBaseline()
	eventually(t, "both up", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateUp && rig.routerStatus("r06").State == slfeed.StateUp
	})
	_, before := rig.rec.calls()

	rig.clock.Advance(10*time.Minute + time.Second)
	routers["r05"].sub(t, 2)
	routers["r06"].sub(t, 2)
	eventually(t, "both resubscribed", func() bool {
		a, b := rig.routerStatus("r05"), rig.routerStatus("r06")
		return a.Sessions == 2 && b.Sessions == 2 && a.State == slfeed.StateUp && b.State == slfeed.StateUp
	})
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links after the resubscribe", n, l)
	}
	if _, after := rig.rec.calls(); after != before {
		t.Errorf("the resubscribe delivered %d batches, want none", after-before)
	}
	if h := rig.routerStatus("r05").Held; h != "up" {
		t.Errorf("r05 is %q after a resubscribe: it was not a loss", h)
	}
	// The sweep removed nothing.
	if s := rig.routerStatus("r05"); s.SweepRemovals != 0 {
		t.Errorf("%d sweep removals", s.SweepRemovals)
	}
}

// A resubscribe whose snapshot lacks an element the router held sweeps it,
// once the router is the only one that held it.
func TestAResubscribeSweepsWhatARouterNoLongerHolds(t *testing.T) {
	recs := capture(t)
	only := map[string]*router{"r05": startRouter(t, "r05", recs)}
	rig := startFeed(t, only, func(c *slfeed.Config) { c.Resubscribe = 10 * time.Minute })
	rig.waitBaseline()
	only["r05"].dump = withoutLink(3, 4) // what the router sends from now on
	rig.clock.Advance(10*time.Minute + time.Second)
	only["r05"].sub(t, 2)
	eventually(t, "the sweep", func() bool { _, l := rig.rec.counts(); return l == baselineLinks-2 })
	if s := rig.routerStatus("r05"); s.SweepRemovals != 2 {
		t.Errorf("%d sweep removals, want the 2 links", s.SweepRemovals)
	}
}

// A stream that fails with UNAVAILABLE, which is what the gRPC keepalive makes
// of a connection that is up and silent, is a loss like any other.
func TestASilentConnectionFoundByKeepaliveIsALoss(t *testing.T) {
	p := slapi.GRPCSubscriber{}.KeepaliveParams()
	if !p.PermitWithoutStream || p.Time != slapi.DefaultKeepaliveTime || p.Timeout != slapi.DefaultKeepaliveTimeout {
		t.Errorf("default keepalive %+v", p)
	}
	if q := (slapi.GRPCSubscriber{KeepaliveTime: time.Minute, KeepaliveTimeout: 5 * time.Second}).KeepaliveParams(); q.Time != time.Minute || q.Timeout != 5*time.Second {
		t.Errorf("configured keepalive %+v", q)
	}
	recs := capture(t)
	r := startRouter(t, "r05", recs)
	rig := startFeed(t, map[string]*router{"r05": r}, nil)
	rig.waitBaseline()
	eventually(t, "r05 up", func() bool { return rig.routerStatus("r05").State == slfeed.StateUp })
	// What a failed keepalive does to a stream: Recv returns UNAVAILABLE, and
	// the router does not answer a new subscription.
	r.mem.Stop()
	eventually(t, "the loss", func() bool { return rig.routerStatus("r05").Held == "lost" })
	// The only router is lost and nothing else is live: its elements are held
	// past the hold-down, not removed (see the frozen tests).
	rig.clock.Advance(31 * time.Second)
	eventually(t, "the topology to freeze", func() bool { return rig.feed.Status().Frozen })
	if n, l := rig.rec.counts(); n != baselineNodes || l != baselineLinks {
		t.Errorf("%d nodes, %d links after the only router's hold-down: the topology must stay", n, l)
	}
}

// A refused login is retried with backoff, reported, and a loss only after the
// hold-down.
func TestARefusedLoginIsRetriedReportedAndALossAfterTheHoldDown(t *testing.T) {
	recs := capture(t)
	r := startRouter(t, "r05", recs)
	r.mem.RequireLogin("lab", "right-password")
	rig := startFeed(t, map[string]*router{"r05": r}, nil)
	rig.subs["r05"].login("lab", "wrong-password")

	eventually(t, "the refusal", func() bool { return rig.routerStatus("r05").State == slfeed.StateAuthFailed })
	if rig.feed.Status().Ready {
		t.Error("ready with no topology")
	}
	if d := rig.feed.Detail(); !strings.Contains(d, "r05 authentication failed") {
		t.Errorf("readiness detail %q", d)
	}
	// Retried with backoff: no attempt until the clock reaches it, then one
	// each, spaced further apart (1 s, then 2 s).
	n := rig.subs["r05"].tries()
	eventually(t, "the first backoff", func() bool { return rig.clock.hasTimer(time.Second) })
	rig.clock.Advance(500 * time.Millisecond)
	if rig.subs["r05"].tries() != n {
		t.Error("the feed retried before its backoff")
	}
	rig.clock.Advance(500 * time.Millisecond)
	eventually(t, "a second attempt", func() bool { return rig.subs["r05"].tries() == n+1 })
	eventually(t, "the second backoff", func() bool { return rig.clock.hasTimer(2 * time.Second) })
	rig.clock.Advance(time.Second)
	if rig.subs["r05"].tries() != n+1 {
		t.Error("the second backoff was not longer")
	}
	rig.clock.Advance(time.Second)
	eventually(t, "a third attempt", func() bool { return rig.subs["r05"].tries() == n+2 })

	// The password is fixed: it connects at the next retry, and is ready.
	rig.subs["r05"].login("lab", "right-password")
	eventually(t, "the third backoff", func() bool { return rig.clock.hasTimer(4 * time.Second) })
	rig.clock.Advance(4 * time.Second)
	rig.waitBaseline()
	eventually(t, "up", func() bool { return rig.routerStatus("r05").State == slfeed.StateUp })

	// Now the login is refused after the router was up: the elements stay for
	// the hold-down, counted from when the connection dropped.
	r.mem.RejectLogins(true)
	r.sub(t, 1).Close(errors.New("reset"))
	eventually(t, "lost", func() bool { return rig.routerStatus("r05").Held == "lost" })
	rig.clock.Advance(time.Second)
	eventually(t, "refused again", func() bool { return rig.routerStatus("r05").State == slfeed.StateAuthFailed })
	if n, _ := rig.rec.counts(); n != baselineNodes {
		t.Fatalf("%d nodes while the login is refused inside the hold-down", n)
	}
	rig.clock.Advance(30 * time.Second)
	// The loss counts only now, and as nothing else is live it freezes the
	// topology instead of emptying it.
	eventually(t, "the hold-down to pass", func() bool { return rig.feed.Status().Frozen })
	if n, _ := rig.rec.counts(); n != baselineNodes {
		t.Errorf("%d nodes after the hold-down of the only router", n)
	}
}

// The login is sent to the router and never written down.
func TestTheLoginIsNeverLogged(t *testing.T) {
	const secret = "s3cret-router-password-6f1c"
	recs := capture(t)
	r := startRouter(t, "r05", recs)
	r.mem.RequireLogin("lab-user", secret)
	rig := startFeed(t, map[string]*router{"r05": r}, nil)
	rig.subs["r05"].login("lab-user", secret)
	rig.waitBaseline()
	r.mem.RejectLogins(true)
	r.sub(t, 1).Close(errors.New("reset"))
	eventually(t, "refused", func() bool {
		return rig.routerStatus("r05").State == slfeed.StateAuthFailed || rig.routerStatus("r05").State == slfeed.StateDown
	})
	rig.clock.Advance(time.Second)

	if out := rig.log.String(); strings.Contains(out, secret) || strings.Contains(out, "lab-user") {
		t.Errorf("the log holds the login:\n%s", out)
	}
	rt := slfeed.Router{Name: "r05", Addr: "10.0.0.5:57777", Username: "lab-user", Password: secret}
	for _, s := range []string{fmt.Sprint(rt), fmt.Sprintf("%v %+v %#v %s", rt, rt, rt, rt)} {
		if strings.Contains(s, secret) || strings.Contains(s, "lab-user") {
			t.Errorf("a router prints its login: %s", s)
		}
	}
}
