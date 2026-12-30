// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
)

const (
	dest    = "fc00:0:107::1"
	prefix  = "fc00:0:107::/48"
	carrier = "fc00:0:3:4:5::"
)

func TestHelloDeclaresWhatTheHostCanDo(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	r.start()
	h := r.session().hello(t)
	c := h.GetCapabilities()
	if c.GetMaxSidDepth() != 8 || c.GetProgrammingTarget() != commonpb.ProgrammingTarget_PROGRAMMING_TARGET_LINUX_SEG6 {
		t.Errorf("capabilities %v", c)
	}
	wantFlavors := []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS}
	if !slices.Equal(c.GetEncapFlavors(), wantFlavors) {
		t.Errorf("flavors %v, reduced must come first", c.GetEncapFlavors())
	}
	if !slices.Equal(c.GetUsidModes(), []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA}) {
		t.Errorf("modes %v", c.GetUsidModes())
	}
	if f := c.GetUsidFormat(); f.GetLocatorBlockLength() != 32 || f.GetLocatorNodeLength() != 16 {
		t.Errorf("format %v is not F3216", f)
	}
	if !slices.Equal(h.GetSourceAddresses(), []string{"fc00:0:1::1"}) || h.GetEndpointName() != "host-a" || h.GetAgentVersion() == "" {
		t.Errorf("hello %v", h)
	}
	if c.GetFactoredSupported() || c.GetProbesSupported() {
		t.Error("the agent declares features it does not have")
	}
}

func TestRequestsAreBuiltFromTheRoutes(t *testing.T) {
	bw := uint64(5000)
	routes := []Route{
		{Name: "by-address", Address: netip.MustParseAddr(dest), IntentTemplate: "low", Interface: "eth1", Table: mainTable, BandwidthBps: &bw, Source: "fc00:0:1::1"},
		{Name: "by-prefix", Prefix: netip.MustParsePrefix("2001:db8::/32"), IntentTemplate: "low", Interface: "eth1", Table: mainTable},
		{Name: "by-service", Service: "llm", IntentTemplate: "gold", Interface: "eth1", Table: mainTable},
	}
	r := newRig(t, testConfig(), routes...)
	r.start()
	s := r.session()
	s.hello(t)
	got := map[string]*endpointpb.PathRequest{}
	for range routes {
		req := s.recv(t).GetPathRequest()
		got[req.GetRequestId()] = req
	}
	if g := got["by-address"]; g.GetDestination().GetAddress() != dest || g.GetIntentTemplate().GetName() != "low" || g.GetBandwidthBps() != 5000 || g.GetSourceAddress() != "fc00:0:1::1" {
		t.Errorf("by-address %v", g)
	}
	if g := got["by-prefix"]; g.GetDestination().GetPrefix() != "2001:db8::/32" || g.BandwidthBps != nil {
		t.Errorf("by-prefix %v", g)
	}
	if g := got["by-service"]; g.GetDestination().GetServiceName() != "llm" || g.GetIntentTemplate().GetName() != "gold" {
		t.Errorf("by-service %v", g)
	}
}

func TestAnAnswerIsProgrammedIntoTheKernel(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	r.install("a", r.pathResult("path1", "lease1", prefix, carrier, "fc00:0:9::"))
	kr, ok := r.kernel.route(mainTable, prefix)
	if !ok {
		t.Fatal("no route")
	}
	if kr.Mode != ModeEncapRed || kr.Interface != "eth1" || !slices.Equal(kr.Segments, []netip.Addr{netip.MustParseAddr(carrier), netip.MustParseAddr("fc00:0:9::")}) {
		t.Errorf("route %+v", kr)
	}
}

func TestLeasesAreRenewedAndExtended(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))

	r.clock.advance(19 * time.Second)
	r.settle() // not due yet: nothing is sent
	r.clock.advance(time.Second)
	r.tick()
	renew := s.recv(t).GetRenew()
	if len(renew.GetRenewals()) != 1 || renew.GetRenewals()[0].GetLeaseId() != "lease1" {
		t.Fatalf("renew %v", renew)
	}
	// Not due again until the answer, so a slow answer is not renewed over.
	r.settle()
	if got := r.agent.slots[0].held.nextRenew; !got.Equal(r.clock.Now().Add(20 * time.Second)) {
		t.Errorf("next renewal at %v, want 20 s after this one", got)
	}
	// Answered with a fresh lease; the route stays and the next renewal is
	// 20 s after this one.
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_RenewResult{RenewResult: &endpointpb.RenewResult{
		Renewed: []*commonpb.Lease{{LeaseId: "lease1", ExpiresAt: timestamppb.New(r.clock.Now().Add(60 * time.Second)), RenewInterval: durationpb.New(20 * time.Second)}}}}})
	r.settle()
	r.clock.advance(59 * time.Second)
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); !ok {
		t.Error("the route went before the renewed lease ran out")
	}
}

