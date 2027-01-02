// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/constraints"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// Limits on what an endpoint may send, checked at the API boundary.
const (
	maxSourceAddresses = 16
	maxIDLen           = 128
	maxNameLen         = 253
	maxListLen         = 1000
	maxSIDDepth        = 255
)

// Options are what a Service is built from.
type Options struct {
	// Graph is the in-memory topology the agent computes over.
	Graph *graph.Graph
	// Services maps a service name to its prefix (the static map of the brief).
	Services map[string]netip.Prefix
	// Policy is the basic policy the agent decides with: who may use which
	// source addresses and intent templates. Nothing is asked of another service.
	Policy PolicySource
	Config Config
	Log    *slog.Logger
	// Epoch is the agent's topology epoch, shared with the topology builder,
	// which renews it when the feed changes. Nil makes a new one.
	Epoch *Epoch
}

// intent template is an intent template compiled for use.
type intentTemplate struct {
	name     string
	prepared *compute.Prepared
	// exact asks for compliance exactness (IntentTemplate.exact).
	exact bool
}

// registry is the operator's attribute registry and intent templates,
// compiled. It is replaced whole when either changes, and takes the class
// cache with it.
type registry struct {
	engine          *compute.Engine
	intentTemplates map[string]*intentTemplate
	// unusable maps the name of a template the agent could not compile to why,
	// so a request for it is refused with a reason and not as unknown.
	unusable map[string]string
	// colors is the registry's color map, kept for the requests that name a
	// color.
	colors  []*registrypb.ColorEntry
	classes *classCache
}

// Service is the EndpointService server.
type Service struct {
	endpointpb.UnimplementedEndpointServiceServer

	cfg      Config
	log      *slog.Logger
	g        *graph.Graph
	resolver *Resolver
	policy   PolicySource

	state atomic.Pointer[registry]
	// regMu guards the inputs of the compiled registry: the platform's
	// attributes, and the registry's templates and colors. Either may change on
	// its own, and each change recompiles from both.
	regMu sync.Mutex
	attrs []*operatorpb.AttributeDefinition
	tmpls []*registrypb.IntentTemplate
	// colors is the last color map received.
	colors []*registrypb.ColorEntry
	// notCompiled counts the templates left out because they did not compile.
	notCompiled atomic.Uint64
	// epoch is the topology epoch stamped on every result and poll answer.
	epoch *Epoch
	// computations counts path computations the engine ran, as opposed to
	// answers the class cache served.
	computations atomic.Uint64
	ready        atomic.Bool
	waiting      atomic.Value // func() string
	frozen       atomic.Value // func() string
	leases       *leaseTable
	// newID makes an opaque ID with a prefix. Tests replace it.
	newID func(prefix string) string

	mu       sync.Mutex
	sessions map[string]*session
	limits   map[string]*bucket // unary, by principal
	// retry holds leases whose recheck could not complete.
	retry map[string]struct{}

	// pushMu serializes change processing; base is Run's context.
	pushMu sync.Mutex
	base   atomic.Value
}

// New returns a Service. Call SetRegistry before it serves, or every path
// request answers with an unknown-intent-template error.
func New(o Options) (*Service, error) {
	if o.Graph == nil || o.Policy == nil {
		return nil, errors.New("teagent: a graph and a policy source are required")
	}
	log := o.Log
	if log == nil {
		log = slog.Default()
	}
	if o.Epoch == nil {
		o.Epoch = NewEpoch()
	}
	s := &Service{
		cfg: o.Config.withDefaults(), log: log, g: o.Graph, policy: o.Policy, epoch: o.Epoch,
		resolver: &Resolver{Graph: o.Graph, Services: o.Services},
		leases:   newLeaseTable(), newID: randomID,
		sessions: map[string]*session{}, limits: map[string]*bucket{}, retry: map[string]struct{}{},
	}
	s.state.Store(&registry{intentTemplates: map[string]*intentTemplate{}, classes: newClassCache(s.cfg.MaxClasses, s.cfg.ClassMaxAge)})
	return s, nil
}

func randomID(prefix string) string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("teagent: no randomness: %v", err))
	}
	return prefix + hex.EncodeToString(b[:])
}

