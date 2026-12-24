// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"fmt"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
)

var bothModes = &commonpb.Capabilities{UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA}}

func plainIntentTemplates() []*registrypb.IntentTemplate {
	return []*registrypb.IntentTemplate{{Name: "plain"}, {Name: "narrow-only"}}
}

func hello(router int) *endpointpb.Hello {
	return &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(router)}}
}

func toAddress(a string) *commonpb.Destination {
	return &commonpb.Destination{Target: &commonpb.Destination_Address{Address: a}}
}

func pathReq(id string, dest *commonpb.Destination, intentTemplate string) *endpointpb.PathRequest {
	return &endpointpb.PathRequest{RequestId: id, Destination: dest, Template: &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: intentTemplate}}}
}

// ask sends a path request on a session and returns the response.
func (c *client) ask(t *testing.T, req *endpointpb.PathRequest) *endpointpb.PathResponse {
	t.Helper()
	c.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_PathRequest{PathRequest: req}})
	r := c.recv(t).GetPathResponse()
	if r == nil {
		t.Fatal("the response is not a PathResponse")
	}
	if r.GetRequestId() != req.GetRequestId() {
		t.Fatalf("response is for request %q, want %q", r.GetRequestId(), req.GetRequestId())
	}
	return r
}

func (c *client) renew(t *testing.T, ids ...string) *endpointpb.RenewResult {
	t.Helper()
	var rs []*endpointpb.LeaseRenewal
	for _, id := range ids {
		rs = append(rs, &endpointpb.LeaseRenewal{LeaseId: id})
	}
	c.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{Renewals: rs}}})
	return c.recv(t).GetRenewResult()
}

// finish closes the client's side and waits for the server to end the session,
// which has unregistered it and detached its leases by the time it does.
func (c *client) finish(t *testing.T) codes.Code {
	t.Helper()
	_ = c.stream.CloseSend()
	return c.recvErr(t)
}

func TestAuthentication(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	unary := func(token string) codes.Code {
		ctx := t.Context()
		if token != "" {
			ctx = withToken(ctx, token)
		}
		_, err := e.client.RenewLeases(ctx, &endpointpb.RenewLeasesRequest{})
		return status.Code(err)
	}
	if got := unary(""); got != codes.Unauthenticated {
		t.Errorf("no token: %v", got)
	}
	if got := unary("wrong"); got != codes.Unauthenticated {
		t.Errorf("wrong token: %v", got)
	}
	if got := unary(hostToken); got != codes.OK {
		t.Errorf("good token: %v", got)
	}
	cl := e.dial(t, "wrong")
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	if got := cl.recvErr(t); got != codes.Unauthenticated {
		t.Errorf("stream with a wrong token: %v", got)
	}
	// An identity service that answers with no principal does not let anyone in.
	e.id.setEmpty(true)
	if got := unary(hostToken); got != codes.Unauthenticated {
		t.Errorf("empty principal: %v", got)
	}
	e.id.setEmpty(false)
	// An identity service that cannot be reached is not a bad credential.
	e.id.setDown(true)
	if got := unary(hostToken); got != codes.Unavailable {
		t.Errorf("identity down: %v, want Unavailable", got)
	}
}

func TestSessionProtocol(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	t.Run("welcome", func(t *testing.T) {
		cl := e.dial(t, hostToken)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
		w := cl.recv(t).GetWelcome()
		if w.GetSessionId() == "" || w.GetHeartbeatInterval().AsDuration() != 30*time.Second || w.GetTopologySequence() != e.net.Graph.Sequence() {
			t.Errorf("welcome %v", w)
		}
	})
	rejected := map[string]struct {
		msgs []*endpointpb.SessionRequest
		want codes.Code
	}{
		"first message is not Hello": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}},
		}, codes.InvalidArgument},
		"empty message": {[]*endpointpb.SessionRequest{{}}, codes.InvalidArgument},
		"second Hello": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}},
			{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}},
		}, codes.InvalidArgument},
		"Replay after a request": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}},
			{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{}}},
			{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{}}},
		}, codes.InvalidArgument},
		"source outside policy": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{SourceAddresses: []string{"2001:db8::1"}}}},
		}, codes.PermissionDenied},
		"no source address": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{}}},
		}, codes.InvalidArgument},
		"garbage source address": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{SourceAddresses: []string{"nope"}}}},
		}, codes.InvalidArgument},
		"an SID depth no SRH can hold": {[]*endpointpb.SessionRequest{
			{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{SourceAddresses: []string{loopback(1)}, Capabilities: &commonpb.Capabilities{MaxSidDepth: 1000}}}},
		}, codes.InvalidArgument},
	}
	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			cl := e.dial(t, hostToken)
			for _, m := range tc.msgs {
				cl.send(m)
			}
			if got := cl.recvErr(t); got != tc.want {
				t.Errorf("status %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("too many source addresses", func(t *testing.T) {
		h := hello(1)
		for range maxSourceAddresses {
			h.SourceAddresses = append(h.SourceAddresses, loopback(1))
		}
		cl := e.dial(t, hostToken)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: h}})
		if got := cl.recvErr(t); got != codes.InvalidArgument {
			t.Errorf("status %v", got)
		}
	})
	t.Run("an association group request is unimplemented and the stream stays open", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_AssociationGroupRequest{AssociationGroupRequest: &endpointpb.AssociationGroupRequest{RequestId: "g", WorkloadId: "w"}}})
		g := cl.recv(t).GetAssociationGroupResponse()
		if g.GetError().GetReason() != commonpb.Reason_REASON_UNIMPLEMENTED || g.GetRequestId() != "g" || g.GetWorkloadId() != "w" {
			t.Errorf("association group response %v", g)
		}
		if r := cl.ask(t, pathReq("after", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
			t.Errorf("a path request after an association group request failed: %v", r)
		}
	})
}