func TestARouteGoesWhenItsLeaseRunsOut(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.clock.advance(60 * time.Second)
	r.tick()
	// With the route gone the agent asks for the path again, and does not
	// renew a lease that has already run out.
	if got := s.recv(t).GetPathRequest().GetRequestId(); got != "a" {
		t.Errorf("the agent did not ask for the path again (%q)", got)
	}
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); ok {
		t.Error("the route outlived its lease")
	}
}

func TestTheAgentSaysALeaseExpired(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_RenewResult{RenewResult: &endpointpb.RenewResult{ExpiredLeaseIds: []string{"lease1"}}}})
	if r.kernel.count() != 0 {
		t.Error("the route stayed after its lease was reported expired")
	}
	r.tick() // the next tick asks again
	if s.recv(t).GetPathRequest().GetRequestId() != "a" {
		t.Error("no new request")
	}
}

func TestAReplacementIsInstalledBeforeTheOldPathGoes(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	before := r.kernel.opCount()
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathUpdate{PathUpdate: &endpointpb.PathUpdate{
		PathId: "path1", Kind: endpointpb.UpdateKind_UPDATE_KIND_REPLACE, Replacement: r.pathResult("path2", "lease2", prefix, "fc00:0:6:4::")}}})
	r.settle()
	// One atomic replace of the same prefix: no gap, no delete.
	if ops := r.kernel.opsSince(before); len(ops) != 1 || !strings.HasPrefix(ops[0], "replace") {
		t.Errorf("kernel operations %v", ops)
	}
	kr, _ := r.kernel.route(mainTable, prefix)
	if kr.Segments[0] != netip.MustParseAddr("fc00:0:6:4::") {
		t.Errorf("route %+v", kr)
	}
	if rel := s.recv(t).GetRelease(); !slices.Equal(rel.GetLeaseIds(), []string{"lease1"}) {
		t.Errorf("release %v, want the old lease", rel)
	}
	// The new lease is the one renewed.
	r.clock.advance(20 * time.Second)
	r.tick()
	if got := s.recv(t).GetRenew().GetRenewals(); len(got) != 1 || got[0].GetLeaseId() != "lease2" {
		t.Errorf("renewals %v", got)
	}
}

func TestAReplacementForAnotherPrefixRemovesTheOldRoute(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathUpdate{PathUpdate: &endpointpb.PathUpdate{
		PathId: "path1", Kind: endpointpb.UpdateKind_UPDATE_KIND_REPLACE, Replacement: r.pathResult("path2", "lease2", "fc00:0:107::/64", carrier)}}})
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); ok {
		t.Error("the old route stayed")
	}
	if _, ok := r.kernel.route(mainTable, "fc00:0:107::/64"); !ok {
		t.Error("the new route is missing")
	}
}

func TestAWithdrawalRemovesTheRouteAndAsksAgainLater(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathUpdate{PathUpdate: &endpointpb.PathUpdate{
		PathId: "path1", Kind: endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW, Reason: commonpb.Reason_REASON_NO_PATH}}})
	r.settle()
	if r.kernel.count() != 0 {
		t.Error("the route stayed after a withdrawal")
	}
	if rel := s.recv(t).GetRelease(); !slices.Equal(rel.GetLeaseIds(), []string{"lease1"}) {
		t.Errorf("release %v", rel)
	}
	// Not asked again at once, so a flapping path is not requested in a loop.
	r.clock.advance(9 * time.Second)
	r.settle()
	if r.agent.slots[0].inflight {
		t.Error("asked again before the retry interval")
	}
	r.clock.advance(time.Second)
	r.tick()
	if s.recv(t).GetPathRequest().GetRequestId() != "a" {
		t.Error("no new request after the retry interval")
	}
}

