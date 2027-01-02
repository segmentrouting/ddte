// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/slapi/slapitest"
	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
)

// slClock is the Service Layer feed's time: it moves only when the test says.
type slClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []slTimer
}

type slTimer struct {
	at time.Time
	ch chan time.Time
}

func newSLClock() *slClock { return &slClock{now: time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC)} }

func (c *slClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *slClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := slTimer{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	return t.ch
}

// Advance moves time forward a second at a time, so a timer that a fired timer
// sets is seen to run.
func (c *slClock) Advance(d time.Duration) {
	for d > 0 {
		step := min(d, time.Second)
		d -= step
		c.mu.Lock()
		c.now = c.now.Add(step)
		var keep []slTimer
		for _, t := range c.timers {
			if !c.now.Before(t.at) {
				t.ch <- c.now
			} else {
				keep = append(keep, t)
			}
		}
		c.timers = keep
		c.mu.Unlock()
		for range 300 {
			runtime.Gosched()
		}
	}
}

// slTarget lets a test put a different fake router behind a router's name.
type slTarget struct {
	mu  sync.Mutex
	cur *fakeRouter
}

func (s *slTarget) set(r *fakeRouter) { s.mu.Lock(); s.cur = r; s.mu.Unlock() }

func (s *slTarget) Subscribe(ctx context.Context) (slapi.Stream, error) {
	s.mu.Lock()
	r := s.cur
	s.mu.Unlock()
	return slapi.GRPCSubscriber{Addr: "passthrough:///router", Dial: []grpc.DialOption{r.mem.Dial()}}.Subscribe(ctx)
}

// slStack is a TE agent with no platform, fed by two fake routers on an
// injected clock.
type slStack struct {
	t       *testing.T
	clk     *slClock
	recs    []slapi.Record
	routers map[string]*fakeRouter
	targets map[string]*slTarget
	feed    *slfeed.Feed
	api     endpointpb.EndpointServiceClient
	ctx     context.Context
}

func startSLStack(t *testing.T) *slStack {
	t.Helper()
	st := &slStack{t: t, clk: newSLClock(), recs: capture7(t), routers: map[string]*fakeRouter{}, targets: map[string]*slTarget{}}
	var rs []slfeed.Router
	for _, n := range []string{"r05", "r06"} {
		st.routers[n] = startFakeRouter(t, n, st.recs)
		st.targets[n] = &slTarget{cur: st.routers[n]}
		rs = append(rs, slfeed.Router{Name: n, Addr: n + ":57777"})
	}
	f, err := slfeed.New(slfeed.Config{Routers: rs, Clock: st.clk, Log: quiet,
		Subscriber: func(r slfeed.Router) slapi.Subscriber { return st.targets[r.Name] }})
	if err != nil {
		t.Fatal(err)
	}
	st.feed = f
	registry := startRegistryWith(t, quickstartTemplates())
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Dev: true, Registry: registry, RegistryToken: "x", AttributePoll: time.Hour,
		TemplatesFile: filepath.Join(t.TempDir(), "templates.pb"), PolicyFile: filepath.Join(t.TempDir(), "policy.pb"), Listen: lis.Addr().String()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunFeeds(ctx, lis, cfg, nil, quiet, f) }()
	t.Cleanup(func() { cancel(); stopped(t, done) })
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	st.api, st.ctx = endpointpb.NewEndpointServiceClient(conn), ctx
	return st
}

func (st *slStack) request(tpl string) (*endpointpb.RequestPathResponse, error) {
	return st.api.RequestPath(withToken(st.ctx, hostToken), &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{h1}, Request: pathReq(tpl, toAddress(h2), tpl)})
}