func TestPathRequests(t *testing.T) {
	e := newEnv(t, setup{
		dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(),
		services: map[string]string{"llm": "fc00:0:4::1/128", "dark": "fc00:0:99::/48"},
	})
	service := func(n string) *commonpb.Destination {
		return &commonpb.Destination{Target: &commonpb.Destination_ServiceName{ServiceName: n}}
	}
	long := make([]byte, maxIDLen+1)
	for i := range long {
		long[i] = 'x'
	}
	undeclared := pathReq("r", toAddress(loopback(4)), "plain")
	undeclared.SourceAddress = loopback(9)
	tests := []struct {
		name   string
		token  string
		req    *endpointpb.PathRequest
		reason commonpb.Reason // the error's reason; unspecified with msg means a malformed request
		msg    string
	}{
		{"an address", hostToken, pathReq("r", toAddress(loopback(4)), "plain"), 0, ""},
		{"a prefix inside an advertised one", hostToken, pathReq("r", &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: "fc00:0:4::1/128"}}, "plain"), 0, ""},
		{"a service name", hostToken, pathReq("r", service("llm"), "plain"), 0, ""},
		{"a service whose prefix is not advertised", hostToken, pathReq("r", service("dark"), "plain"), commonpb.Reason_REASON_NO_PATH, "x"},
		{"an unknown service", hostToken, pathReq("r", service("nope"), "plain"), commonpb.Reason_REASON_NO_PATH, "x"},
		{"a destination nobody advertises", hostToken, pathReq("r", toAddress("fc00:0:99::1"), "plain"), commonpb.Reason_REASON_NO_PATH, "x"},
		{"a destination outside policy is denied, not 'no path'", otherToken, pathReq("r", toAddress("10.0.0.4"), "plain"), commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"an unadvertised destination outside policy is denied too", otherToken, pathReq("r", toAddress("2001:db8:ffff::1"), "plain"), commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"an intent template outside policy", narrowToken, pathReq("r", toAddress(loopback(4)), "plain"), commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"a destination outside policy for a narrow principal", narrowToken, pathReq("r", toAddress(loopback(5)), "narrow-only"), commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"a security group outside policy", hostToken, &endpointpb.PathRequest{RequestId: "r", Destination: toAddress(loopback(4)), Template: &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: "plain"}}, SecurityGroup: "db"}, commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"a security group inside policy", hostToken, &endpointpb.PathRequest{RequestId: "r", Destination: toAddress(loopback(4)), Template: &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: "plain"}}, SecurityGroup: "web"}, 0, ""},
		{"a source the session did not declare", hostToken, undeclared, commonpb.Reason_REASON_OUT_OF_POLICY, "x"},
		{"an intent template policy allows but the registry lacks", hostToken, pathReq("r", toAddress(loopback(4)), "ghost"), commonpb.Reason_REASON_INVALID_REQUEST, "unknown intent template"},
		{"no destination", hostToken, pathReq("r", nil, "plain"), commonpb.Reason_REASON_INVALID_REQUEST, "a destination is required"},
		{"no intent template", hostToken, pathReq("r", toAddress(loopback(4)), ""), commonpb.Reason_REASON_INVALID_REQUEST, "a valid intent template name is required"},
		{"a garbage destination", hostToken, pathReq("r", toAddress("not-an-ip"), "plain"), commonpb.Reason_REASON_INVALID_REQUEST, "invalid address: \"not-an-ip\""},
		{"a request ID that is too long", hostToken, pathReq(string(long), toAddress(loopback(4)), "plain"), commonpb.Reason_REASON_INVALID_REQUEST, "request_id is too long or not printable"},
		{"an untrusted endpoint", tier3Token, pathReq("r", toAddress(loopback(4)), "plain"), commonpb.Reason_REASON_UNIMPLEMENTED, "x"},
		{"a destination on the source's own router", hostToken, pathReq("r", toAddress(loopback(1)), "plain"), 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cl := e.open(t, tc.token, hello(1))
			r := cl.ask(t, tc.req)
			if tc.reason == 0 && tc.msg == "" {
				if r.GetResult() == nil {
					t.Fatalf("want a path, got %v", r)
				}
				return
			}
			got := r.GetError()
			if got == nil {
				t.Fatalf("want an error, got a path")
			}
			if got.GetReason() != tc.reason {
				t.Errorf("reason %v, want %v (%s)", got.GetReason(), tc.reason, got.GetMessage())
			}
			if tc.msg != "x" && got.GetMessage() != tc.msg {
				t.Errorf("message %q, want %q", got.GetMessage(), tc.msg)
			}
		})
	}
	t.Run("a destination on the source's own router has no instruction", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		res := cl.ask(t, pathReq("r", toAddress(loopback(1)), "plain")).GetResult()
		if len(res.GetPrimary()) != 0 || res.GetLease().GetLeaseId() == "" || res.GetMetrics().GetHopCount() != 0 {
			t.Errorf("result %v", res)
		}
	})
	t.Run("the result carries metrics and no topology", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		res := cl.ask(t, pathReq("r", toAddress(loopback(18)), "plain")).GetResult()
		if m := res.GetMetrics(); m.GetHopCount() != 2 || m.GetIgpMetric() == 0 {
			t.Errorf("metrics %v", m)
		}
		if res.GetDebug() != nil {
			t.Error("debug info without debug mode")
		}
		if res.GetIntentTemplate().GetName() != "plain" || res.GetSourceAddress() != loopback(1) {
			t.Errorf("echoed intent template or source: %v", res)
		}
	})
	t.Run("want_backup and want_factored are accepted and not honoured", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		req := pathReq("r", toAddress(loopback(4)), "plain")
		req.WantBackup, req.WantFactored = true, true
		res := cl.ask(t, req).GetResult()
		if res == nil || res.GetBackup() != nil || res.GetFactored() != nil {
			t.Errorf("result %v", res)
		}
	})
}