// SetRegistry replaces the attributes and the intent templates together, with
// no colors. A template that does not compile is left out and its error
// returned alongside; the rest take effect. Requests under a changed template
// are recomputed on next use, because the class cache starts empty.
func (s *Service) SetRegistry(defs []*operatorpb.AttributeDefinition, intentTemplates []*registrypb.IntentTemplate) error {
	s.regMu.Lock()
	defer s.regMu.Unlock()
	s.attrs, s.tmpls, s.colors = defs, intentTemplates, nil
	return s.recompileLocked()
}

// SetAttributes replaces the platform's attribute definitions and recompiles
// the templates against them.
func (s *Service) SetAttributes(defs []*operatorpb.AttributeDefinition) error {
	s.regMu.Lock()
	defer s.regMu.Unlock()
	s.attrs = defs
	return s.recompileLocked()
}

// SetTemplates replaces the registry's templates and color map and recompiles.
// A template that does not compile is left out, counted, and returned in the
// error; the rest take effect.
func (s *Service) SetTemplates(intentTemplates []*registrypb.IntentTemplate, colors []*registrypb.ColorEntry) error {
	s.regMu.Lock()
	defer s.regMu.Unlock()
	s.tmpls, s.colors = intentTemplates, colors
	return s.recompileLocked()
}

// TemplatesNotCompiled is how many templates the agent has left out because
// they did not compile, counted at each recompile.
func (s *Service) TemplatesNotCompiled() uint64 { return s.notCompiled.Load() }

// recompileLocked builds the registry from the current inputs; regMu is held.
func (s *Service) recompileLocked() error {
	env, err := constraints.NewEnv(s.attrs)
	if err != nil {
		return fmt.Errorf("attribute registry: %w", err)
	}
	eng := &compute.Engine{Graph: s.g, Env: env, Solver: solvers.SPF{}, Now: s.cfg.Now}
	reg := &registry{engine: eng, intentTemplates: map[string]*intentTemplate{}, unusable: map[string]string{},
		colors: s.colors, classes: newClassCache(s.cfg.MaxClasses, s.cfg.ClassMaxAge)}
	var errs []error
	for _, p := range s.tmpls {
		prep, _, err := eng.Prepare(p)
		if err != nil {
			s.notCompiled.Add(1)
			reg.unusable[p.GetName()] = s.whyUnusable(p)
			s.log.Warn("an intent template cannot be compiled and is left out", "intent_template", p.GetName(), "error", err)
			errs = append(errs, fmt.Errorf("intent template %q: %w", p.GetName(), err))
			continue
		}
		reg.intentTemplates[p.GetName()] = &intentTemplate{name: p.GetName(), prepared: prep, exact: p.GetExact()}
	}
	s.state.Store(reg)
	return errors.Join(errs...)
}

// whyUnusable is the reason a request for an uncompilable template is refused.
// It says what the operator can act on without repeating the template.
func (s *Service) whyUnusable(p *registrypb.IntentTemplate) string {
	if !s.cfg.PlatformAttributes && strings.Contains(p.GetNodeFilter()+p.GetLinkFilter()+p.GetCost(), "attributes") {
		return "it names an operator attribute, and this agent has no platform attribute registry"
	}
	return "this agent could not compile it"
}

// trusts reports whether a topology sequence an endpoint holds can be compared
// with this agent's. It can if it comes with this agent's epoch. A sequence
// with another epoch, or with none, comes from another agent, another run or
// another feed and means nothing here, so the agent ignores it; no sequence and
// no epoch claim nothing, and there is nothing to distrust. The epoch decides
// only how far the agent believes the client's state: what the agent computes
// is the same either way, and its class cache, which is its own state built
// from its current graph, always serves, so many endpoints failing over at once
// with a dead agent's epoch compute each class once in total.
func (s *Service) trusts(epoch string, seq uint64) bool {
	if epoch == "" {
		return seq == 0
	}
	return epoch == s.epoch.String()
}

// MarkReady lets the agent serve. It starts not ready: until the topology and
// the registry have been loaded, every call answers UNAVAILABLE, because "no
// path" from an empty graph would be a wrong answer, not a missing one.
func (s *Service) MarkReady() { s.ready.Store(true) }

