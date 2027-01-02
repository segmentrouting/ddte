// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"testing"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// These tests drive the agent with topology changes applied straight to its
// graph, with no feed, so they do not depend on how a feed batches records.
// The path is g06, xrd02 to xrd16 with the lowest delay (carrier
// fc00:0:8:16::); with the links between xrd04 and xrd08 gone its answer is a
// single uN to xrd16, and with them back it is the first again.

// restoreLinks puts links back the way the feed would, and tells the agent.
func (e *env) restoreLinks(keys ...string) {
	e.t.Helper()
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	seq := e.net.Graph.Sequence()
	var changes []*topologypb.TopologyChange
	for _, el := range e.net.Elements {
		if l := el.GetLink(); l != nil && want[l.GetKey()] {
			seq++
			changes = append(changes, &topologypb.TopologyChange{Sequence: seq, Op: topologypb.ChangeOp_CHANGE_OP_UPSERT, Element: el})
		}
	}
	if len(changes) != len(keys) {
		e.t.Fatalf("found %d of %d links to restore", len(changes), len(keys))
	}
	d, err := e.net.Graph.ApplyDelta(changes...)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(d.Added) != len(keys) {
		e.t.Fatalf("added %v, want %v", d.Added, keys)
	}
	e.svc.Changed(d)
}

// release tells the agent the endpoint has let go of a lease, as the Linux
// agent does for the path a replacement replaced.
func (c *client) release(t *testing.T, leaseID string) {
	t.Helper()
	c.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Release{Release: &endpointpb.Release{LeaseIds: []string{leaseID}}}})
}

// lowDelay is a session with the g06 path held, and the links it depends on.
type lowDelay struct {
	e    *env
	cl   *client
	res  *commonpb.PathResult
	link []string
}

func newLowDelay(t *testing.T) *lowDelay {
	t.Helper()
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	cl := e.open(t, hostToken, hello(2))
	res := cl.ask(t, pathReq("ld", toAddress(loopback(16)), "g06-lowest-latency")).GetResult()
	if res == nil {
		t.Fatal("the setup request failed")
	}
	links := e.linksBetween("xrd04", "xrd08")
	if len(links) == 0 {
		t.Fatal("no links between xrd04 and xrd08")
	}
	return &lowDelay{e: e, cl: cl, res: res, link: links}
}

func (d *lowDelay) remove()  { d.e.removeLinks(d.link...) }
func (d *lowDelay) restore() { d.e.restoreLinks(d.link...) }

// wantReplace requires the next update to replace path, and returns it.
func wantReplace(t *testing.T, u *endpointpb.PathUpdate, path string) *commonpb.PathResult {
	t.Helper()
	if u == nil {
		t.Fatal("no update was pushed, want a replacement")
	}
	if u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE || u.GetPathId() != path {
		t.Fatalf("update %v for %s, want a replacement of %s", u.GetKind(), u.GetPathId(), path)
	}
	return u.GetReplacement()
}

func wantNothing(t *testing.T, cl *client, why string) {
	t.Helper()
	if u := cl.nextPushed(t); u != nil {
		t.Fatalf("%s: pushed %v %v", why, u.GetKind(), u.GetReplacement().GetPrimary())
	}
}

func TestARemovalThatIsUndoneAndRepeatedIsPushedOnce(t *testing.T) {
	d := newLowDelay(t)
	d.remove()
	r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())

	d.restore() // the path the endpoint holds is right again
	wantNothing(t, d.cl, "the old path is right again")

	d.remove() // the same change, and the replacement still stands
	wantNothing(t, d.cl, "the same replacement, which the endpoint has not adopted")
	if n := d.e.svc.leases.size(); n != 2 {
		t.Errorf("%d leases, want the path and its one replacement", n)
	}
	held, _ := d.e.svc.leases.get("host-a", d.res.GetLease().GetLeaseId())
	if held.Replacement != r1.GetPathId() {
		t.Errorf("the path's replacement is %s, want %s", held.Replacement, r1.GetPathId())
	}
}

func TestTheSameReplacementIsSentAgainOnlyAfterTheEndpointAdoptedTheFirst(t *testing.T) {
	d := newLowDelay(t)
	first := d.res.GetPrimary()

	d.remove()
	r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
	// The endpoint installs it, renews its lease, and lets go of the old path.
	if r := d.cl.renew(t, r1.GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatal("the replacement was not adopted")
	}
	d.cl.release(t, d.res.GetLease().GetLeaseId())
	wantNothing(t, d.cl, "adoption with nothing changed since")

	d.restore() // the path it holds is now the worse one
	r2 := wantReplace(t, d.cl.nextPushed(t), r1.GetPathId())
	if !sameInstructions(r2.GetPrimary(), first) {
		t.Fatalf("the replacement is %v, want the original path %v", r2.GetPrimary(), first)
	}
	if r := d.cl.renew(t, r2.GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatal("the second replacement was not adopted")
	}
	d.cl.release(t, r1.GetLease().GetLeaseId())
	wantNothing(t, d.cl, "adoption with nothing changed since")

	// The same change as the first time needs the same instructions again, and
	// they are sent: the endpoint adopted what it was last told.
	d.remove()
	r3 := wantReplace(t, d.cl.nextPushed(t), r2.GetPathId())
	if !sameInstructions(r3.GetPrimary(), r1.GetPrimary()) {
		t.Errorf("the third replacement is %v, want the first's %v", r3.GetPrimary(), r1.GetPrimary())
	}
	if r3.GetPathId() == r1.GetPathId() {
		t.Error("the third replacement reuses the first's path ID")
	}
}

