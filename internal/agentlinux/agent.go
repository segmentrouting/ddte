// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package agentlinux

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/mtls"
)

// Options build an Agent. Only Config, Routes and Kernel are required; the
// rest are there so tests run without a network, a clock or a kernel.
type Options struct {
	Config Config
	Routes []Route
	Kernel Kernel
	Log    *slog.Logger
	// Dial opens a connection to a TE agent. The default dials plaintext
	// with the dev-mode token.
	Dial func(ctx context.Context, addr string) (*grpc.ClientConn, error)
	// Now is the clock. Leases expire against it.
	Now func() time.Time
	// Ticks drives renewal, expiry and retry. The default is one a second.
	Ticks <-chan time.Time
	// After returns a channel that receives after d; the default is time.After.
	After func(d time.Duration) <-chan time.Time
	// Handled, if set, is called after each message from the agent has been
	// applied. Tests use it to know when a message has taken effect.
	Handled func()
	// Jitter spreads renewals; the default adds up to 10% to the interval.
	Jitter func(time.Duration) time.Duration
}

// held is a path that is installed in the kernel.
type held struct {
	result    *commonpb.PathResult
	route     KernelRoute
	expires   time.Time
	renewEach time.Duration
	nextRenew time.Time
}

// slot is one configured route and what it currently has.
type slot struct {
	spec     Route
	held     *held
	inflight bool
	retryAt  time.Time
}

// Agent keeps the configured routes installed. State is touched only by Run's
// goroutine.
type Agent struct {
	opts  Options
	log   *slog.Logger
	slots []*slot
	// agentAddrs are the TE agents' IP literals, so that a returned prefix
	// can never cover them and cut the session.
	agentAddrs []netip.Addr
}

// New returns an Agent.
func New(o Options) (*Agent, error) {
	if o.Kernel == nil {
		return nil, errors.New("a kernel is required")
	}
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.After == nil {
		o.After = time.After
	}
	if o.Jitter == nil {
		o.Jitter = func(d time.Duration) time.Duration { return d + rand.N(d/10+1) }
	}
	if o.Dial == nil && o.Config.tlsFiles().Set() {
		tc, err := mtls.Client(o.Config.tlsFiles())
		if err != nil {
			return nil, fmt.Errorf("TE agent client certificate: %w", err)
		}
		o.Dial = func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			return grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
		}
	}
	if o.Dial == nil {
		token := o.Config.Token
		o.Dial = func(_ context.Context, addr string) (*grpc.ClientConn, error) {
			return grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithPerRPCCredentials(devauth.Token(token)))
		}
	}
	a := &Agent{opts: o, log: o.Log}
	for _, r := range o.Routes {
		a.slots = append(a.slots, &slot{spec: r})
	}
	for _, s := range o.Config.Agents {
		if host, _, err := net.SplitHostPort(s); err == nil {
			if ip, err := netip.ParseAddr(host); err == nil {
				a.agentAddrs = append(a.agentAddrs, ip.Unmap())
			}
		}
	}
	return a, nil
}