// notReady is the error for a call before MarkReady.
func (s *Service) notReady() error {
	if s.ready.Load() {
		return nil
	}
	msg := "the agent is starting"
	if f, ok := s.waiting.Load().(func() string); ok && f != nil {
		if d := f(); d != "" {
			msg += ": " + d
		}
	}
	// UNAVAILABLE, as before, and the ErrorDetail names the reason: an agent that
	// has no topology yet is not serving, as a draining one is not, and a
	// client that retries or tries the next agent for one does so for both.
	return reasoned(commonpb.Reason_REASON_DRAINING, codes.Unavailable, msg).status()
}

// SetFrozen installs a function that says why the topology is frozen, or ""
// when it is not. While it says something, the agent answers the paths it has
// handed out (renewals, polls, replays) from the graph it holds, and refuses a
// new path computation with UNAVAILABLE and REASON_DRAINING: the graph is
// unchanged, and a path computed from it now would be guessing.
func (s *Service) SetFrozen(f func() string) { s.frozen.Store(f) }

// refuseWhileFrozen is the error for a new path computation while frozen.
func (s *Service) refuseWhileFrozen() *apiError {
	f, ok := s.frozen.Load().(func() string)
	if !ok || f == nil {
		return nil
	}
	if why := f(); why != "" {
		return reasoned(commonpb.Reason_REASON_DRAINING, codes.Unavailable, "the agent is not ready: "+why)
	}
	return nil
}

// SetWaiting installs a function that says what the agent is still waiting
// for, so the answer to a call before MarkReady names it.
func (s *Service) SetWaiting(f func() string) { s.waiting.Store(f) }

// Run removes expired and abandoned leases until ctx ends.
func (s *Service) Run(ctx context.Context) error {
	s.base.Store(ctx)
	t := time.NewTicker(s.cfg.SweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			s.Sweep()
			s.Retry()
		}
	}
}

// Sweep removes expired leases and leases of sessions that dropped and did not
// come back. Run calls it on a timer; tests call it directly.
func (s *Service) Sweep() int {
	return s.leases.sweep(s.cfg.Now(), s.cfg.StaleTimeout)
}

// --- Issuing paths ---------------------------------------------------------------

// issue turns a planned path into a result with a new path ID and lease, and
// records the lease.
func (s *Service) issue(sp pathSpec, p *planned, sessionID string, pending bool) (*commonpb.PathResult, *apiError) {
	now := s.cfg.Now()
	l := lease{
		LeaseID: s.newID("lease-"), PathID: s.newID("path-"),
		PrincipalID: sp.Principal.GetPrincipalId(), SessionID: sessionID,
		Expires: now.Add(s.cfg.LeaseDuration),
		Spec:    sp, Instr: p.Instr, Sequence: p.Sequence, Basis: p.Basis, Broad: p.Broad, Pending: pending,
	}
	l.Spec.Dest = &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: p.DestPrefix.String()}}
	if !s.leases.add(l, s.cfg.MaxLeasesPerPrincipal) {
		return nil, exhausted("too many paths held for this principal")
	}
	return s.result(l, p), nil
}

func (s *Service) result(l lease, p *planned) *commonpb.PathResult {
	return &commonpb.PathResult{
		PathId:          l.PathID,
		TopologyVersion: &commonpb.TopologyVersion{Sequence: p.Sequence, Epoch: s.epoch.String()},
		Lease: &commonpb.Lease{
			LeaseId: l.LeaseID, ExpiresAt: timestamppb.New(l.Expires),
			RenewInterval: durationpb.New(s.cfg.RenewInterval),
		},
		Primary:           l.Instr,
		Metrics:           p.Metrics,
		AchievedDiversity: commonpb.Diversity_DIVERSITY_NONE,
		DestinationPrefix: p.DestPrefix.String(),
		IntentTemplate:    &commonpb.IntentTemplateRef{Name: l.Spec.IntentTemplate},
		SourceAddress:     l.Spec.Source.String(),
	}
}