func TestARefusedPathIsRetriedLater(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	r.start()
	s := r.session()
	s.hello(t)
	s.recv(t)
	r.deliver(s, refuse("a", commonpb.Reason_REASON_OUT_OF_POLICY))
	if r.kernel.count() != 0 {
		t.Error("a route without a path")
	}
	r.clock.advance(9 * time.Second)
	r.settle()
	if r.agent.slots[0].inflight {
		t.Error("asked again before the retry interval")
	}
	r.clock.advance(time.Second)
	r.tick()
	if s.recv(t).GetPathRequest().GetRequestId() != "a" {
		t.Error("no new request after the retry interval")
	}
}

func TestWhatTheHostCannotProgramIsRefusedAndReleased(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*commonpb.PathResult)
	}{
		{"binding SID", func(r *commonpb.PathResult) {
			r.Primary = []*commonpb.Instruction{{Kind: &commonpb.Instruction_BindingSid{BindingSid: &commonpb.BindingSidInstruction{BindingSid: "fc00::1"}}}}
		}},
		{"two primaries", func(r *commonpb.PathResult) { r.Primary = append(r.Primary, r.Primary[0]) }},
		{"undeclared flavor", func(r *commonpb.PathResult) {
			r.Primary[0].GetSrv6().EncapFlavor = commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2
		}},
		{"too many segments", func(r *commonpb.PathResult) {
			in := r.Primary[0].GetSrv6()
			for range 9 {
				in.Segments = append(in.Segments, "fc00:0:9::")
			}
		}},
		{"an IPv4 segment", func(r *commonpb.PathResult) {
			r.Primary[0].GetSrv6().Segments = []string{"10.0.0.1"}
			r.Primary[0].GetSrv6().OuterDestination = "10.0.0.1"
		}},
		{"outer destination is not the first segment", func(r *commonpb.PathResult) { r.Primary[0].GetSrv6().OuterDestination = "fc00:0:9::" }},
		{"no segments", func(r *commonpb.PathResult) { r.Primary[0].GetSrv6().Segments = nil }},
		{"a default route", func(r *commonpb.PathResult) { r.DestinationPrefix = "::/0" }},
		{"a prefix that does not cover the address", func(r *commonpb.PathResult) { r.DestinationPrefix = "fc00:0:108::/48" }},
		{"a prefix that is not a prefix", func(r *commonpb.PathResult) { r.DestinationPrefix = "nonsense" }},
		{"a prefix that covers the TE agent", func(r *commonpb.PathResult) { r.DestinationPrefix = "fc00:0:107::/48" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			rt := route("a", dest, "p")
			if tc.name == "a prefix that covers the TE agent" {
				cfg.Agents = []string{"[fc00:0:107::99]:8444"}
			}
			r := newRig(t, cfg, rt)
			r.start()
			s := r.session()
			s.hello(t)
			s.recv(t)
			res := r.pathResult("path1", "lease1", prefix, carrier)
			tc.mutate(res)
			r.deliver(s, answer("a", res))
			r.settle()
			if r.kernel.count() != 0 || r.kernel.opCount() != 0 {
				t.Errorf("the kernel was touched: %v", r.kernel.opsSince(0))
			}
			if rel := s.recv(t).GetRelease(); !slices.Equal(rel.GetLeaseIds(), []string{"lease1"}) {
				t.Errorf("release %v: the lease of a refused path must be released", rel)
			}
		})
	}
}

func TestAPrefixRequestOnlyAcceptsAnswersInsideIt(t *testing.T) {
	rt := Route{Name: "a", Prefix: netip.MustParsePrefix("fc00:0:100::/48"), IntentTemplate: "p", Interface: "eth1", Table: mainTable}
	for _, tc := range []struct {
		prefix string
		ok     bool
	}{{"fc00:0:100::/48", true}, {"fc00:0:100:1::/64", true}, {"fc00:0:100::/40", false}, {"fc00:0:108::/48", false}} {
		t.Run(tc.prefix, func(t *testing.T) {
			r := newRig(t, testConfig(), rt)
			r.start()
			s := r.session()
			s.hello(t)
			s.recv(t)
			r.deliver(s, answer("a", r.pathResult("path1", "lease1", tc.prefix, carrier)))
			r.settle()
			if got := r.kernel.count() == 1; got != tc.ok {
				t.Errorf("programmed=%t, want %t", got, tc.ok)
			}
		})
	}
}