func TestAnycastTakesTheCheapestEgress(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	// Two prefixes, each advertised from two routers: the routers differ in
	// distance for the first, and are equally far for the second.
	pairs := map[string][2]int{"2001:db8:ac::/48": {18, 3}, "2001:db8:ad::/48": {3, 3}}
	els := e.net.Elements
	for pfx, r := range pairs {
		els = append(els, advertise(pfx, pfx, e.net.NodeKey[name(r[0])], e.net.NodeKey[name(r[1])])...)
	}
	if err := e.net.Graph.Load(2, els); err != nil {
		t.Fatal(err)
	}
	cl := e.open(t, hostToken, hello(1))
	unicast := func(r int) *commonpb.PathResult {
		res := cl.ask(t, pathReq("u", toAddress(loopback(r)), "plain")).GetResult()
		if res == nil {
			t.Fatalf("no path to router %d", r)
		}
		return res
	}
	far, near := unicast(18), unicast(3)
	if far.GetMetrics().GetIgpMetric() <= near.GetMetrics().GetIgpMetric() {
		t.Fatalf("the test needs router 18 farther than router 3: %d, %d", far.GetMetrics().GetIgpMetric(), near.GetMetrics().GetIgpMetric())
	}
	got := cl.ask(t, pathReq("any", toAddress("2001:db8:ac::1"), "plain")).GetResult()
	if got == nil || !sameInstructions(got.GetPrimary(), near.GetPrimary()) {
		t.Errorf("anycast chose %v, want the nearer router's %v", got.GetPrimary(), near.GetPrimary())
	}
	if got.GetDestinationPrefix() != "2001:db8:ac::/48" {
		t.Errorf("destination prefix %s", got.GetDestinationPrefix())
	}
}

func TestAnycastTieTakesTheLowerRouterKey(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	// xrd03 and xrd04 are both one hop from xrd01 at the same cost.
	els := append(e.net.Elements, advertise("2001:db8:ad::/48", "ad", e.net.NodeKey["xrd04"], e.net.NodeKey["xrd03"])...)
	if err := e.net.Graph.Load(2, els); err != nil {
		t.Fatal(err)
	}
	cl := e.open(t, hostToken, hello(1))
	lower := cl.ask(t, pathReq("3", toAddress(loopback(3)), "plain")).GetResult()
	higher := cl.ask(t, pathReq("4", toAddress(loopback(4)), "plain")).GetResult()
	if lower.GetMetrics().GetIgpMetric() != higher.GetMetrics().GetIgpMetric() || sameInstructions(lower.GetPrimary(), higher.GetPrimary()) {
		t.Fatalf("the test needs two equal-cost, different destinations")
	}
	got := cl.ask(t, pathReq("any", toAddress("2001:db8:ad::1"), "plain")).GetResult()
	if !sameInstructions(got.GetPrimary(), lower.GetPrimary()) {
		t.Errorf("a tie chose %v, want the lower router key's %v", got.GetPrimary(), lower.GetPrimary())
	}
}

func name(r int) string { return fmt.Sprintf("xrd%02d", r) }