// requestPath handles one PathRequest for a caller who declared sources and
// capabilities. The response carries the result or the error; the error is
// also returned, for the unary forms, which report a failure without a reason
// code as a gRPC status.
func (s *Service) requestPath(ctx context.Context, caller *commonpb.Principal, caps *commonpb.Capabilities, sources []netip.Addr, req *endpointpb.PathRequest, sessionID string) (*endpointpb.PathResponse, *apiError) {
	out := &endpointpb.PathResponse{RequestId: req.GetRequestId()}
	res, aerr := s.tryRequest(ctx, caller, caps, sources, req, sessionID)
	if aerr != nil {
		out.Outcome = &endpointpb.PathResponse_Error{Error: aerr.detail()}
		return out, aerr
	}
	out.Outcome = &endpointpb.PathResponse_Result{Result: res}
	return out, nil
}

func (s *Service) tryRequest(ctx context.Context, caller *commonpb.Principal, caps *commonpb.Capabilities, sources []netip.Addr, req *endpointpb.PathRequest, sessionID string) (*commonpb.PathResult, *apiError) {
	if aerr := s.refuseWhileFrozen(); aerr != nil {
		return nil, aerr
	}
	sp, aerr := validatePathRequest(caller, caps, sources, req)
	if aerr != nil {
		return nil, aerr
	}
	p, aerr := s.plan(ctx, sp)
	if aerr != nil {
		return nil, aerr
	}
	return s.issue(sp, p, sessionID, false)
}

// validatePathRequest checks a request at the boundary and picks its source.
func validatePathRequest(caller *commonpb.Principal, caps *commonpb.Capabilities, sources []netip.Addr, req *endpointpb.PathRequest) (pathSpec, *apiError) {
	if !validName(req.GetRequestId(), maxIDLen) {
		return pathSpec{}, invalid("request_id is too long or not printable")
	}
	if req.GetDestination().GetTarget() == nil {
		return pathSpec{}, invalid("a destination is required")
	}
	if !validName(req.GetIntentTemplate().GetName(), maxNameLen) || req.GetIntentTemplate().GetName() == "" {
		return pathSpec{}, invalid("a valid intent template name is required")
	}
	if !validName(req.GetSecurityGroup(), maxIDLen) {
		return pathSpec{}, invalid("security group is too long or not printable")
	}
	src, aerr := pickSource(sources, req.GetSourceAddress())
	if aerr != nil {
		return pathSpec{}, aerr
	}
	sp := pathSpec{
		Principal: caller, Caps: caps, Source: src, Dest: req.GetDestination(),
		IntentTemplate: req.GetIntentTemplate().GetName(), SecurityGroup: req.GetSecurityGroup(),
	}
	if req.BandwidthBps != nil {
		b := req.GetBandwidthBps()
		sp.Bandwidth = &b
	}
	return sp, nil
}

// pickSource returns the declared address a request uses: the one it names, or
// the first declared. An address the endpoint did not declare is refused.
func pickSource(declared []netip.Addr, named string) (netip.Addr, *apiError) {
	if len(declared) == 0 {
		return netip.Addr{}, invalid("no source address was declared")
	}
	if named == "" {
		return declared[0], nil
	}
	a, err := parseAddr(named)
	if err != nil {
		return netip.Addr{}, invalid("source_address is not a valid address")
	}
	for _, d := range declared {
		if d == a {
			return a, nil
		}
	}
	return netip.Addr{}, outOfPolicy()
}

// validateCaps bounds what an endpoint declares.
func validateCaps(c *commonpb.Capabilities) *apiError {
	if c.GetMaxSidDepth() > maxSIDDepth {
		return invalid("max_sid_depth is out of range")
	}
	if len(c.GetEncapFlavors()) > maxListLen || len(c.GetUsidModes()) > maxListLen {
		return invalid("too many capabilities")
	}
	return nil
}

// parseSources parses and bounds declared source addresses.
func parseSources(in []string) ([]netip.Addr, *apiError) {
	if len(in) > maxSourceAddresses {
		return nil, invalid("too many source addresses")
	}
	out := make([]netip.Addr, 0, len(in))
	for _, s := range in {
		a, err := parseAddr(s)
		if err != nil {
			return nil, invalid("a source address is not a valid unicast address")
		}
		out = append(out, a)
	}
	return out, nil
}

// authorizeSession checks declared source addresses against policy.
func (s *Service) authorizeSession(caller *commonpb.Principal, sources []netip.Addr) *apiError {
	pol := s.policy.Current()
	if pol == nil {
		return unavailable("authorization is unavailable: no policy is held")
	}
	if !pol.AuthorizeSession(caller.GetPrincipalId(), sources) {
		return outOfPolicy()
	}
	return nil
}

