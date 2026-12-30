// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeKernel is a routing table in memory that records what was asked of it.
type fakeKernel struct {
	mu         sync.Mutex
	routes     map[string]KernelRoute
	ops        []string
	failReplac error
}

func newFakeKernel() *fakeKernel { return &fakeKernel{routes: map[string]KernelRoute{}} }

func rkey(r KernelRoute) string { return fmt.Sprintf("%d|%s", r.Table, r.Prefix) }

func (k *fakeKernel) Replace(r KernelRoute) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.failReplac != nil {
		return k.failReplac
	}
	k.ops = append(k.ops, "replace "+rkey(r))
	k.routes[rkey(r)] = r
	return nil
}

func (k *fakeKernel) Delete(r KernelRoute) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.ops = append(k.ops, "delete "+rkey(r))
	delete(k.routes, rkey(r))
	return nil
}

func (k *fakeKernel) Owned(table int) ([]KernelRoute, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []KernelRoute
	for _, r := range k.routes {
		if r.Table == table {
			out = append(out, r)
		}
	}
	return out, nil
}

func (k *fakeKernel) route(table int, prefix string) (KernelRoute, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	r, ok := k.routes[fmt.Sprintf("%d|%s", table, prefix)]
	return r, ok
}

func (k *fakeKernel) count() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.routes)
}

func (k *fakeKernel) opsSince(n int) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]string(nil), k.ops[n:]...)
}

func (k *fakeKernel) opCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.ops)
}

// srvSession is one session as the fake TE agent sees it.
type srvSession struct {
	in  chan *endpointpb.SessionRequest
	out chan *endpointpb.SessionResponse
	end chan struct{}
}

func (s *srvSession) recv(t *testing.T) *endpointpb.SessionRequest {
	t.Helper()
	select {
	case m, ok := <-s.in:
		if !ok {
			t.Fatal("the session ended while the test expected a message")
		}
		return m
	case <-time.After(10 * time.Second): // a guard against a hung test, not a wait
		t.Fatal("no message from the agent")
	}
	return nil
}

func (s *srvSession) send(r *endpointpb.SessionResponse) { s.out <- r }

// hello reads Hello and answers Welcome.
func (s *srvSession) hello(t *testing.T) *endpointpb.Hello {
	t.Helper()
	h := s.recv(t).GetHello()
	if h == nil {
		t.Fatal("the first message is not a Hello")
	}
	s.send(&endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_Welcome{Welcome: &endpointpb.Welcome{SessionId: "s", TopologySequence: 7}}})
	return h
}

func (s *srvSession) close() { close(s.end) }

type fakeServer struct {
	endpointpb.UnimplementedEndpointServiceServer
	sessions chan *srvSession
	// refuse, if set, is asked at each Session; an error it returns is the
	// session's status, as a TE agent that is not ready would answer.
	refuse func() error
}