func TestLeases(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{MaxLeasesPerPrincipal: 3}})
	cl := e.open(t, hostToken, hello(1))
	res := cl.ask(t, pathReq("a", toAddress(loopback(4)), "plain")).GetResult()
	lease := res.GetLease()
	if got := lease.GetExpiresAt().AsTime(); !got.Equal(e.clock.Now().Add(60 * time.Second)) {
		t.Errorf("expires %v, want 60 s from now", got)
	}
	if lease.GetRenewInterval().AsDuration() != 20*time.Second {
		t.Errorf("renew interval %v", lease.GetRenewInterval().AsDuration())
	}

	e.clock.Advance(30 * time.Second)
	r := cl.renew(t, lease.GetLeaseId(), "nope")
	if len(r.GetRenewed()) != 1 || !r.GetRenewed()[0].GetExpiresAt().AsTime().Equal(e.clock.Now().Add(60*time.Second)) {
		t.Errorf("renewed %v", r.GetRenewed())
	}
	if len(r.GetExpiredLeaseIds()) != 1 || r.GetExpiredLeaseIds()[0] != "nope" {
		t.Errorf("expired %v", r.GetExpiredLeaseIds())
	}

	t.Run("another principal cannot renew or release it", func(t *testing.T) {
		other := e.open(t, otherToken, hello(2))
		if r := other.renew(t, lease.GetLeaseId()); len(r.GetRenewed()) != 0 || len(r.GetExpiredLeaseIds()) != 1 {
			t.Errorf("renewed someone else's lease: %v", r)
		}
		other.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Release{Release: &endpointpb.Release{LeaseIds: []string{lease.GetLeaseId()}}}})
		if r := cl.renew(t, lease.GetLeaseId()); len(r.GetRenewed()) != 1 {
			t.Error("another principal released the lease")
		}
	})

	t.Run("a lease that lapses cannot be renewed", func(t *testing.T) {
		e.clock.Advance(61 * time.Second)
		if r := cl.renew(t, lease.GetLeaseId()); len(r.GetRenewed()) != 0 || len(r.GetExpiredLeaseIds()) != 1 {
			t.Errorf("renewed a lapsed lease: %v", r)
		}
		if e.svc.leases.size() != 0 {
			t.Errorf("%d leases left", e.svc.leases.size())
		}
	})

	t.Run("release", func(t *testing.T) {
		res := cl.ask(t, pathReq("b", toAddress(loopback(4)), "plain")).GetResult()
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Release{Release: &endpointpb.Release{LeaseIds: []string{res.GetLease().GetLeaseId()}, Drain: true}}})
		if r := cl.renew(t, res.GetLease().GetLeaseId()); len(r.GetExpiredLeaseIds()) != 1 {
			t.Errorf("a released lease renewed: %v", r)
		}
	})

	t.Run("sweep removes lapsed leases", func(t *testing.T) {
		cl.ask(t, pathReq("c", toAddress(loopback(4)), "plain"))
		e.clock.Advance(61 * time.Second)
		if n := e.svc.Sweep(); n != 1 {
			t.Errorf("swept %d", n)
		}
	})

	t.Run("a principal's paths are bounded", func(t *testing.T) {
		for i := range 3 {
			if r := cl.ask(t, pathReq("q", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
				t.Fatalf("path %d refused: %v", i, r)
			}
		}
		r := cl.ask(t, pathReq("q", toAddress(loopback(4)), "plain"))
		if r.GetError() == nil || e.svc.leases.size() != 3 {
			t.Errorf("a fourth path was issued: %v", r)
		}
		resp, err := e.client.RequestPath(withToken(t.Context(), hostToken), &endpointpb.RequestPathRequest{
			Capabilities: bothModes, SourceAddresses: []string{loopback(1)}, Request: pathReq("u", toAddress(loopback(4)), "plain"),
		})
		if err != nil || resp.GetResponse().GetError().GetReason() != commonpb.Reason_REASON_RESOURCE_EXHAUSTED {
			t.Errorf("unary over quota: %v, %v", resp, err)
		}
		if got := r.GetError().GetReason(); got != commonpb.Reason_REASON_RESOURCE_EXHAUSTED {
			t.Errorf("stream over quota: reason %v", got)
		}
	})
}

func TestSessionLeasesSurviveABriefDisconnect(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{LeaseDuration: 10 * time.Minute}})
	cl := e.open(t, hostToken, hello(1))
	res := cl.ask(t, pathReq("a", toAddress(loopback(4)), "plain")).GetResult()
	if code := cl.finish(t); code != codes.OK {
		t.Fatalf("session ended with %v", code)
	}
	e.clock.Advance(119 * time.Second)
	if e.svc.Sweep(); e.svc.leases.size() != 1 {
		t.Fatal("the lease of a dropped session was removed before the stale timeout")
	}
	e.clock.Advance(2 * time.Second)
	if e.svc.Sweep(); e.svc.leases.size() != 0 {
		t.Fatalf("the lease of a session gone for 121 s is still held")
	}
	_ = res

	// A reconnect inside the timeout takes the lease over.
	cl = e.open(t, hostToken, hello(1))
	res = cl.ask(t, pathReq("b", toAddress(loopback(4)), "plain")).GetResult()
	cl.finish(t)
	e.clock.Advance(100 * time.Second)
	cl = e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	cl.recv(t)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: []*endpointpb.InstalledPath{installed(res)}}}})
	if rr := cl.recv(t).GetReplayResult(); len(rr.GetKeptPathIds()) != 1 {
		t.Fatalf("replay result %v", rr)
	}
	e.clock.Advance(100 * time.Second)
	if e.svc.Sweep(); e.svc.leases.size() != 1 {
		t.Error("a reattached lease was swept as stale")
	}
}

// installed is what an endpoint reports for a path it programmed.
func installed(r *commonpb.PathResult) *endpointpb.InstalledPath {
	return &endpointpb.InstalledPath{
		PathId: r.GetPathId(), LeaseId: r.GetLease().GetLeaseId(), Instructions: r.GetPrimary(),
		TopologySequence: r.GetTopologyVersion().GetSequence(), DestinationPrefix: r.GetDestinationPrefix(),
		IntentTemplate: r.GetIntentTemplate(), SourceAddress: r.GetSourceAddress(),
	}
}

func (c *client) replay(t *testing.T, paths ...*endpointpb.InstalledPath) *endpointpb.ReplayResult {
	t.Helper()
	c.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: paths}}})
	r := c.recv(t).GetReplayResult()
	if r == nil {
		t.Fatal("no ReplayResult")
	}
	return r
}