// --- Leases ----------------------------------------------------------------------

// renew renews leases for principal.
//
// It also returns the replacements this renewal made live (the endpoint
// adopted them), which the caller rechecks with recheckAdopted after it has
// answered, so the answer comes before anything the recheck pushes.
func (s *Service) renew(principal string, in []*endpointpb.LeaseRenewal) (*endpointpb.RenewResult, []lease, *apiError) {
	if len(in) > maxListLen {
		return nil, nil, invalid("too many leases in one renewal")
	}
	var adopted []lease
	out := &endpointpb.RenewResult{}
	now := s.cfg.Now()
	for _, r := range in {
		if !validName(r.GetLeaseId(), maxIDLen) {
			return nil, nil, invalid("lease_id is too long or not printable")
		}
		// A policy change takes effect here: a lease its owner may no longer
		// hold is reported expired and left to run out. Nothing is withdrawn.
		if !s.mayRenew(principal, r.GetLeaseId()) {
			out.ExpiredLeaseIds = append(out.ExpiredLeaseIds, r.GetLeaseId())
			continue
		}
		// observed_bps is accepted and ignored: nothing is reserved in v0.1.
		l, wasPending, ok := s.leases.renewAdopting(principal, r.GetLeaseId(), now, s.cfg.LeaseDuration)
		if !ok {
			out.ExpiredLeaseIds = append(out.ExpiredLeaseIds, r.GetLeaseId())
			continue
		}
		if wasPending {
			adopted = append(adopted, l)
		}
		out.Renewed = append(out.Renewed, &commonpb.Lease{
			LeaseId: l.LeaseID, ExpiresAt: timestamppb.New(l.Expires),
			RenewInterval: durationpb.New(s.cfg.RenewInterval),
		})
	}
	return out, adopted, nil
}

// mayRenew reports whether the current policy still allows the lease's owner
// what the lease was issued for. With no policy held it fails closed, as every
// other decision does: the lease is not renewed, and is not withdrawn either.
func (s *Service) mayRenew(principal, leaseID string) bool {
	pol := s.policy.Current()
	if pol == nil {
		return false
	}
	l, ok := s.leases.get(principal, leaseID)
	if !ok {
		return true // the table reports it expired
	}
	if !pol.AuthorizeSession(principal, []netip.Addr{l.Spec.Source}) {
		return false
	}
	req := policy.PathRequest{
		IntentTemplate: l.Spec.IntentTemplate, Source: l.Spec.Source, SecurityGroup: l.Spec.SecurityGroup,
	}
	if t, err := s.resolver.Destination(l.Spec.Dest); err == nil {
		req.Destination = t.Prefix
	} else if lit, ok := s.literalPrefix(l.Spec.Dest); ok {
		req.Destination = lit
	} else {
		// The destination is not routed now and the recheck decides what
		// happens to the path; only the intent template is checked here.
		return pol.AuthorizeAssociationGroup(principal, l.Spec.IntentTemplate)
	}
	return pol.AuthorizePath(principal, req)
}

// release releases leases for principal. The agent holds no forwarding state,
// so there is nothing to drain: drain is accepted and has no effect.
func (s *Service) release(principal string, ids []string) *apiError {
	if len(ids) > maxListLen {
		return invalid("too many leases in one release")
	}
	for _, id := range ids {
		if !validName(id, maxIDLen) {
			return invalid("lease_id is too long or not printable")
		}
	}
	s.leases.release(principal, ids)
	return nil
}

// --- Rechecking installed paths (Replay and PollUpdates) ---------------------------

