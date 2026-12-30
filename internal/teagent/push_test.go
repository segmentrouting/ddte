// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"errors"
	"testing"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// linkBetween returns the keys of the links between two routers, both directions.
func (e *env) linksBetween(a, b string) []string {
	ka, kb := e.net.NodeKey[a], e.net.NodeKey[b]
	var keys []string
	for _, el := range e.net.Elements {
		if l := el.GetLink(); l != nil && ((l.LocalNodeKey == ka && l.RemoteNodeKey == kb) || (l.LocalNodeKey == kb && l.RemoteNodeKey == ka)) {
			keys = append(keys, l.Key)
		}
	}
	return keys
}

// removeLinks deletes links from the graph the way the feed would, and tells
// the agent.
func (e *env) removeLinks(keys ...string) graph.Delta {
	e.t.Helper()
	seq := e.net.Graph.Sequence()
	var changes []*topologypb.TopologyChange
	for _, k := range keys {
		seq++
		changes = append(changes, &topologypb.TopologyChange{Sequence: seq, Op: topologypb.ChangeOp_CHANGE_OP_DELETE,
			Element: &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: k}}}})
	}
	d, err := e.net.Graph.ApplyDelta(changes...)
	if err != nil {
		e.t.Fatal(err)
	}
	if len(d.Removed) != len(keys) {
		e.t.Fatalf("removed %v, want %v", d.Removed, keys)
	}
	e.svc.Changed(d)
	return d
}

// nextPushed reads what the stream delivers next after a request that always
// answers, so anything pushed earlier arrives first and its absence is visible.
func (c *client) nextPushed(t *testing.T) *endpointpb.PathUpdate {
	t.Helper()
	c.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}})
	r := c.recv(t)
	if r.GetRenewResult() != nil {
		return nil
	}
	u := r.GetPathUpdate()
	if u == nil {
		t.Fatalf("unexpected message %v", r)
	}
	// Consume the sentinel's own answer.
	if c.recv(t).GetRenewResult() == nil {
		t.Fatal("the sentinel was not answered after the update")
	}
	return u
}

func TestALinkRemovedPushesToTheAffectedSessionOnly(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	// A's path is a uA over the direct xrd03-xrd04 link (g10); B's is a uN to
	// xrd18 that does not use that link.
	a := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	b := e.open(t, hostToken, hello(1))
	ra := a.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()
	rb := b.ask(t, pathReq("b", toAddress(loopback(18)), "plain")).GetResult()
	if ra == nil || rb == nil {
		t.Fatal("setup requests failed")
	}

	e.removeLinks(e.linksBetween("xrd03", "xrd04")...)

	u := a.nextPushed(t)
	if u == nil {
		t.Fatal("the affected session got no update")
	}
	if u.GetPathId() != ra.GetPathId() {
		t.Errorf("update is for %s, want %s", u.GetPathId(), ra.GetPathId())
	}
	switch u.GetKind() {
	case endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW:
		if u.GetReason() != commonpb.Reason_REASON_NO_PATH {
			t.Errorf("withdrawn for %v", u.GetReason())
		}
	case endpointpb.UpdateKind_UPDATE_KIND_REPLACE:
		fresh := a.ask(t, pathReq("again", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()
		if !sameInstructions(u.GetReplacement().GetPrimary(), fresh.GetPrimary()) {
			t.Errorf("replacement %v is not what a new request returns, %v", u.GetReplacement().GetPrimary(), fresh.GetPrimary())
		}
	default:
		t.Errorf("update kind %v", u.GetKind())
	}
	if got := b.nextPushed(t); got != nil {
		t.Errorf("the unaffected session was sent %v", got)
	}

	// The same situation is not pushed again.
	e.svc.Changed(graph.Delta{Sequence: e.net.Graph.Sequence(), Modified: []string{"anything"}})
	if got := a.nextPushed(t); got != nil {
		t.Errorf("an unchanged outcome was pushed twice: %v", got)
	}
}

// IS-IS stops using a link when either direction is withdrawn, and the two are
// withdrawn up to tens of seconds apart. A path over the direct link is
// rechecked when only the direction it does not use goes.
func TestWithdrawingTheReverseDirectionPushesThePathThatUsedTheLink(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	a := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	ra := a.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()
	if ra == nil {
		t.Fatal("setup request failed")
	}
	from4 := e.net.NodeKey["xrd04"]
	var reverse []string // the xrd04 to xrd03 direction only
	for _, k := range e.linksBetween("xrd03", "xrd04") {
		for _, el := range e.net.Elements {
			if l := el.GetLink(); l != nil && l.Key == k && l.LocalNodeKey == from4 {
				reverse = append(reverse, k)
			}
		}
	}
	if len(reverse) == 0 {
		t.Fatal("no reverse links found")
	}
	seq := e.net.Graph.Sequence()
	var changes []*topologypb.TopologyChange
	for _, k := range reverse {
		seq++
		changes = append(changes, &topologypb.TopologyChange{Sequence: seq, Op: topologypb.ChangeOp_CHANGE_OP_DELETE,
			Element: &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: k}}}})
	}
	d, err := e.net.Graph.ApplyDelta(changes...)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.Changed(d)
	u := a.nextPushed(t)
	if u == nil || u.GetPathId() != ra.GetPathId() {
		t.Fatalf("the session was not told its path changed: %v", u)
	}
}