// Run keeps the routes installed until ctx ends. It first removes every route
// left by an earlier run, so a crash never leaves a path nobody is renewing,
// then holds a session, moving to the next TE agent when one is lost. On
// the way out it removes what it installed, which returns the host to natural
// routing.
func (a *Agent) Run(ctx context.Context) error {
	if err := a.flush(); err != nil {
		return err
	}
	defer a.removeAll()
	ticks := a.opts.Ticks
	if ticks == nil {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		ticks = t.C
	}
	agents := a.opts.Config.Agents
	for i := 0; ; i++ {
		addr := agents[i%len(agents)]
		err := a.session(ctx, addr, ticks)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.log.Warn("session ended", "agent", addr, "error", err)
		wait := a.opts.After(a.opts.Config.ReconnectDelay)
	reconnect:
		for {
			select {
			case <-wait:
				break reconnect
			case now := <-ticks:
				// Leases keep running out while the host is cut off.
				a.expire(now)
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
}

// flush removes every route an earlier run left behind.
func (a *Agent) flush() error {
	tables := map[int]bool{a.opts.Config.DefaultTable: true}
	for _, s := range a.slots {
		tables[s.spec.Table] = true
	}
	for t := range tables {
		routes, err := a.opts.Kernel.Owned(t)
		if err != nil {
			return fmt.Errorf("flush table %d: %w", t, err)
		}
		for _, r := range routes {
			if err := a.opts.Kernel.Delete(r); err != nil {
				return fmt.Errorf("flush table %d: %w", t, err)
			}
			a.log.Info("removed a route left by an earlier run", "prefix", r.Prefix.String(), "table", t)
		}
	}
	return nil
}

func (a *Agent) removeAll() {
	for _, s := range a.slots {
		if s.held != nil {
			a.drop(s, "the agent is stopping")
		}
	}
}

// session holds one session with addr until it ends.
func (a *Agent) session(ctx context.Context, addr string, ticks <-chan time.Time) error {
	conn, err := a.opts.Dial(ctx, addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := endpointpb.NewEndpointServiceClient(conn).Session(sctx)
	if err != nil {
		return fmt.Errorf("open session: %w", err)
	}
	cfg := a.opts.Config
	if err := stream.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{
		Capabilities: cfg.capabilities(), AgentVersion: Version, EndpointName: cfg.EndpointName, SourceAddresses: cfg.SourceAddresses,
	}}}); err != nil {
		return fmt.Errorf("hello: %w", err)
	}
	first, err := stream.Recv()
	if err != nil {
		return fmt.Errorf("welcome: %w", err)
	}
	if first.GetWelcome() == nil {
		if e := first.GetError(); e != nil {
			return fmt.Errorf("refused: %v: %s", e.GetReason(), e.GetMessage())
		}
		return errors.New("the first response is not a Welcome")
	}
	a.log.Info("session open", "agent", addr, "topology-sequence", first.GetWelcome().GetTopologySequence(),
		"topology-epoch", first.GetWelcome().GetTopologyEpoch())

	msgs := make(chan *endpointpb.SessionResponse)
	failed := make(chan error, 1)
	go func() {
		for {
			r, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			select {
			case msgs <- r:
			case <-sctx.Done():
				return
			}
		}
	}()

	for _, s := range a.slots {
		s.inflight = false
	}
	if err := a.replay(stream); err != nil {
		return err
	}
	now := a.opts.Now()
	if err := a.tick(stream, now); err != nil {
		return err
	}
	for {
		select {
		case r := <-msgs:
			if err := a.handle(stream, r); err != nil {
				return err
			}
		case now := <-ticks:
			if err := a.tick(stream, now); err != nil {
				return err
			}
		case err := <-failed:
			if errors.Is(err, io.EOF) {
				return errors.New("the agent closed the session")
			}
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// replay tells the agent what is installed, so it keeps what is still right.
func (a *Agent) replay(stream endpointpb.EndpointService_SessionClient) error {
	var installed []*endpointpb.InstalledPath
	for _, s := range a.slots {
		if s.held == nil {
			continue
		}
		r := s.held.result
		installed = append(installed, &endpointpb.InstalledPath{
			PathId: r.GetPathId(), LeaseId: r.GetLease().GetLeaseId(), Instructions: r.GetPrimary(),
			TopologySequence: r.GetTopologyVersion().GetSequence(), TopologyEpoch: r.GetTopologyVersion().GetEpoch(),
			DestinationPrefix: r.GetDestinationPrefix(),
			IntentTemplate:    r.GetIntentTemplate(), SourceAddress: r.GetSourceAddress(), BandwidthBps: s.spec.BandwidthBps,
		})
	}
	if len(installed) == 0 {
		return nil
	}
	return stream.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Replay{Replay: &endpointpb.Replay{Installed: installed}}})
}

// tick expires lapsed leases, renews those that are due and asks for the
// paths that are missing.
func (a *Agent) tick(stream endpointpb.EndpointService_SessionClient, now time.Time) error {
	a.expire(now)
	var renewals []*endpointpb.LeaseRenewal
	for _, s := range a.slots {
		if h := s.held; h != nil && !now.Before(h.nextRenew) {
			renewals = append(renewals, &endpointpb.LeaseRenewal{LeaseId: h.result.GetLease().GetLeaseId()})
			// Not due again until the answer: a lost answer is caught by the
			// lease running out, not by renewing in a loop.
			h.nextRenew = now.Add(a.opts.Jitter(h.renewEach))
		}
	}
	if len(renewals) > 0 {
		if err := stream.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Renew{Renew: &endpointpb.Renew{Renewals: renewals}}}); err != nil {
			return err
		}
	}
	for _, s := range a.slots {
		if s.held != nil || s.inflight || now.Before(s.retryAt) {
			continue
		}
		s.inflight = true
		if err := stream.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_PathRequest{PathRequest: a.request(s.spec)}}); err != nil {
			return err
		}
	}
	return nil
}