// recheck recomputes and re-authorizes an installed path. It returns nil if the
// path is still right, or the update the endpoint needs. A replacement gets a
// new path ID and lease; the old lease stays until the endpoint releases it,
// which is what makes the change make-before-break. A transient failure (the
// identity service is down, the request was cancelled) is returned as an error
// and never as a withdrawal: a path must not be pulled because the agent could
// not ask.
func (s *Service) recheck(ctx context.Context, l lease, sessionID string) (*endpointpb.PathUpdate, *planned, error) {
	withdraw := func(r commonpb.Reason) (*endpointpb.PathUpdate, *planned, error) {
		return &endpointpb.PathUpdate{PathId: l.PathID, Kind: endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW, Reason: r}, nil, nil
	}
	p, aerr := s.plan(ctx, l.Spec)
	if aerr != nil {
		switch {
		case aerr.Code == codes.InvalidArgument:
			// The intent template is gone or no longer computes: no path under it.
			return withdraw(commonpb.Reason_REASON_NO_PATH)
		case aerr.Reason != commonpb.Reason_REASON_UNSPECIFIED:
			return withdraw(aerr.Reason)
		}
		return nil, nil, aerr.status()
	}
	if sameInstructions(p.Instr, l.Instr) {
		return nil, p, nil
	}
	// An earlier recheck may already have issued this replacement.
	if l.Replacement != "" {
		if nl, ok := s.leases.byPathID(l.PrincipalID, l.Replacement); ok && sameInstructions(nl.Instr, p.Instr) {
			return replace(l.PathID, s.result(nl, p)), p, nil
		}
		// It is out of date too, and the endpoint never saw it.
		s.leases.dropPending(l.PrincipalID, l.Replacement)
	}
	res, aerr := s.issue(l.Spec, p, sessionID, true)
	if aerr != nil {
		return nil, nil, aerr.status()
	}
	s.leases.setReplacement(l.PrincipalID, l.LeaseID, res.GetPathId())
	return replace(l.PathID, res), p, nil
}

func replace(oldPath string, res *commonpb.PathResult) *endpointpb.PathUpdate {
	return &endpointpb.PathUpdate{
		PathId: oldPath, Kind: endpointpb.UpdateKind_UPDATE_KIND_REPLACE, Replacement: res,
		Reason: commonpb.Reason_REASON_TOPOLOGY_CHANGED,
	}
}

// replay handles an endpoint's report of what it has installed.
func (s *Service) replay(ctx context.Context, caller *commonpb.Principal, caps *commonpb.Capabilities, sources []netip.Addr, sessionID string, in *endpointpb.Replay) (*endpointpb.ReplayResult, *apiError) {
	if len(in.GetInstalled()) > s.cfg.MaxReplay {
		return nil, invalid("too many installed paths in one replay")
	}
	out := &endpointpb.ReplayResult{}
	now := s.cfg.Now()
	for _, ip := range in.GetInstalled() {
		if !validName(ip.GetPathId(), maxIDLen) || !validName(ip.GetLeaseId(), maxIDLen) || ip.GetPathId() == "" || ip.GetLeaseId() == "" {
			return nil, invalid("an installed path needs a path_id and a lease_id of valid length")
		}
		if !validName(ip.GetTopologyEpoch(), maxIDLen) {
			return nil, invalid("an installed path has a topology_epoch that is too long or not printable")
		}
		sp, aerr := replaySpec(caller, caps, sources, ip)
		if aerr != nil {
			return nil, aerr
		}
		l := lease{
			LeaseID: ip.GetLeaseId(), PathID: ip.GetPathId(), PrincipalID: caller.GetPrincipalId(),
			SessionID: sessionID, Expires: now.Add(s.cfg.LeaseDuration),
			Spec: sp, Instr: ip.GetInstructions(), Sequence: ip.GetTopologySequence(),
		}
		// An installed path from another epoch, or from one with no epoch,
		// carries a sequence that says nothing about this agent's topology: the
		// sequence is dropped, and the replayed instructions are rechecked
		// against the agent's current answer like any other, a replacement
		// being pushed if they differ.
		if !s.trusts(ip.GetTopologyEpoch(), ip.GetTopologySequence()) {
			l.Sequence = 0
		}
		upd, p, err := s.recheck(ctx, l, sessionID)
		if err != nil {
			return nil, unavailable("installed paths could not be checked; retry the replay")
		}
		if upd == nil {
			l.Basis, l.Broad, l.Sequence = p.Basis, p.Broad, p.Sequence
			if s.leases.reattach(l, s.cfg.MaxLeasesPerPrincipal) {
				out.KeptPathIds = append(out.KeptPathIds, ip.GetPathId())
				continue
			}
			// The IDs belong to someone else, or the principal is over its
			// quota: the endpoint gets a fresh path under new IDs.
			upd = s.replaceFresh(ctx, l, sessionID)
		}
		out.Updates = append(out.Updates, upd)
	}
	return out, nil
}