// session opens a session as h1 and returns it with a low-delay path.
func (st *slStack) session() (*client, *commonpb.PathResult) {
	t := st.t
	t.Helper()
	waitFor(t, func() bool { _, err := st.request("plain"); return err == nil })
	stream, err := st.api.Session(withToken(st.ctx, hostToken))
	if err != nil {
		t.Fatal(err)
	}
	cl := &client{stream: stream, cancel: func() {}}
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{h1}}}})
	if cl.recv(t).GetWelcome() == nil {
		t.Fatal("no Welcome")
	}
	res := cl.ask(t, pathReq("ld", toAddress(h2), "low-delay")).GetResult()
	if got := res.GetPrimary()[0].GetSrv6().GetOuterDestination(); got != "fc00:0:3:7::" {
		t.Fatalf("low-delay carrier %s", got)
	}
	return cl, res
}

// loseBoth stops both routers and moves the clock past their hold-downs.
func (st *slStack) loseBoth() {
	t := st.t
	t.Helper()
	for _, r := range st.routers {
		r.mem.Stop()
	}
	waitFor(t, func() bool {
		for _, r := range st.feed.Status().Routers {
			if r.State != slfeed.StateDown {
				return false
			}
		}
		return true
	})
	st.clk.Advance(31 * time.Second)
	waitFor(t, func() bool { return st.feed.Status().Frozen })
}

// bring puts a router back, with the dump recs describes, and lets the feed's
// backoff run until it has connected.
func (st *slStack) bring(name string, recs []slapi.Record) {
	t := st.t
	t.Helper()
	r := startFakeRouter(t, name, recs)
	st.routers[name] = r
	st.targets[name].set(r)
	waitFor(t, func() bool {
		st.clk.Advance(time.Second)
		for _, rs := range st.feed.Status().Routers {
			if rs.Name == name && rs.State == slfeed.StateUp {
				return true
			}
		}
		return false
	})
}

// awaitUpdate renews until the stream has pushed at least one update, and
// returns what it pushed.
func awaitUpdate(t *testing.T, cl *client) []*endpointpb.PathUpdate {
	t.Helper()
	var out []*endpointpb.PathUpdate
	waitFor(t, func() bool {
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}})
		for {
			r := cl.recv(t)
			if r.GetRenewResult() != nil {
				break
			}
			if u := r.GetPathUpdate(); u != nil {
				out = append(out, u)
			}
		}
		return len(out) > 0
	})
	return out
}

// drain reads what the stream pushes until it has been quiet for a while, and
// returns the updates.
func drainUpdates(t *testing.T, cl *client) []*endpointpb.PathUpdate {
	t.Helper()
	var out []*endpointpb.PathUpdate
	for quiet := 0; quiet < 20; {
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}})
		n := 0
		for {
			r := cl.recv(t)
			if r.GetRenewResult() != nil {
				break
			}
			if u := r.GetPathUpdate(); u != nil {
				out = append(out, u)
				n++
			}
		}
		if n == 0 {
			quiet++
		} else {
			quiet = 0
		}
	}
	return out
}