func TestReplay(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{MaxReplay: 5}})
	first := e.open(t, hostToken, hello(1))
	// Two paths that differ: one a uN, one a uA (a flex-algo 130 intent template).
	a := first.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()
	first.finish(t)

	reconnect := func(token string, h *endpointpb.Hello) *client {
		cl := e.dial(t, token)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: h}})
		cl.recv(t)
		return cl
	}

	t.Run("a path that is still right is kept", func(t *testing.T) {
		rr := reconnect(hostToken, hello(1)).replay(t, installed(a))
		if len(rr.GetKeptPathIds()) != 1 || rr.GetKeptPathIds()[0] != a.GetPathId() || len(rr.GetUpdates()) != 0 {
			t.Errorf("replay result %v", rr)
		}
	})
	t.Run("a path whose instructions differ is replaced under new IDs", func(t *testing.T) {
		stale := installed(a)
		stale.Instructions = []*commonpb.Instruction{{Kind: &commonpb.Instruction_Srv6{Srv6: &commonpb.Srv6Instruction{OuterDestination: "fc00:0:7::", Segments: []string{"fc00:0:7::"}}}}}
		rr := reconnect(hostToken, hello(1)).replay(t, stale)
		if len(rr.GetUpdates()) != 1 || len(rr.GetKeptPathIds()) != 0 {
			t.Fatalf("replay result %v", rr)
		}
		u := rr.GetUpdates()[0]
		if u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE || u.GetPathId() != a.GetPathId() {
			t.Fatalf("update %v", u)
		}
		n := u.GetReplacement()
		if n.GetPathId() == a.GetPathId() || n.GetLease().GetLeaseId() == a.GetLease().GetLeaseId() || !sameInstructions(n.GetPrimary(), a.GetPrimary()) {
			t.Errorf("replacement %v", n)
		}
	})
	t.Run("another principal cannot take over a lease", func(t *testing.T) {
		rr := reconnect(otherToken, hello(1)).replay(t, installed(a))
		if len(rr.GetKeptPathIds()) != 0 || len(rr.GetUpdates()) != 1 || rr.GetUpdates()[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
			t.Fatalf("replay result %v", rr)
		}
		if _, ok := e.svc.leases.get("host-b", a.GetLease().GetLeaseId()); ok {
			t.Error("host-b holds host-a's lease")
		}
		if l, ok := e.svc.leases.get("host-a", a.GetLease().GetLeaseId()); !ok || l.Replacement != "" && l.Replacement == rr.GetUpdates()[0].GetReplacement().GetPathId() {
			t.Errorf("host-a's lease was changed by host-b's replay: %+v", l)
		}
	})
	t.Run("a path under an intent template that is gone is withdrawn", func(t *testing.T) {
		gone := installed(a)
		gone.IntentTemplate = &commonpb.IntentTemplateRef{Name: "ghost"}
		rr := reconnect(hostToken, hello(1)).replay(t, gone)
		if u := rr.GetUpdates(); len(u) != 1 || u[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW || u[0].GetReason() != commonpb.Reason_REASON_NO_PATH {
			t.Errorf("updates %v", u)
		}
	})
	t.Run("a path policy no longer allows is withdrawn", func(t *testing.T) {
		p := installed(a)
		p.DestinationPrefix, p.IntentTemplate = "fc00:0:18::1/128", &commonpb.IntentTemplateRef{Name: "plain"}
		rr := reconnect(narrowToken, hello(1)).replay(t, p)
		if u := rr.GetUpdates(); len(u) != 1 || u[0].GetReason() != commonpb.Reason_REASON_OUT_OF_POLICY || u[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW {
			t.Errorf("updates %v", u)
		}
	})
	t.Run("a path to a destination nobody advertises is withdrawn", func(t *testing.T) {
		p := installed(a)
		p.DestinationPrefix = "fc00:0:99::1/128"
		rr := reconnect(hostToken, hello(1)).replay(t, p)
		if u := rr.GetUpdates(); len(u) != 1 || u[0].GetReason() != commonpb.Reason_REASON_NO_PATH {
			t.Errorf("updates %v", u)
		}
	})
	t.Run("a source the session did not declare is refused", func(t *testing.T) {
		p := installed(a)
		p.SourceAddress = loopback(9)
		cl := reconnect(hostToken, hello(1))
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: []*endpointpb.InstalledPath{p}}}})
		if got := cl.recvErr(t); got != codes.PermissionDenied {
			t.Errorf("status %v", got)
		}
	})
	t.Run("malformed installed paths are refused", func(t *testing.T) {
		for name, mutate := range map[string]func(*endpointpb.InstalledPath){
			"no lease ID":        func(p *endpointpb.InstalledPath) { p.LeaseId = "" },
			"no path ID":         func(p *endpointpb.InstalledPath) { p.PathId = "" },
			"no intent template": func(p *endpointpb.InstalledPath) { p.IntentTemplate = nil },
			"a garbage prefix":   func(p *endpointpb.InstalledPath) { p.DestinationPrefix = "nope" },
			"an overlong lease":  func(p *endpointpb.InstalledPath) { p.LeaseId = string(make([]byte, 200)) },
			"a control char ID":  func(p *endpointpb.InstalledPath) { p.PathId = "a\nb" },
			"a source that is x": func(p *endpointpb.InstalledPath) { p.SourceAddress = "x" },
		} {
			p := installed(a)
			mutate(p)
			cl := reconnect(hostToken, hello(1))
			cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: []*endpointpb.InstalledPath{p}}}})
			if got := cl.recvErr(t); got != codes.InvalidArgument {
				t.Errorf("%s: status %v", name, got)
			}
		}
	})
	t.Run("too many installed paths are refused", func(t *testing.T) {
		var many []*endpointpb.InstalledPath
		for range 6 {
			many = append(many, installed(a))
		}
		cl := reconnect(hostToken, hello(1))
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: many}}})
		if got := cl.recvErr(t); got != codes.InvalidArgument {
			t.Errorf("status %v", got)
		}
	})
	t.Run("an identity service that is down does not withdraw paths", func(t *testing.T) {
		cl := reconnect(hostToken, hello(1))
		e.id.setDown(true)
		defer e.id.setDown(false)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: []*endpointpb.InstalledPath{installed(a)}}}})
		if got := cl.recvErr(t); got != codes.Unavailable {
			t.Errorf("status %v, want Unavailable", got)
		}
	})
}