// replaceFresh issues a new path for an installed path whose IDs cannot be kept.
func (s *Service) replaceFresh(ctx context.Context, l lease, sessionID string) *endpointpb.PathUpdate {
	if p, aerr := s.plan(ctx, l.Spec); aerr == nil {
		if res, aerr := s.issue(l.Spec, p, sessionID, true); aerr == nil {
			return replace(l.PathID, res)
		}
	}
	return &endpointpb.PathUpdate{PathId: l.PathID, Kind: endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW, Reason: commonpb.Reason_REASON_NO_PATH}
}

// replaySpec rebuilds the spec of an installed path from what the endpoint
// echoed. The destination is the resolved prefix; the source must be one the
// session declared.
func replaySpec(caller *commonpb.Principal, caps *commonpb.Capabilities, sources []netip.Addr, ip *endpointpb.InstalledPath) (pathSpec, *apiError) {
	if _, err := netip.ParsePrefix(ip.GetDestinationPrefix()); err != nil {
		return pathSpec{}, invalid("an installed path has no valid destination_prefix")
	}
	if !validName(ip.GetIntentTemplate().GetName(), maxNameLen) || ip.GetIntentTemplate().GetName() == "" {
		return pathSpec{}, invalid("an installed path has no valid intent template")
	}
	src, aerr := pickSource(sources, ip.GetSourceAddress())
	if aerr != nil {
		return pathSpec{}, aerr
	}
	sp := pathSpec{
		Principal: caller, Caps: caps, Source: src, IntentTemplate: ip.GetIntentTemplate().GetName(),
		Dest: &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: ip.GetDestinationPrefix()}},
	}
	if ip.BandwidthBps != nil {
		b := ip.GetBandwidthBps()
		sp.Bandwidth = &b
	}
	return sp, nil
}

// pollUpdatesSince rechecks the listed paths of principal.
//
// Every listed path is rechecked against the agent's current answer whatever
// the poll claims: the sequence and epoch only say how much of the client's
// state the agent could believe (see trusts), and the agent believes none of it.
func (s *Service) pollUpdates(ctx context.Context, principal string, ids []string) (*endpointpb.PollUpdatesResponse, *apiError) {
	return s.pollUpdatesSince(ctx, principal, ids, 0, "")
}

func (s *Service) pollUpdatesSince(ctx context.Context, principal string, ids []string, _ uint64, sinceEpoch string) (*endpointpb.PollUpdatesResponse, *apiError) {
	if len(ids) > maxListLen {
		return nil, invalid("too many paths in one poll")
	}
	if !validName(sinceEpoch, maxIDLen) {
		return nil, invalid("since_topology_epoch is too long or not printable")
	}
	seq := s.g.Sequence()
	out := &endpointpb.PollUpdatesResponse{TopologySequence: seq, TopologyEpoch: s.epoch.String()}
	now := s.cfg.Now()
	for _, id := range ids {
		if !validName(id, maxIDLen) {
			return nil, invalid("path_id is too long or not printable")
		}
		l, ok := s.leases.byPathID(principal, id)
		if !ok || !now.Before(l.Expires) {
			// Unknown to this agent, or past its lease: the endpoint must ask again.
			out.Updates = append(out.Updates, &endpointpb.PathUpdate{PathId: id, Kind: endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW, Reason: commonpb.Reason_REASON_LEASE_EXPIRED})
			continue
		}
		// since_topology_sequence is only an optimization, and the request may
		// skip it (an untrusted one makes the whole poll recompute): policy, intent templates and attribute freshness change without the
		// topology moving, so every listed path is rechecked, and the class
		// cache makes that cheap.
		upd, p, err := s.recheck(ctx, l, l.SessionID)
		if err != nil {
			return nil, unavailable("paths could not be checked; retry the poll")
		}
		if upd != nil {
			out.Updates = append(out.Updates, upd)
		} else {
			s.leases.refresh(l.PrincipalID, l.LeaseID, p.Basis, p.Broad, p.Sequence)
		}
	}
	return out, nil
}