// With every router lost past its hold-down the agent keeps what it has handed
// out, unchanged, says why it is not ready, and refuses new computations.
func TestAFrozenAgentKeepsServingTheDeliveredPathsAndRefusesNewOnes(t *testing.T) {
	st := startSLStack(t)
	cl, res := st.session()
	epoch := res.GetTopologyVersion().GetEpoch()
	seq := res.GetTopologyVersion().GetSequence()

	st.loseBoth()
	st.clk.Advance(10 * time.Minute) // no time limit

	// A new request is refused, with UNAVAILABLE and REASON_DRAINING, and the
	// reason is the freeze.
	_, err := st.request("plain")
	if status.Code(err) != codes.Unavailable || !strings.Contains(status.Convert(err).Message(), "no topology source; frozen since 2026-12-30T04:00:") {
		t.Fatalf("a new request while frozen: %v", err)
	}
	var detail *commonpb.ErrorDetail
	for _, d := range status.Convert(err).Details() {
		if ed, ok := d.(*commonpb.ErrorDetail); ok {
			detail = ed
		}
	}
	if detail == nil || detail.GetReason() != commonpb.Reason_REASON_DRAINING {
		t.Errorf("the refusal carries %v, want REASON_DRAINING", detail)
	}
	// In the session, too: a PathResponse error with the same reason.
	r := cl.ask(t, pathReq("new", toAddress(h2), "plain"))
	if r.GetError() == nil || r.GetError().GetReason() != commonpb.Reason_REASON_DRAINING {
		t.Errorf("a new request in a session: %v", r)
	}
	// What was handed out is renewed and polled, from the frozen graph.
	if rr := cl.renew(t, res.GetLease().GetLeaseId()); len(rr.GetRenewed()) != 1 {
		t.Errorf("the lease was not renewed: %v", rr)
	}
	poll, err := st.api.PollUpdates(withToken(st.ctx, hostToken), &endpointpb.PollUpdatesRequest{
		PathIds: []string{res.GetPathId()}, SinceTopologySequence: seq, SinceTopologyEpoch: epoch})
	if err != nil || len(poll.GetUpdates()) != 0 || poll.GetTopologyEpoch() != epoch {
		t.Errorf("a poll while frozen: %v, %v", poll, err)
	}
	if got := drainUpdates(t, cl); len(got) != 0 {
		t.Errorf("updates pushed while frozen: %v", got)
	}
	// The metrics say so.
	if fs := st.feed.Status(); !fs.Frozen || fs.FrozenSeconds < 600 {
		t.Errorf("status %+v", fs)
	}
}

// A router that returns with the link missing from its dump: the link is swept
// at its End, the path over it is replaced once, and the agent is ready again.
func TestARouterReturningToAFrozenAgentReplacesThePathsThatChanged(t *testing.T) {
	st := startSLStack(t)
	cl, res := st.session()
	st.loseBoth()
	if _, err := st.request("plain"); status.Code(err) != codes.Unavailable {
		t.Fatalf("not refused while frozen: %v", err)
	}

	st.bring("r05", slapitest.DropLink(st.recs, 3, 4))
	st.clk.Advance(2 * time.Second) // r06's passed hold-down is settled now a router is live
	waitFor(t, func() bool { return !st.feed.Status().Frozen })

	// The sweep that produces the replacement is applied by the feed's loop,
	// which on a loaded machine can run after the agent unfroze, so wait for
	// the first update before counting, then check that no second one follows.
	ups := awaitUpdate(t, cl)
	ups = append(ups, drainUpdates(t, cl)...)
	if len(ups) != 1 {
		t.Fatalf("%d updates, want one replacement: %v", len(ups), ups)
	}
	u := ups[0]
	if u.GetPathId() != res.GetPathId() || u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE ||
		u.GetReplacement().GetPrimary()[0].GetSrv6().GetOuterDestination() != "fc00:0:7::" {
		t.Errorf("update %v", u)
	}
	// New computations work again, and see the swept topology.
	var got string
	waitFor(t, func() bool {
		resp, err := st.request("low-delay")
		if err != nil {
			return false
		}
		got = resp.GetResponse().GetResult().GetPrimary()[0].GetSrv6().GetOuterDestination()
		return true
	})
	if got != "fc00:0:7::" {
		t.Errorf("low-delay after the return: %s", got)
	}
}

// A router that returns with nothing changed replaces nothing.
func TestARouterReturningToAFrozenAgentWithNothingChangedReplacesNothing(t *testing.T) {
	st := startSLStack(t)
	cl, _ := st.session()
	st.loseBoth()

	st.bring("r06", st.recs)
	st.clk.Advance(2 * time.Second)
	waitFor(t, func() bool { return !st.feed.Status().Frozen })
	if ups := drainUpdates(t, cl); len(ups) != 0 {
		t.Errorf("%d updates after a return with nothing changed: %v", len(ups), ups)
	}
	resp, err := st.request("low-delay")
	if err != nil || resp.GetResponse().GetResult().GetPrimary()[0].GetSrv6().GetOuterDestination() != "fc00:0:3:7::" {
		t.Errorf("low-delay: %v, %v", resp, err)
	}
}