func TestAReplacementIsPushedOnceAndSupersededCleanly(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	cl := e.open(t, hostToken, hello(1))
	res := cl.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()
	via := e.net.NodeKey["xrd03"] // g01: xrd01, xrd03, xrd18

	// Policy for "plain" changes so that it avoids the router the path uses: the
	// agent finds out on the next topology change, as the registry poll runs
	// on its own timer.
	e.setPlain(`node.key != "` + via + `"`)
	e.svc.Changed(graph.Delta{Sequence: e.net.Graph.Sequence(), Modified: []string{"x"}})
	u := cl.nextPushed(t)
	if u == nil || u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE || u.GetPathId() != res.GetPathId() {
		t.Fatalf("update %v", u)
	}
	first := u.GetReplacement()
	if sameInstructions(first.GetPrimary(), res.GetPrimary()) {
		t.Fatal("the replacement is the old path")
	}
	if e.svc.leases.size() != 2 {
		t.Fatalf("%d leases, want the old path and its replacement", e.svc.leases.size())
	}

	// Nothing changed since: nothing is pushed, and no second replacement is made.
	e.svc.Changed(graph.Delta{Sequence: e.net.Graph.Sequence(), Modified: []string{"x"}})
	if got := cl.nextPushed(t); got != nil {
		t.Errorf("the same replacement was pushed twice: %v", got)
	}
	if e.svc.leases.size() != 2 {
		t.Errorf("%d leases after a second check", e.svc.leases.size())
	}

	// The intent template changes again, to one under which the path differs again: the
	// replacement the endpoint never adopted is dropped, and a new one replaces
	// the old path. Find an extra router to avoid that changes the answer.
	held, _ := e.svc.leases.get("host-a", res.GetLease().GetLeaseId())
	var second *commonpb.PathResult
	for _, extra := range []string{"xrd04", "xrd05", "xrd06", "xrd07", "xrd08", "xrd09", "xrd15", "xrd16"} {
		e.setPlain(`node.key != "` + via + `" && node.key != "` + e.net.NodeKey[extra] + `"`)
		p, aerr := e.svc.plan(t.Context(), held.Spec)
		if aerr == nil && !sameInstructions(p.Instr, first.GetPrimary()) && !sameInstructions(p.Instr, res.GetPrimary()) {
			second = &commonpb.PathResult{Primary: p.Instr}
			break
		}
	}
	if second == nil {
		t.Fatal("no second intent template changes the answer")
	}
	e.svc.Changed(graph.Delta{Sequence: e.net.Graph.Sequence(), Modified: []string{"x"}})
	u2 := cl.nextPushed(t)
	if u2 == nil || u2.GetPathId() != res.GetPathId() || u2.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
		t.Fatalf("second update %v", u2)
	}
	if !sameInstructions(u2.GetReplacement().GetPrimary(), second.GetPrimary()) {
		t.Errorf("second replacement %v, want %v", u2.GetReplacement().GetPrimary(), second.GetPrimary())
	}
	if _, ok := e.svc.leases.get("host-a", first.GetLease().GetLeaseId()); ok {
		t.Error("the superseded replacement is still held")
	}
	if e.svc.leases.size() != 2 {
		t.Errorf("%d leases, want the old path and the newest replacement", e.svc.leases.size())
	}

	// Once the endpoint adopts a replacement (renews it) it is a path like any
	// other and is checked on its own.
	if r := cl.renew(t, u2.GetReplacement().GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Fatalf("the replacement could not be renewed: %v", r)
	}
	l, _ := e.svc.leases.get("host-a", u2.GetReplacement().GetLease().GetLeaseId())
	if l.Pending {
		t.Error("an adopted replacement is still pending")
	}
}