// expire removes routes whose lease has run out without a renewal.
func (a *Agent) expire(now time.Time) {
	for _, s := range a.slots {
		if s.held != nil && !now.Before(s.held.expires) {
			a.drop(s, "the lease ran out")
		}
	}
}

func (a *Agent) request(r Route) *endpointpb.PathRequest {
	req := &endpointpb.PathRequest{
		RequestId: r.Name, Template: &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: r.IntentTemplate}},
		BandwidthBps: r.BandwidthBps, SourceAddress: r.Source,
	}
	switch {
	case r.Address.IsValid():
		req.Destination = &commonpb.Destination{Target: &commonpb.Destination_Address{Address: r.Address.String()}}
	case r.Prefix.IsValid():
		req.Destination = &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: r.Prefix.String()}}
	default:
		req.Destination = &commonpb.Destination{Target: &commonpb.Destination_ServiceName{ServiceName: r.Service}}
	}
	return req
}

func (a *Agent) slotNamed(name string) *slot {
	for _, s := range a.slots {
		if s.spec.Name == name {
			return s
		}
	}
	return nil
}

func (a *Agent) slotWithPath(pathID string) *slot {
	for _, s := range a.slots {
		if s.held != nil && s.held.result.GetPathId() == pathID {
			return s
		}
	}
	return nil
}

func (a *Agent) slotWithLease(leaseID string) *slot {
	for _, s := range a.slots {
		if s.held != nil && s.held.result.GetLease().GetLeaseId() == leaseID {
			return s
		}
	}
	return nil
}

func (a *Agent) handle(stream endpointpb.EndpointService_SessionClient, r *endpointpb.SessionResponse) error {
	if a.opts.Handled != nil {
		defer a.opts.Handled()
	}
	now := a.opts.Now()
	switch p := r.GetPayload().(type) {
	case *endpointpb.SessionResponse_PathResponse:
		return a.onPathResponse(stream, p.PathResponse, now)
	case *endpointpb.SessionResponse_RenewResult:
		a.onRenewResult(p.RenewResult, now)
	case *endpointpb.SessionResponse_PathUpdate:
		return a.onUpdate(stream, p.PathUpdate, now)
	case *endpointpb.SessionResponse_ReplayResult:
		for _, u := range p.ReplayResult.GetUpdates() {
			if err := a.onUpdate(stream, u, now); err != nil {
				return err
			}
		}
	case *endpointpb.SessionResponse_Error:
		a.log.Warn("the agent reported an error", "reason", p.Error.GetReason().String(), "message", p.Error.GetMessage())
	}
	return nil
}