func TestAKernelFailureReleasesTheLease(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	r.kernel.failReplac = errors.New("no such device")
	r.start()
	s := r.session()
	s.hello(t)
	s.recv(t)
	r.deliver(s, answer("a", r.pathResult("path1", "lease1", prefix, carrier)))
	if rel := s.recv(t).GetRelease(); !slices.Equal(rel.GetLeaseIds(), []string{"lease1"}) {
		t.Errorf("release %v", rel)
	}
}

func TestAReplacementThatCannotBeProgrammedWithdrawsTheOldPath(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	res := r.pathResult("path2", "lease2", prefix, carrier)
	res.Primary[0].GetSrv6().EncapFlavor = commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2
	r.deliver(s, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathUpdate{PathUpdate: &endpointpb.PathUpdate{
		PathId: "path1", Kind: endpointpb.UpdateKind_UPDATE_KIND_REPLACE, Replacement: res}}})
	r.settle()
	if r.kernel.count() != 0 {
		t.Error("the old route stayed although the server said it is no longer right")
	}
	released := []string{s.recv(t).GetRelease().GetLeaseIds()[0], s.recv(t).GetRelease().GetLeaseIds()[0]}
	slices.Sort(released)
	if !slices.Equal(released, []string{"lease1", "lease2"}) {
		t.Errorf("released %v, want both leases", released)
	}
}

func TestAReconnectReplaysWhatIsInstalled(t *testing.T) {
	cfg := testConfig()
	cfg.Agents = []string{"127.0.0.1:1", "127.0.0.1:2"}
	r := newRig(t, cfg, route("a", dest, "p"))
	bw := uint64(77)
	r.agent.slots[0].spec.BandwidthBps = &bw
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	s.close() // the agent goes away

	s2 := r.session()
	s2.hello(t)
	rp := s2.recv(t).GetReplay()
	if len(rp.GetInstalled()) != 1 {
		t.Fatalf("replay %v", rp)
	}
	ip := rp.GetInstalled()[0]
	if ip.GetPathId() != "path1" || ip.GetLeaseId() != "lease1" || ip.GetDestinationPrefix() != prefix || ip.GetIntentTemplate().GetName() != "p" ||
		ip.GetSourceAddress() != "fc00:0:1::1" || ip.GetBandwidthBps() != 77 || ip.GetTopologySequence() != 7 || len(ip.GetInstructions()) != 1 {
		t.Errorf("installed path %v", ip)
	}
	// The next agent in the list was tried, not the one that failed.
	r.dialMu.Lock()
	dials := slices.Clone(r.dials)
	r.dialMu.Unlock()
	if !slices.Equal(dials, []string{"127.0.0.1:1", "127.0.0.1:2"}) {
		t.Errorf("dialled %v", dials)
	}
	// Kept: the route stays, and nothing is requested.
	r.deliver(s2, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_ReplayResult{ReplayResult: &endpointpb.ReplayResult{KeptPathIds: []string{"path1"}}}})
	if _, ok := r.kernel.route(mainTable, prefix); !ok {
		t.Error("a kept path lost its route")
	}
}

func TestAReplayCanReplaceOrWithdraw(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"), route("b", "fc00:0:108::1", "p"))
	r.start()
	s := r.session()
	s.hello(t)
	for range 2 {
		req := s.recv(t).GetPathRequest()
		pfx := map[string]string{"a": prefix, "b": "fc00:0:108::/48"}[req.GetRequestId()]
		r.deliver(s, answer(req.GetRequestId(), r.pathResult("path-"+req.GetRequestId(), "lease-"+req.GetRequestId(), pfx, carrier)))
	}
	r.settle()
	s.close()

	s2 := r.session()
	s2.hello(t)
	if n := len(s2.recv(t).GetReplay().GetInstalled()); n != 2 {
		t.Fatalf("%d installed paths replayed", n)
	}
	r.deliver(s2, &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_ReplayResult{ReplayResult: &endpointpb.ReplayResult{
		Updates: []*endpointpb.PathUpdate{
			{PathId: "path-a", Kind: endpointpb.UpdateKind_UPDATE_KIND_REPLACE, Replacement: r.pathResult("path-a2", "lease-a2", prefix, "fc00:0:6:4::")},
			{PathId: "path-b", Kind: endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW, Reason: commonpb.Reason_REASON_NO_PATH},
		}}}})
	r.settle()
	if kr, _ := r.kernel.route(mainTable, prefix); kr.Segments[0] != netip.MustParseAddr("fc00:0:6:4::") {
		t.Errorf("a: %+v", kr)
	}
	if _, ok := r.kernel.route(mainTable, "fc00:0:108::/48"); ok {
		t.Error("b stayed after a withdrawal in the replay")
	}
}