// setPlain replaces the "plain" intent template's node filter, as an operator would.
func (e *env) setPlain(nodeFilter string) {
	e.t.Helper()
	intentTemplates := []*registrypb.IntentTemplate{{Name: "plain", NodeFilter: nodeFilter}, {Name: "narrow-only"}}
	for _, p := range e.intentTemplates {
		if p.GetName() != "plain" && p.GetName() != "narrow-only" {
			intentTemplates = append(intentTemplates, p)
		}
	}
	if err := e.svc.SetRegistry(e.defs, intentTemplates); err != nil {
		e.t.Fatal(err)
	}
}

func TestAPathThatCannotBeCheckedIsRetried(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	a := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	ra := a.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()

	e.pol.set(nil)
	e.removeLinks(e.linksBetween("xrd03", "xrd04")...)
	if got := a.nextPushed(t); got != nil {
		t.Fatalf("a path was pushed while the identity service was down: %v", got)
	}
	e.svc.mu.Lock()
	queued := len(e.svc.retry)
	e.svc.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d paths queued for retry", queued)
	}
	e.svc.Retry() // still down: stays queued
	e.svc.mu.Lock()
	queued = len(e.svc.retry)
	e.svc.mu.Unlock()
	if queued != 1 {
		t.Fatalf("%d paths queued after a failed retry", queued)
	}

	e.pol.set(e.policy)
	e.svc.Retry()
	u := a.nextPushed(t)
	if u == nil || u.GetPathId() != ra.GetPathId() {
		t.Fatalf("after the retry: %v", u)
	}
}

func TestReloadChecksEveryPath(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	a := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	ra := a.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path")).GetResult()
	// A class used only by a unary request: no session holds it, so a reload
	// does not recompute it, and it is gone only if the cache was emptied.
	e.unaryPath(t, 3, "plain", 7)
	if e.svc.state.Load().classes.size() != 2 {
		t.Fatalf("%d classes cached, want 2", e.svc.state.Load().classes.size())
	}
	// A new snapshot without the link.
	gone := map[string]bool{}
	for _, k := range e.linksBetween("xrd03", "xrd04") {
		gone[k] = true
	}
	var els []*topologypb.Element
	for _, el := range e.net.Elements {
		if l := el.GetLink(); l == nil || !gone[l.Key] {
			els = append(els, el)
		}
	}
	if err := e.net.Graph.Load(e.net.Graph.Sequence()+10, els); err != nil {
		t.Fatal(err)
	}
	e.svc.Reloaded(e.net.Graph.Sequence())
	if n := e.svc.state.Load().classes.size(); n != 1 {
		t.Errorf("%d classes after a reload, want only the one the session's path was recomputed into", n)
	}
	if u := a.nextPushed(t); u == nil || u.GetPathId() != ra.GetPathId() {
		t.Errorf("update after a reload: %v", u)
	}
}

func TestAClosedSessionIsNotPushedTo(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{LeaseDuration: 10 * time.Minute}})
	a := e.open(t, hostToken, &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(3)}})
	a.ask(t, pathReq("a", toAddress(loopback(4)), "g10-uA-hop-off-shortest-path"))
	a.finish(t)
	e.removeLinks(e.linksBetween("xrd03", "xrd04")...) // must not panic or block
	if len(e.svc.sessions) != 0 {
		t.Errorf("%d sessions still registered", len(e.svc.sessions))
	}
}