// --- Unary forms -----------------------------------------------------------------

// RequestPath implements endpointpb.EndpointServiceServer.
func (s *Service) RequestPath(ctx context.Context, req *endpointpb.RequestPathRequest) (*endpointpb.RequestPathResponse, error) {
	caller, err := s.callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.notReady(); err != nil {
		return nil, err
	}
	if aerr := s.refuseWhileFrozen(); aerr != nil {
		return nil, aerr.status()
	}
	if !s.allowUnary(caller.GetPrincipalId()) {
		return nil, status.Error(codes.ResourceExhausted, "too many requests")
	}
	if aerr := validateCaps(req.GetCapabilities()); aerr != nil {
		return nil, aerr.status()
	}
	sources, aerr := parseSources(req.GetSourceAddresses())
	if aerr == nil {
		aerr = s.authorizeSession(caller, sources)
	}
	if aerr != nil {
		return nil, aerr.status()
	}
	pr := req.GetRequest()
	if pr == nil {
		return nil, invalid("a request is required").status()
	}
	resp, aerr := s.requestPath(ctx, caller, req.GetCapabilities(), sources, pr, "")
	if aerr != nil && aerr.Reason == commonpb.Reason_REASON_UNSPECIFIED {
		// No reason to report: the agent could not ask, so this is a status.
		return nil, aerr.status()
	}
	return &endpointpb.RequestPathResponse{Response: resp}, nil
}

// RenewLeases implements endpointpb.EndpointServiceServer.
func (s *Service) RenewLeases(ctx context.Context, req *endpointpb.RenewLeasesRequest) (*endpointpb.RenewLeasesResponse, error) {
	caller, err := s.callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.notReady(); err != nil {
		return nil, err
	}
	if !s.allowUnary(caller.GetPrincipalId()) {
		return nil, status.Error(codes.ResourceExhausted, "too many requests")
	}
	res, adopted, aerr := s.renew(caller.GetPrincipalId(), req.GetRenewals())
	if aerr != nil {
		return nil, aerr.status()
	}
	s.recheckAdopted(adopted)
	return &endpointpb.RenewLeasesResponse{Result: res}, nil
}

// ReleaseLeases implements endpointpb.EndpointServiceServer.
func (s *Service) ReleaseLeases(ctx context.Context, req *endpointpb.ReleaseLeasesRequest) (*endpointpb.ReleaseLeasesResponse, error) {
	caller, err := s.callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.notReady(); err != nil {
		return nil, err
	}
	if !s.allowUnary(caller.GetPrincipalId()) {
		return nil, status.Error(codes.ResourceExhausted, "too many requests")
	}
	if aerr := s.release(caller.GetPrincipalId(), req.GetLeaseIds()); aerr != nil {
		return nil, aerr.status()
	}
	return &endpointpb.ReleaseLeasesResponse{}, nil
}

// PollUpdates implements endpointpb.EndpointServiceServer.
func (s *Service) PollUpdates(ctx context.Context, req *endpointpb.PollUpdatesRequest) (*endpointpb.PollUpdatesResponse, error) {
	caller, err := s.callerOf(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.notReady(); err != nil {
		return nil, err
	}
	if !s.allowUnary(caller.GetPrincipalId()) {
		return nil, status.Error(codes.ResourceExhausted, "too many requests")
	}
	res, aerr := s.pollUpdatesSince(ctx, caller.GetPrincipalId(), req.GetPathIds(), req.GetSinceTopologySequence(), req.GetSinceTopologyEpoch())
	if aerr != nil {
		return nil, aerr.status()
	}
	return res, nil
}

// allowUnary applies the per-principal rate limit to the unary forms.
func (s *Service) allowUnary(principal string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.limits[principal]
	if !ok {
		b = newBucket(s.cfg.RequestsPerSecond, s.cfg.Burst, s.cfg.Now())
		s.limits[principal] = b
	}
	return b.allow(s.cfg.Now())
}

// cloneCaps copies capabilities so a session's copy cannot change under it.
func cloneCaps(c *commonpb.Capabilities) *commonpb.Capabilities {
	if c == nil {
		return &commonpb.Capabilities{}
	}
	return proto.Clone(c).(*commonpb.Capabilities)
}