func TestPollUpdates(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: []*registrypb.IntentTemplate{{Name: "plain"}, {Name: "narrow-only"}}})
	unary := func(token string, ids ...string) (*endpointpb.PollUpdatesResponse, error) {
		return e.client.PollUpdates(withToken(t.Context(), token), &endpointpb.PollUpdatesRequest{PathIds: ids})
	}
	cl := e.open(t, hostToken, hello(1))
	res := cl.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()

	t.Run("a path that is still right gets no update", func(t *testing.T) {
		r, err := unary(hostToken, res.GetPathId())
		if err != nil || len(r.GetUpdates()) != 0 || r.GetTopologySequence() != e.net.Graph.Sequence() {
			t.Errorf("poll: %v, %v", r, err)
		}
	})
	t.Run("a path the agent does not know is withdrawn", func(t *testing.T) {
		r, err := unary(hostToken, "path-unknown")
		if err != nil || len(r.GetUpdates()) != 1 || r.GetUpdates()[0].GetReason() != commonpb.Reason_REASON_LEASE_EXPIRED || r.GetUpdates()[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW {
			t.Errorf("poll: %v, %v", r, err)
		}
	})
	t.Run("another principal's path looks unknown", func(t *testing.T) {
		r, _ := unary(otherToken, res.GetPathId())
		if len(r.GetUpdates()) != 1 || r.GetUpdates()[0].GetReason() != commonpb.Reason_REASON_LEASE_EXPIRED {
			t.Errorf("poll: %v", r)
		}
	})
	t.Run("a changed intent template replaces the path once", func(t *testing.T) {
		// "plain" now avoids the router the path crosses.
		via := e.net.NodeKey["xrd03"]
		changed := &registrypb.IntentTemplate{Name: "plain", NodeFilter: `node.key != "` + via + `"`}
		if err := e.svc.SetRegistry(nil, []*registrypb.IntentTemplate{changed, {Name: "narrow-only"}}); err != nil {
			t.Fatal(err)
		}
		r, err := unary(hostToken, res.GetPathId())
		if err != nil || len(r.GetUpdates()) != 1 {
			t.Fatalf("poll: %v, %v", r, err)
		}
		u := r.GetUpdates()[0]
		if u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE || u.GetPathId() != res.GetPathId() || u.GetReplacement().GetPathId() == res.GetPathId() {
			t.Fatalf("update %v", u)
		}
		if sameInstructions(u.GetReplacement().GetPrimary(), res.GetPrimary()) {
			t.Error("the replacement is the old path")
		}
		// Polling again before the endpoint switches must not issue another.
		r2, _ := unary(hostToken, res.GetPathId())
		if len(r2.GetUpdates()) != 1 || r2.GetUpdates()[0].GetReplacement().GetPathId() != u.GetReplacement().GetPathId() {
			t.Errorf("second poll issued a different replacement: %v", r2)
		}
		if e.svc.leases.size() != 2 {
			t.Errorf("%d leases, want the old and the new", e.svc.leases.size())
		}
		// The endpoint switches and releases the old path; the new one is right.
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Release{Release: &endpointpb.Release{LeaseIds: []string{res.GetLease().GetLeaseId()}}}})
		r3, _ := unary(hostToken, u.GetReplacement().GetPathId())
		if len(r3.GetUpdates()) != 0 {
			t.Errorf("the replacement needs an update: %v", r3)
		}
	})
	t.Run("a path with no route left is withdrawn", func(t *testing.T) {
		res2 := installedFor(t, e, "narrow-only", loopback(18))
		// Cut xrd18 off: remove every link that touches it.
		key := e.net.NodeKey["xrd18"]
		var kept = e.net.Elements[:0:0]
		for _, el := range e.net.Elements {
			if l := el.GetLink(); l != nil && (l.LocalNodeKey == key || l.RemoteNodeKey == key) {
				continue
			}
			kept = append(kept, el)
		}
		if err := e.net.Graph.Load(e.net.Graph.Sequence()+1, kept); err != nil {
			t.Fatal(err)
		}
		r, err := unary(hostToken, res2.GetPathId())
		if err != nil || len(r.GetUpdates()) != 1 || r.GetUpdates()[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW || r.GetUpdates()[0].GetReason() != commonpb.Reason_REASON_NO_PATH {
			t.Errorf("poll: %v, %v", r, err)
		}
	})
	t.Run("a lapsed lease is withdrawn", func(t *testing.T) {
		e.clock.Advance(2 * time.Minute)
		r, _ := unary(hostToken, res.GetPathId())
		if len(r.GetUpdates()) != 1 || r.GetUpdates()[0].GetReason() != commonpb.Reason_REASON_LEASE_EXPIRED {
			t.Errorf("poll: %v", r)
		}
	})
	t.Run("an identity service that is down does not withdraw paths", func(t *testing.T) {
		res := installedFor(t, e, "plain", loopback(4))
		e.id.setDown(true)
		defer e.id.setDown(false)
		_, err := e.client.PollUpdates(withToken(t.Context(), hostToken), &endpointpb.PollUpdatesRequest{PathIds: []string{res.GetPathId()}})
		// The interceptor itself needs the identity service, so the call fails
		// before the handler; call the handler's logic directly too.
		if status.Code(err) != codes.Unavailable {
			t.Errorf("status %v", err)
		}
		if _, aerr := e.svc.pollUpdates(t.Context(), "host-a", []string{res.GetPathId()}); aerr == nil || aerr.Code != codes.Unavailable {
			t.Errorf("pollUpdates with identity down: %v", aerr)
		}
	})
	t.Run("a poll lists a bounded number of paths", func(t *testing.T) {
		ids := make([]string, maxListLen+1)
		for i := range ids {
			ids[i] = "p"
		}
		if _, err := unary(hostToken, ids...); status.Code(err) != codes.InvalidArgument {
			t.Errorf("status %v", err)
		}
	})
}