func TestRestartedAgentKeepsWhatIsStillRight(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	first := e.open(t, hostToken, hello(1))
	res := first.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()

	e.boot() // a new agent: no leases, no sessions, the same graph

	// The old path ID means nothing to it.
	poll, err := e.client.PollUpdates(withToken(t.Context(), hostToken), &endpointpb.PollUpdatesRequest{PathIds: []string{res.GetPathId()}})
	if err != nil || len(poll.GetUpdates()) != 1 || poll.GetUpdates()[0].GetReason() != commonpb.Reason_REASON_LEASE_EXPIRED {
		t.Fatalf("poll after a restart: %v, %v", poll, err)
	}
	// The endpoint reconnects and replays; the path survives under its own IDs.
	cl := e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	cl.recv(t)
	rr := cl.replay(t, installed(res))
	if len(rr.GetKeptPathIds()) != 1 || rr.GetKeptPathIds()[0] != res.GetPathId() || len(rr.GetUpdates()) != 0 {
		t.Fatalf("replay after a restart: %v", rr)
	}
	if r := cl.renew(t, res.GetLease().GetLeaseId()); len(r.GetRenewed()) != 1 {
		t.Errorf("the replayed lease cannot be renewed: %v", r)
	}
}

var errFailure = errors.New("no path")

func TestCacheAdvance(t *testing.T) {
	mk := func(keys ...string) classResult {
		b := basis{}
		for _, k := range keys {
			b[k] = struct{}{}
		}
		return classResult{Sequence: 5, BasisOK: true, Basis: b}
	}
	fill := func() *classCache {
		c := newClassCache(10, time.Hour)
		c.put(classKey{From: "a", To: "b"}, mk("l1", "a", "b"))
		c.put(classKey{From: "a", To: "c"}, mk("l2", "a", "c"))
		c.put(classKey{From: "x", To: "y"}, classResult{Sequence: 5, Err: errFailure, BasisOK: true, Basis: basis{"zz": {}}})
		c.put(classKey{From: "p", To: "q"}, classResult{Sequence: 5, BasisOK: false})
		return c
	}
	tests := []struct {
		name  string
		delta graph.Delta
		keep  []string
	}{
		{"a removal drops what depends on it", graph.Delta{Sequence: 6, Removed: []string{"l1"}}, []string{"a>c"}},
		{"a removal of something unused drops only failures and unlisted bases", graph.Delta{Sequence: 6, Removed: []string{"zz"}}, []string{"a>b", "a>c"}},
		{"an added element drops everything", graph.Delta{Sequence: 6, Added: []string{"new"}}, nil},
		{"a changed element drops everything", graph.Delta{Sequence: 6, Modified: []string{"l1"}}, nil},
		{"a prefix change does not touch classes", graph.Delta{Sequence: 6, Prefixes: true}, []string{"a>b", "a>c"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := fill()
			c.advance(tc.delta)
			var kept []string
			for k, e := range c.m {
				kept = append(kept, k.From+">"+k.To)
				if e.Sequence != tc.delta.Sequence {
					t.Errorf("%s kept at sequence %d, want %d", k.From+">"+k.To, e.Sequence, tc.delta.Sequence)
				}
			}
			if len(kept) != len(tc.keep) {
				t.Fatalf("kept %v, want %v", kept, tc.keep)
			}
			for _, k := range tc.keep {
				found := false
				for _, g := range kept {
					found = found || g == k
				}
				if !found {
					t.Errorf("%s was dropped; kept %v", k, kept)
				}
			}
		})
	}
}

func TestAffectedSelection(t *testing.T) {
	now := time.Unix(1000, 0)
	s := &Service{leases: newLeaseTable(), cfg: Config{Now: func() time.Time { return now }}.withDefaults()}
	add := func(id string, mod func(*lease)) {
		l := lease{LeaseID: id, PathID: "p-" + id, PrincipalID: "a", SessionID: "s", Expires: now.Add(time.Minute), Basis: basis{"l1": {}}}
		mod(&l)
		s.leases.add(l, 100)
	}
	add("plain", func(*lease) {})
	add("other", func(l *lease) { l.Basis = basis{"l2": {}} })
	add("broad", func(l *lease) { l.Broad, l.Basis = true, basis{"l2": {}} })
	add("nobasis", func(l *lease) { l.Basis = nil })
	add("pending", func(l *lease) { l.Pending = true })
	add("detached", func(l *lease) { l.SessionID = "" })
	add("expired", func(l *lease) { l.Expires = now })

	pick := func(d graph.Delta, all bool) map[string]bool {
		got := map[string]bool{}
		for _, l := range s.affected(d, all) {
			got[l.LeaseID] = true
		}
		return got
	}
	check := func(name string, got map[string]bool, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s: selected %v, want %v", name, got, want)
			return
		}
		for _, w := range want {
			if !got[w] {
				t.Errorf("%s: selected %v, want %v", name, got, want)
			}
		}
	}
	check("a removal on l1", pick(graph.Delta{Removed: []string{"l1"}}, false), "plain", "broad", "nobasis")
	check("a removal elsewhere", pick(graph.Delta{Removed: []string{"zz"}}, false), "broad", "nobasis")
	check("an addition", pick(graph.Delta{Added: []string{"n"}}, false), "plain", "other", "broad", "nobasis")
	check("a modification", pick(graph.Delta{Modified: []string{"n"}}, false), "plain", "other", "broad", "nobasis")
	check("a prefix change", pick(graph.Delta{Prefixes: true}, false), "plain", "other", "broad", "nobasis")
	check("a reload", pick(graph.Delta{}, true), "plain", "other", "broad", "nobasis")
}