func (a *Agent) onPathResponse(stream endpointpb.EndpointService_SessionClient, resp *endpointpb.PathResponse, now time.Time) error {
	s := a.slotNamed(resp.GetRequestId())
	if s == nil || !s.inflight {
		return nil // nobody is waiting for it
	}
	s.inflight = false
	if e := resp.GetError(); e != nil {
		a.log.Warn("path refused", "route", s.spec.Name, "reason", e.GetReason().String(), "message", e.GetMessage())
		s.retryAt = now.Add(a.opts.Config.RetryInterval)
		return nil
	}
	res := resp.GetResult()
	if res == nil {
		return nil
	}
	if err := a.install(s, res, now); err != nil {
		a.log.Warn("path not programmed; releasing it", "route", s.spec.Name, "error", err)
		s.retryAt = now.Add(a.opts.Config.RetryInterval)
		return a.release(stream, res.GetLease().GetLeaseId())
	}
	return nil
}

func (a *Agent) onRenewResult(rr *endpointpb.RenewResult, now time.Time) {
	for _, l := range rr.GetRenewed() {
		if s := a.slotWithLease(l.GetLeaseId()); s != nil {
			s.held.expires = l.GetExpiresAt().AsTime()
			if d := l.GetRenewInterval().AsDuration(); d > 0 {
				s.held.renewEach = d
			}
			s.held.nextRenew = now.Add(a.opts.Jitter(s.held.renewEach))
		}
	}
	for _, id := range rr.GetExpiredLeaseIds() {
		if s := a.slotWithLease(id); s != nil {
			a.drop(s, "the agent says the lease expired")
		}
	}
}

// onUpdate applies a pushed replacement or withdrawal.
func (a *Agent) onUpdate(stream endpointpb.EndpointService_SessionClient, u *endpointpb.PathUpdate, now time.Time) error {
	s := a.slotWithPath(u.GetPathId())
	if s == nil {
		return nil // already gone here
	}
	oldLease := s.held.result.GetLease().GetLeaseId()
	switch u.GetKind() {
	case endpointpb.UpdateKind_UPDATE_KIND_REPLACE:
		repl := u.GetReplacement()
		old := s.held
		// The new route goes in first: the kernel swaps it in atomically, so
		// the host never has a moment without a path.
		if err := a.install(s, repl, now); err != nil {
			a.log.Warn("replacement not programmed; withdrawing the old path", "route", s.spec.Name, "error", err)
			a.drop(s, "the replacement could not be programmed")
			s.retryAt = now.Add(a.opts.Config.RetryInterval)
			return errors.Join(a.release(stream, repl.GetLease().GetLeaseId()), a.release(stream, oldLease))
		}
		if old.route.Prefix != s.held.route.Prefix || old.route.Table != s.held.route.Table {
			if err := a.opts.Kernel.Delete(old.route); err != nil {
				a.log.Warn("could not remove the replaced route", "prefix", old.route.Prefix.String(), "error", err)
			}
		}
	case endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW:
		a.drop(s, "withdrawn: "+u.GetReason().String())
		s.retryAt = now.Add(a.opts.Config.RetryInterval)
	default:
		return nil
	}
	return a.release(stream, oldLease)
}

func (a *Agent) release(stream endpointpb.EndpointService_SessionClient, leaseID string) error {
	if leaseID == "" {
		return nil
	}
	return stream.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Release{Release: &endpointpb.Release{LeaseIds: []string{leaseID}}}})
}

// install checks a result, programs it and records it. It records nothing if
// it fails.
func (a *Agent) install(s *slot, res *commonpb.PathResult, now time.Time) error {
	kr, err := a.programmable(s.spec, res)
	if err != nil {
		return err
	}
	if err := a.opts.Kernel.Replace(kr); err != nil {
		return err
	}
	every := res.GetLease().GetRenewInterval().AsDuration()
	if every <= 0 {
		every = 20 * time.Second
	}
	s.held = &held{
		result: res, route: kr, expires: res.GetLease().GetExpiresAt().AsTime(), renewEach: every,
		nextRenew: now.Add(a.opts.Jitter(every)),
	}
	a.log.Info("path installed", "route", s.spec.Name, "prefix", kr.Prefix.String(), "segments", len(kr.Segments), "mode", int(kr.Mode))
	return nil
}