// installedFor issues a path for host-a through the unary API and returns it.
func installedFor(t *testing.T, e *env, intentTemplate, dest string) *commonpb.PathResult {
	t.Helper()
	resp, err := e.client.RequestPath(withToken(t.Context(), hostToken), &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{loopback(1)}, Request: pathReq("x", toAddress(dest), intentTemplate),
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetResponse().GetResult() == nil {
		t.Fatalf("no path: %v", resp)
	}
	return resp.GetResponse().GetResult()
}

func TestRateLimits(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{RequestsPerSecond: 1, Burst: 2}})
	t.Run("a flooding session is refused, not closed", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		for i := range 2 {
			if r := cl.ask(t, pathReq("r", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
				t.Fatalf("request %d: %v", i, r)
			}
		}
		r := cl.ask(t, pathReq("flood", toAddress(loopback(4)), "plain"))
		if r.GetError().GetReason() != commonpb.Reason_REASON_RESOURCE_EXHAUSTED {
			t.Errorf("outcome %v", r)
		}
		e.clock.Advance(2 * time.Second)
		if r := cl.ask(t, pathReq("later", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
			t.Errorf("the stream did not recover: %v", r)
		}
	})
	t.Run("the limit refills with time", func(t *testing.T) {
		cl := e.open(t, hostToken, hello(1))
		cl.ask(t, pathReq("r", toAddress(loopback(4)), "plain"))
		cl.ask(t, pathReq("r", toAddress(loopback(4)), "plain"))
		e.clock.Advance(2 * time.Second)
		if r := cl.ask(t, pathReq("r", toAddress(loopback(4)), "plain")); r.GetResult() == nil {
			t.Errorf("after refill: %v", r)
		}
	})
	t.Run("unary calls are limited per principal", func(t *testing.T) {
		call := func(token string) codes.Code {
			_, err := e.client.RenewLeases(withToken(t.Context(), token), &endpointpb.RenewLeasesRequest{})
			return status.Code(err)
		}
		if first, second := call(otherToken), call(otherToken); first != codes.OK || second != codes.OK {
			t.Fatal("the burst was refused")
		}
		if got := call(otherToken); got != codes.ResourceExhausted {
			t.Errorf("third call: %v", got)
		}
		if got := call(hostToken); got != codes.OK {
			t.Errorf("another principal was limited: %v", got)
		}
	})
}

func TestSlowSessionIsClosed(t *testing.T) {
	s := &session{out: make(chan *endpointpb.SessionResponse, 1), done: make(chan struct{})}
	if !s.send(&endpointpb.SessionResponse{}) {
		t.Fatal("the first response did not fit")
	}
	if s.send(&endpointpb.SessionResponse{}) {
		t.Fatal("a response was queued past the bound")
	}
	select {
	case <-s.done:
	default:
		t.Fatal("the session was not failed")
	}
	if status.Code(s.err) != codes.Unavailable {
		t.Errorf("session error %v", s.err)
	}
	s.fail(status.Error(codes.Internal, "later")) // the first failure stands
	if status.Code(s.err) != codes.Unavailable {
		t.Errorf("a later failure replaced the first: %v", s.err)
	}
}

func TestPeerAddress(t *testing.T) {
	ctx := peer.NewContext(t.Context(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP("fc00:0:1::1"), Port: 5555}})
	if a, ok := peerAddr(ctx); !ok || a != "fc00:0:1::1" {
		t.Errorf("peer address %q, %v", a, ok)
	}
	if _, ok := peerAddr(t.Context()); ok {
		t.Error("an address without a peer")
	}
}

func TestDevModeUsesThePeerAddress(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates(), cfg: Config{DevMode: true}})
	// Over bufconn the peer has no host:port, so the fallback finds nothing and
	// the session is refused as having no source address.
	cl := e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{}}})
	if got := cl.recvErr(t); got != codes.InvalidArgument {
		t.Errorf("status %v", got)
	}
}