func (f *fakeServer) Session(stream endpointpb.EndpointService_SessionServer) error {
	if f.refuse != nil {
		if err := f.refuse(); err != nil {
			return err
		}
	}
	ss := &srvSession{in: make(chan *endpointpb.SessionRequest, 64), out: make(chan *endpointpb.SessionResponse, 64), end: make(chan struct{})}
	f.sessions <- ss
	go func() {
		defer close(ss.in)
		for {
			m, err := stream.Recv()
			if err != nil {
				return
			}
			ss.in <- m
		}
	}()
	for {
		select {
		case r := <-ss.out:
			if err := stream.Send(r); err != nil {
				return err
			}
		case <-ss.end:
			return nil
		case <-stream.Context().Done():
			return nil
		}
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

// rig is an agent, a fake TE agent and a fake kernel, driven step by step.
type rig struct {
	t       *testing.T
	agent   *Agent
	kernel  *fakeKernel
	server  *fakeServer
	clock   *clock
	ticks   chan time.Time
	handled chan struct{}
	cfg     Config
	dials   []string
	dialMu  sync.Mutex
	dialOK  func(addr string) error
	done    chan error
	cancel  context.CancelFunc
}

func testConfig() Config {
	return Config{
		Agents: []string{"127.0.0.1:8444"}, Dev: true, Token: "dummy", RoutesFile: "r.yaml", MaxSIDDepth: 8,
		EncapFlavors: []string{"h-encaps-red", "h-encaps"}, DefaultTable: mainTable, RouteProtocol: 201,
		RetryInterval: 10 * time.Second, ReconnectDelay: time.Second, SourceAddresses: []string{"fc00:0:1::1"},
		DefaultInterface: "eth1", EndpointName: "host-a",
	}
}

func route(name, addr, intentTemplate string) Route {
	return Route{Name: name, Address: netip.MustParseAddr(addr), IntentTemplate: intentTemplate, Interface: "eth1", Table: mainTable}
}

func newRig(t *testing.T, cfg Config, routes ...Route) *rig {
	t.Helper()
	r := &rig{t: t, kernel: newFakeKernel(), server: &fakeServer{sessions: make(chan *srvSession, 8)},
		clock: &clock{t: time.Unix(1_800_000_000, 0)}, ticks: make(chan time.Time), handled: make(chan struct{}, 256), cfg: cfg,
		done: make(chan error, 1)}
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer()
	endpointpb.RegisterEndpointServiceServer(srv, r.server)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	a, err := New(Options{
		Config: cfg, Routes: routes, Kernel: r.kernel, Log: quiet, Now: r.clock.Now, Ticks: r.ticks, Handled: func() { r.handled <- struct{}{} },
		Jitter: func(d time.Duration) time.Duration { return d },
		After: func(time.Duration) <-chan time.Time {
			c := make(chan time.Time, 1)
			c <- time.Time{} // reconnect at once: the test controls time, not sleeps
			return c
		},
		Dial: func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			r.dialMu.Lock()
			r.dials = append(r.dials, addr)
			ok := r.dialOK
			r.dialMu.Unlock()
			if ok != nil {
				if err := ok(addr); err != nil {
					return nil, err
				}
			}
			return grpc.NewClient("passthrough:///bufnet",
				grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
				grpc.WithTransportCredentials(insecure.NewCredentials()))
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.agent = a
	return r
}

// start runs the agent.
func (r *rig) start() {
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() { r.done <- r.agent.Run(ctx) }()
	r.t.Cleanup(r.stop)
}

func (r *rig) stop() {
	if r.cancel == nil {
		return
	}
	r.cancel()
	r.cancel = nil
	if err := <-r.done; !errors.Is(err, context.Canceled) {
		r.t.Errorf("Run returned %v, want context.Canceled", err)
	}
}

func (r *rig) session() *srvSession {
	r.t.Helper()
	select {
	case s := <-r.server.sessions:
		return s
	case <-time.After(10 * time.Second):
		r.t.Fatal("the agent opened no session")
	}
	return nil
}

// tick delivers a clock tick at the current fake time.
func (r *rig) tick() { r.ticks <- r.clock.Now() }

// settle returns once the agent has finished the last tick: the tick channel
// is unbuffered and the agent is single-threaded, so the second tick is
// received only after the first was handled.
func (r *rig) settle() {
	r.tick()
	r.tick()
}

// deliver sends a response to the agent and returns once it has been applied.
func (r *rig) deliver(s *srvSession, resp *endpointpb.SessionResponse) {
	r.t.Helper()
	s.send(resp)
	select {
	case <-r.handled:
	case <-time.After(10 * time.Second): // a guard against a hung test, not a wait
		r.t.Fatal("the agent did not apply the message")
	}
}

// pathResult is what a TE agent would answer.
func (r *rig) pathResult(pathID, leaseID, prefix string, segs ...string) *commonpb.PathResult {
	return &commonpb.PathResult{
		PathId: pathID, TopologyVersion: &commonpb.TopologyVersion{Sequence: 7},
		Lease: &commonpb.Lease{LeaseId: leaseID, ExpiresAt: timestamppb.New(r.clock.Now().Add(60 * time.Second)),
			RenewInterval: durationpb.New(20 * time.Second)},
		Primary: []*commonpb.Instruction{{Kind: &commonpb.Instruction_Srv6{Srv6: &commonpb.Srv6Instruction{
			EncapFlavor: commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, OuterDestination: segs[0], Segments: segs}}}},
		DestinationPrefix: prefix, IntentTemplate: &commonpb.IntentTemplateRef{Name: "p"}, SourceAddress: "fc00:0:1::1",
	}
}

func answer(id string, res *commonpb.PathResult) *endpointpb.SessionResponse {
	return &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathResponse{PathResponse: &endpointpb.PathResponse{
		RequestId: id, Outcome: &endpointpb.PathResponse_Result{Result: res}}}}
}

func refuse(id string, reason commonpb.Reason) *endpointpb.SessionResponse {
	return &endpointpb.SessionResponse{Payload: &endpointpb.SessionResponse_PathResponse{PathResponse: &endpointpb.PathResponse{
		RequestId: id, Outcome: &endpointpb.PathResponse_Error{Error: &commonpb.ErrorDetail{Reason: reason, Message: "no"}}}}}
}

// open starts the agent, completes Hello and returns the session, with the
// first path request already answered for route id.
func (r *rig) install(id string, res *commonpb.PathResult) *srvSession {
	r.t.Helper()
	r.start()
	s := r.session()
	s.hello(r.t)
	req := s.recv(r.t).GetPathRequest()
	if req.GetRequestId() != id {
		r.t.Fatalf("request %q, want %q", req.GetRequestId(), id)
	}
	r.deliver(s, answer(id, res))
	return s
}