func TestLeasesKeepRunningOutWhileDisconnected(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.dialMu.Lock()
	r.dialOK = func(string) error { return errors.New("unreachable") }
	r.dialMu.Unlock()
	s.close()

	// The host cannot reach any agent; time passes.
	r.clock.advance(59 * time.Second)
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); !ok {
		t.Error("the route went before its lease ran out")
	}
	r.clock.advance(time.Second)
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); ok {
		t.Error("the route outlived its lease with no agent reachable")
	}
}

func TestStartRemovesRoutesLeftByAnEarlierRun(t *testing.T) {
	cfg := testConfig()
	rt := route("a", dest, "p")
	rt.Table = 100
	r := newRig(t, cfg, rt)
	stale := KernelRoute{Prefix: netip.MustParsePrefix("2001:db8::/32"), Table: mainTable, Interface: "eth1", Mode: ModeEncap, Segments: []netip.Addr{netip.MustParseAddr(carrier)}}
	staleOther := stale
	staleOther.Table = 100
	staleElsewhere := stale
	staleElsewhere.Table = 200 // a table the agent does not manage
	for _, k := range []KernelRoute{stale, staleOther, staleElsewhere} {
		_ = r.kernel.Replace(k)
	}
	r.start()
	r.session().hello(t)
	if _, ok := r.kernel.route(mainTable, "2001:db8::/32"); ok {
		t.Error("a stale route in the default table stayed")
	}
	if _, ok := r.kernel.route(100, "2001:db8::/32"); ok {
		t.Error("a stale route in a route's table stayed")
	}
	if _, ok := r.kernel.route(200, "2001:db8::/32"); !ok {
		t.Error("a route in a table the agent does not manage was removed")
	}
}

func TestStoppingReturnsTheHostToNaturalRouting(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.stop()
	if r.kernel.count() != 0 {
		t.Error("the agent left its routes behind")
	}
}

func TestANewAgentNeedsAKernel(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Error("an agent without a kernel was accepted")
	}
}

func TestAFlavorTheHostDidNotDeclareIsRefused(t *testing.T) {
	cfg := testConfig()
	cfg.EncapFlavors = []string{"h-encaps"}
	r := newRig(t, cfg, route("a", dest, "p"))
	r.start()
	s := r.session()
	s.hello(t)
	s.recv(t)
	r.deliver(s, answer("a", r.pathResult("path1", "lease1", prefix, carrier))) // reduced, which was not declared
	if r.kernel.opCount() != 0 {
		t.Error("an undeclared flavor was programmed")
	}
	if rel := s.recv(t).GetRelease(); !slices.Equal(rel.GetLeaseIds(), []string{"lease1"}) {
		t.Errorf("release %v", rel)
	}
}

// A TE agent whose topology is frozen refuses new sessions with UNAVAILABLE
// and REASON_DRAINING, and an endpoint keeps the routes it has until their
// leases end: the answers are refused, the routes are not withdrawn.
func TestAnEndpointKeepsItsRoutesWhileTheAgentRefusesItWithUnavailable(t *testing.T) {
	r := newRig(t, testConfig(), route("a", dest, "p"))
	s := r.install("a", r.pathResult("path1", "lease1", prefix, carrier))
	r.server.refuse = func() error {
		st, err := status.New(codes.Unavailable, "the agent is not ready: topology (feed: service-layer: no topology source; frozen since 2026-12-30T04:00:31Z)").
			WithDetails(&commonpb.ErrorDetail{Reason: commonpb.Reason_REASON_DRAINING, Message: "frozen"})
		if err != nil {
			t.Error(err)
		}
		return st.Err()
	}
	s.close()
	for range 5 { // the agent tries again, and is refused each time
		r.clock.advance(10 * time.Second)
		r.settle()
		if _, ok := r.kernel.route(mainTable, prefix); !ok {
			t.Fatal("the route went while the TE agent only refused to answer, before its lease ran out")
		}
	}
	r.clock.advance(15 * time.Second)
	r.settle()
	if _, ok := r.kernel.route(mainTable, prefix); ok {
		t.Error("the route outlived its lease")
	}
}