// drop removes a slot's route and forgets the path.
func (a *Agent) drop(s *slot, why string) {
	if err := a.opts.Kernel.Delete(s.held.route); err != nil {
		a.log.Warn("could not remove a route", "route", s.spec.Name, "error", err)
	}
	a.log.Info("path removed", "route", s.spec.Name, "why", why)
	s.held = nil
}

// programmable turns a result into a kernel route, or says why it cannot.
// What a server sends is checked, not trusted: a wrong prefix would steer or
// cut traffic.
func (a *Agent) programmable(spec Route, res *commonpb.PathResult) (KernelRoute, error) {
	kr := KernelRoute{Table: spec.Table, Interface: spec.Interface}
	if len(res.GetPrimary()) != 1 {
		return kr, fmt.Errorf("%d primary instructions; one is supported", len(res.GetPrimary()))
	}
	in := res.GetPrimary()[0].GetSrv6()
	if in == nil {
		return kr, errors.New("the instruction is not an SRv6 instruction")
	}
	switch in.GetEncapFlavor() {
	case commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS:
		kr.Mode = ModeEncap
	case commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED:
		kr.Mode = ModeEncapRed
	default:
		return kr, fmt.Errorf("encapsulation %v is not supported", in.GetEncapFlavor())
	}
	if !a.declared(in.GetEncapFlavor()) {
		return kr, fmt.Errorf("encapsulation %v was not declared", in.GetEncapFlavor())
	}
	segs := in.GetSegments()
	if len(segs) == 0 {
		return kr, errors.New("no segments")
	}
	if len(segs) > 1 && uint32(len(segs)) > a.opts.Config.MaxSIDDepth {
		return kr, fmt.Errorf("%d segments exceed the declared depth of %d", len(segs), a.opts.Config.MaxSIDDepth)
	}
	for _, s := range segs {
		ip, err := netip.ParseAddr(s)
		if err != nil || !ip.Is6() || ip.Is4In6() {
			return kr, fmt.Errorf("segment %q is not an IPv6 address", s)
		}
		kr.Segments = append(kr.Segments, ip)
	}
	if in.GetOuterDestination() != segs[0] {
		return kr, errors.New("the outer destination is not the first segment")
	}
	prefix, err := netip.ParsePrefix(res.GetDestinationPrefix())
	if err != nil {
		return kr, fmt.Errorf("destination prefix %q: %w", res.GetDestinationPrefix(), err)
	}
	kr.Prefix = prefix.Masked()
	return kr, a.guard(spec, kr.Prefix)
}

func (a *Agent) declared(f commonpb.EncapFlavor) bool {
	for _, n := range a.opts.Config.EncapFlavors {
		if flavors[n] == f {
			return true
		}
	}
	return false
}

// guard refuses a prefix the request did not ask for, and one that would cut
// the session.
func (a *Agent) guard(spec Route, p netip.Prefix) error {
	if p.Bits() == 0 {
		return errors.New("a default route cannot be steered")
	}
	switch {
	case spec.Address.IsValid():
		if !p.Contains(spec.Address) {
			return fmt.Errorf("prefix %s does not cover the requested address", p)
		}
	case spec.Prefix.IsValid():
		if !spec.Prefix.Contains(p.Addr()) || p.Bits() < spec.Prefix.Bits() {
			return fmt.Errorf("prefix %s is outside the requested prefix", p)
		}
	}
	for _, ip := range a.agentAddrs {
		if p.Contains(ip) {
			return fmt.Errorf("prefix %s covers the TE agent's address and would cut the session", p)
		}
	}
	return nil
}