// unaryPath issues a path with a unary request, which no session holds.
func (e *env) unaryPath(t *testing.T, from int, intentTemplate string, to int) *commonpb.PathResult {
	t.Helper()
	resp, err := e.client.RequestPath(withToken(t.Context(), hostToken), &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{loopback(from)}, Request: pathReq("u", toAddress(loopback(to)), intentTemplate),
	})
	if err != nil || resp.GetResponse().GetResult() == nil {
		t.Fatalf("unary path %d to %d: %v, %v", from, to, resp, err)
	}
	return resp.GetResponse().GetResult()
}

func TestTheCacheSurvivesChangesThatDoNotTouchIt(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	e.unaryPath(t, 1, "plain", 18) // xrd01 to xrd18: not through xrd03-xrd04
	key := classKey{From: e.net.NodeKey["xrd01"], To: e.net.NodeKey["xrd18"], IntentTemplate: "plain", Caps: capsKey(bothModes)}
	cache := e.svc.state.Load().classes
	if _, ok := cache.get(key, e.net.Graph.Sequence(), e.clock.Now()); !ok {
		t.Fatal("the class was not cached")
	}
	e.removeLinks(e.linksBetween("xrd03", "xrd04")...)
	if _, ok := cache.get(key, e.net.Graph.Sequence(), e.clock.Now()); !ok {
		t.Error("a removal that the class does not depend on emptied it")
	}
	// A change to any element can improve a path, so it does not survive that.
	e.svc.Changed(graph.Delta{Sequence: e.net.Graph.Sequence(), Modified: []string{"x"}})
	if _, ok := cache.get(key, e.net.Graph.Sequence(), e.clock.Now()); ok {
		t.Error("a modification left the class cached")
	}
}

func TestAnEgressThatFailsMakesThePathBroad(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22"})
	// g13: from xrd03 to xrd04 on algorithm 130 needs a uA, which a headend that
	// declares only uN cannot use. Advertise a prefix from xrd04 and from a
	// router that works, so one egress fails and the other succeeds.
	var sc datasettest.Scenario
	for _, c := range e.net.Scenarios(t) {
		if c.ID == "g13-capability-insufficient" {
			sc = c
		}
	}
	var worked bool
	for _, alt := range []string{"xrd01", "xrd02", "xrd06", "xrd07", "xrd08", "xrd09", "xrd15", "xrd16", "xrd17", "xrd18"} {
		els := append([]*topologypb.Element(nil), e.net.Elements...)
		els = append(els, advertise("2001:db8:ae::/48", "ae", e.net.NodeKey["xrd04"], e.net.NodeKey[alt])...)
		if err := e.net.Graph.Load(e.net.Graph.Sequence()+1, els); err != nil {
			t.Fatal(err)
		}
		cl := e.open(t, hostToken, &endpointpb.Hello{Capabilities: sc.Capabilities(), SourceAddresses: []string{loopback(3)}})
		res := cl.ask(t, pathReq("any", toAddress("2001:db8:ae::1"), sc.ID)).GetResult()
		if res == nil {
			continue
		}
		worked = true
		l, ok := e.svc.leases.get("host-a", res.GetLease().GetLeaseId())
		if !ok || !l.Broad {
			t.Errorf("a path chosen while another egress failed is not marked broad: %+v", l)
		}
		break
	}
	if !worked {
		t.Skip("no second egress is reachable on algorithm 130")
	}
}