func TestClassCache(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	h := &endpointpb.Hello{Capabilities: bothModes, SourceAddresses: []string{loopback(1), "10.0.0.1"}}
	cl := e.open(t, hostToken, h)
	req := pathReq("a", toAddress(loopback(18)), "plain")
	cl.ask(t, req)
	if n := e.svc.state.Load().classes.size(); n != 1 {
		t.Fatalf("%d classes after one request", n)
	}
	// Another source on the same router, and another request, share the class.
	req.SourceAddress = "10.0.0.1"
	cl.ask(t, req)
	cl.ask(t, pathReq("b", toAddress(loopback(18)), "plain"))
	if n := e.svc.state.Load().classes.size(); n != 1 {
		t.Errorf("%d classes for one source router, egress and intent template", n)
	}
	// A different headend capability is a different class.
	other := e.open(t, hostToken, &endpointpb.Hello{Capabilities: &commonpb.Capabilities{MaxSidDepth: 2, UsidModes: bothModes.UsidModes}, SourceAddresses: []string{loopback(1)}})
	other.ask(t, pathReq("c", toAddress(loopback(18)), "plain"))
	if n := e.svc.state.Load().classes.size(); n != 2 {
		t.Errorf("%d classes after a different capability", n)
	}
	// A topology change makes an entry stale: it is recomputed, not served.
	key := classKey{From: e.net.NodeKey["xrd01"], To: e.net.NodeKey["xrd18"], IntentTemplate: "plain", Caps: capsKey(bothModes)}
	st := e.svc.state.Load()
	if _, ok := st.classes.get(key, e.net.Graph.Sequence(), e.clock.Now()); !ok {
		t.Fatal("no entry for the class")
	}
	if _, ok := st.classes.get(key, e.net.Graph.Sequence()+1, e.clock.Now()); ok {
		t.Error("an entry served after the graph moved")
	}
	if _, ok := st.classes.get(key, e.net.Graph.Sequence(), e.clock.Now().Add(time.Hour)); ok {
		t.Error("an entry served past its maximum age")
	}
	// A new registry starts with an empty cache.
	if err := e.svc.SetRegistry(nil, plainIntentTemplates()); err != nil {
		t.Fatal(err)
	}
	if n := e.svc.state.Load().classes.size(); n != 0 {
		t.Errorf("%d classes after a registry change", n)
	}
}

func TestInvalidIntentTemplatesAreLeftOut(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	err := e.svc.SetRegistry(nil, []*registrypb.IntentTemplate{{Name: "plain"}, {Name: "bad", LinkFilter: "link.nonsense > 1"}, {Name: "both", FlexAlgo: 128, Cost: "link.igp_metric"}})
	if err == nil {
		t.Fatal("no error for intent templates that do not compile")
	}
	st := e.svc.state.Load()
	if _, ok := st.intentTemplates["plain"]; !ok || len(st.intentTemplates) != 1 {
		t.Errorf("intent templates %v", st.intentTemplates)
	}
}

func TestNewRequiresItsDependencies(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Error("New without a graph or identity client")
	}
}

func TestNotReady(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
	e.svc.ready.Store(false)
	if _, err := e.client.RenewLeases(withToken(t.Context(), hostToken), &endpointpb.RenewLeasesRequest{}); status.Code(err) != codes.Unavailable {
		t.Errorf("unary before ready: %v", err)
	}
	cl := e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	if got := cl.recvErr(t); got != codes.Unavailable {
		t.Errorf("stream before ready: %v", got)
	}
	e.svc.MarkReady()
	if _, err := e.client.RenewLeases(withToken(t.Context(), hostToken), &endpointpb.RenewLeasesRequest{}); err != nil {
		t.Errorf("after ready: %v", err)
	}
}

func TestReplayKeepsAReservationPath(t *testing.T) {
	// A reservation is encoded differently from natural routing (p06 takes a uA
	// where p04, the same pair, takes a uN), so a replay that forgot the
	// bandwidth would replace the path.
	e := newEnv(t, setup{dataset: "srv6-labs-7-node-parallel"})
	var reserved *datasettest.Scenario
	for _, sc := range e.net.Scenarios(t) {
		if sc.ID == "p06-reservation-cheaper-link" {
			reserved = &sc
		}
	}
	if reserved == nil {
		t.Fatal("no reservation scenario")
	}
	h := &endpointpb.Hello{Capabilities: reserved.Capabilities(), SourceAddresses: []string{loopback(routerNumber(t, reserved.Source))}}
	bw := uint64(1_000_000)
	req := pathReq("r", toAddress(loopback(routerNumber(t, reserved.Dest))), reserved.ID)
	req.BandwidthBps = &bw
	first := e.open(t, hostToken, h)
	res := first.ask(t, req).GetResult()
	first.finish(t)

	reconnect := func() *client {
		cl := e.dial(t, hostToken)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: h}})
		cl.recv(t)
		return cl
	}
	p := installed(res)
	if rr := reconnect().replay(t, p); len(rr.GetKeptPathIds()) != 0 {
		t.Fatalf("without the bandwidth the path should differ, got %v", rr)
	}
	p.BandwidthBps = &bw
	if rr := reconnect().replay(t, p); len(rr.GetKeptPathIds()) != 1 {
		t.Errorf("with the bandwidth the path should be kept, got %v", rr)
	}
}