func TestAWithdrawalIsPushedOnce(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	cl := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	res := cl.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()
	if res == nil {
		t.Fatal("the setup request failed")
	}
	links := e.linksBetween("xrd03", "xrd04")

	e.removeLinks(links...)
	u := cl.nextPushed(t)
	if u == nil || u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW || u.GetPathId() != res.GetPathId() {
		t.Fatalf("update %v, want a withdrawal of the path", u)
	}
	e.restoreLinks(links...)
	wantNothing(t, cl, "the path is right again")
	e.removeLinks(links...)
	wantNothing(t, cl, "the same withdrawal")
}

func TestAReplacementIsCheckedAtOnceWhenTheEndpointAdoptsItAfterTheTopologyMovedOn(t *testing.T) {
	d := newLowDelay(t)
	first := d.res.GetPrimary()
	d.remove()
	r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
	d.restore() // the old path is right again, and nothing is sent
	wantNothing(t, d.cl, "the old path is right again")

	// The endpoint adopts the replacement, which no longer fits.
	if r := d.cl.renew(t, r1.GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatal("the replacement was not adopted")
	}
	back := wantReplace(t, d.cl.nextPushed(t), r1.GetPathId())
	if !sameInstructions(back.GetPrimary(), first) {
		t.Errorf("the endpoint is moved to %v, want the better path %v", back.GetPrimary(), first)
	}
	wantNothing(t, d.cl, "one update, not two")
}

func TestAReplacementStillRightWhenAdoptedIsLeftAlone(t *testing.T) {
	d := newLowDelay(t)
	d.remove()
	r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
	d.restore()
	wantNothing(t, d.cl, "the old path is right again")
	d.remove() // and the replacement is right again too
	wantNothing(t, d.cl, "the same replacement")

	if r := d.cl.renew(t, r1.GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatal("the replacement was not adopted")
	}
	wantNothing(t, d.cl, "the replacement is right at adoption")
}

// The check on adoption is skipped when the graph has not moved since the
// replacement was computed: with the policy gone a check cannot complete and is
// queued for retry, which shows whether one was made.
func TestAdoptionWithNoChangeSinceTheReplacementWasComputedIsNotChecked(t *testing.T) {
	d := newLowDelay(t)
	d.remove()
	r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
	adopted, ok := d.e.svc.leases.get("host-a", r1.GetLease().GetLeaseId())
	if !ok {
		t.Fatal("no replacement lease")
	}
	if adopted.Sequence != d.e.net.Graph.Sequence() {
		t.Fatalf("the replacement was computed at %d and the graph is at %d", adopted.Sequence, d.e.net.Graph.Sequence())
	}
	retries := func() int {
		d.e.svc.mu.Lock()
		defer d.e.svc.mu.Unlock()
		return len(d.e.svc.retry)
	}
	d.e.pol.set(nil)
	d.e.svc.recheckAdopted([]lease{adopted})
	if n := retries(); n != 0 {
		t.Fatalf("%d checks queued for an adoption with no change since", n)
	}
	// The same lease, with the graph moved on, is checked.
	adopted.Sequence--
	d.e.svc.recheckAdopted([]lease{adopted})
	if n := retries(); n != 1 {
		t.Fatalf("%d checks queued for an adoption after a change, want 1", n)
	}
}

func TestADroppedOrExpiredReplacementLetsALaterChangePushAgain(t *testing.T) {
	for _, tc := range []struct {
		name string
		drop func(d *lowDelay, r *commonpb.PathResult)
	}{
		{"dropped by a newer one", func(d *lowDelay, r *commonpb.PathResult) {
			d.e.svc.leases.dropPending("host-a", r.GetPathId())
		}},
		{"expired", func(d *lowDelay, r *commonpb.PathResult) {
			now := d.e.clock.Now()
			d.e.svc.leases.mu.Lock()
			d.e.svc.leases.byID[r.GetLease().GetLeaseId()].Expires = now.Add(-time.Second)
			d.e.svc.leases.mu.Unlock()
			if n := d.e.svc.leases.sweep(now, time.Hour); n != 1 {
				t.Fatalf("swept %d leases, want the replacement only", n)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newLowDelay(t)
			d.remove()
			r1 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
			tc.drop(d, r1)

			d.restore() // the old path is right, and nothing is outstanding now
			wantNothing(t, d.cl, "the old path is right again")
			if l, _ := d.e.svc.leases.get("host-a", d.res.GetLease().GetLeaseId()); l.Pushed != "" {
				t.Errorf("the last push %q was kept for a replacement that is gone", l.Pushed)
			}
			d.remove()
			r2 := wantReplace(t, d.cl.nextPushed(t), d.res.GetPathId())
			if r2.GetPathId() == r1.GetPathId() {
				t.Error("the new replacement reuses the lost one's path ID")
			}
		})
	}
}
