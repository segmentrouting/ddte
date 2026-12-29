// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/encoders"
)

// pathSpec is everything that decides a path, so it can be recomputed later
// (a Replay, a poll) without the original request.
type pathSpec struct {
	Principal      *commonpb.Principal
	Caps           *commonpb.Capabilities
	Source         netip.Addr
	Dest           *commonpb.Destination
	IntentTemplate string
	Bandwidth      *uint64
	SecurityGroup  string
}

// planned is a computed path, before it gets an ID and a lease.
type planned struct {
	Instr      []*commonpb.Instruction
	Metrics    *commonpb.MetricSummary
	Sequence   uint64
	DestPrefix netip.Prefix
	// Basis is what the path depends on, over every egress considered. Broad
	// means it depends on everything: a basis could not be listed, or an egress
	// failed in a way a removal could change.
	Basis basis
	Broad bool
}

// plan authorizes and computes one path. Order matters: nothing about the
// topology (whether a destination exists, whether an intent template exists) is
// revealed to a caller before policy has allowed the request.
func (s *Service) plan(ctx context.Context, sp pathSpec) (*planned, *apiError) {
	if sp.Principal.GetTrustTier() == commonpb.TrustTier_TRUST_TIER_UNTRUSTED {
		// A tier-3 endpoint gets a binding SID installed on its PE, which needs
		// the southbound push that v0.1 does not have.
		return nil, reasoned(commonpb.Reason_REASON_UNIMPLEMENTED, codes.Unimplemented, "paths for untrusted endpoints are not implemented")
	}
	target, rerr := s.resolver.Destination(sp.Dest)
	literal, hasLiteral := s.literalPrefix(sp.Dest)
	switch {
	case errors.Is(rerr, ErrInvalid):
		return nil, invalid(rerr.Error())
	case errors.Is(rerr, ErrUnknownService):
		return nil, noPath("unknown destination")
	case errors.Is(rerr, ErrNoRoute) && hasLiteral:
		// Authorize the prefix as asked, so a denied caller learns nothing.
		if aerr := s.authorizePath(ctx, sp, literal); aerr != nil {
			return nil, aerr
		}
		return nil, noPath("no advertised prefix covers the destination")
	case rerr != nil:
		return nil, noPath("destination cannot be resolved")
	}
	if aerr := s.authorizePath(ctx, sp, target.Prefix); aerr != nil {
		return nil, aerr
	}

	st := s.state.Load()
	prof, ok := st.intentTemplates[sp.IntentTemplate]
	if !ok {
		if why, bad := st.unusable[sp.IntentTemplate]; bad {
			return nil, invalid(fmt.Sprintf("intent template %q cannot be used: %s", sp.IntentTemplate, why))
		}
		return nil, invalid("unknown intent template")
	}
	src, err := s.resolver.Source(sp.Source.String())
	if err != nil {
		return nil, noPath("the source address is not attached to the network")
	}
	exact := encoders.ExactNone
	switch {
	case prof.exact:
		exact = encoders.ExactCompliance
	case sp.Bandwidth != nil:
		exact = encoders.ExactReservation
	}
	best, bs, broad, aerr := s.bestEgress(ctx, st, sp.Caps, src.Routers[0], target.Routers, prof, exact)
	if aerr != nil {
		return nil, aerr
	}
	instr, aerr := buildInstructions(best.Result, sp.Caps, target.Prefix)
	if aerr != nil {
		return nil, aerr
	}
	return &planned{Instr: instr, Metrics: metricsOf(best.Result), Sequence: best.Result.Sequence, DestPrefix: target.Prefix, Basis: bs, Broad: broad}, nil
}

// literalPrefix is the destination as the endpoint wrote it, as a prefix.
func (s *Service) literalPrefix(d *commonpb.Destination) (netip.Prefix, bool) {
	switch t := d.GetTarget().(type) {
	case *commonpb.Destination_Address:
		a, err := parseAddr(t.Address)
		return netip.PrefixFrom(a, a.BitLen()), err == nil
	case *commonpb.Destination_Prefix:
		p, err := netip.ParsePrefix(t.Prefix)
		return p, err == nil
	}
	return netip.Prefix{}, false
}

// authorizePath asks the identity service whether the path is inside policy.
func (s *Service) authorizePath(ctx context.Context, sp pathSpec, resolved netip.Prefix) *apiError {
	resp, err := s.identity.Authorize(ctx, &identitypb.AuthorizeRequest{
		PrincipalId: sp.Principal.GetPrincipalId(),
		Action: &identitypb.AuthorizeRequest_Path{Path: &identitypb.PathAuthorization{
			IntentTemplate:            &commonpb.IntentTemplateRef{Name: sp.IntentTemplate},
			Destination:               sp.Dest,
			ResolvedDestinationPrefix: resolved.String(),
			SourceAddress:             sp.Source.String(),
			BandwidthBps:              sp.Bandwidth,
			SecurityGroup:             sp.SecurityGroup,
		}},
	})
	return authorizeOutcome(resp, err)
}

// authorizeOutcome turns an Authorize answer into an error, failing closed: a
// service that cannot be asked denies nothing and allows nothing.
func authorizeOutcome(resp *identitypb.AuthorizeResponse, err error) *apiError {
	if err != nil {
		if status.Code(err) == codes.InvalidArgument {
			return invalid("the request was malformed")
		}
		return unavailable("authorization is unavailable")
	}
	if !resp.GetAllowed() {
		return outOfPolicy()
	}
	return nil
}

// bestEgress computes to every router that advertises the destination and
// keeps the cheapest, ties to the lower router key. A router that cannot be
// reached or encoded for is skipped while another works; if none works, a
// capability failure is reported in preference to no path, because it says
// what the endpoint can change.
func (s *Service) bestEgress(ctx context.Context, st *registry, caps *commonpb.Capabilities, from string, egress []string, prof *intentTemplate, exact encoders.Exactness) (classResult, basis, bool, *apiError) {
	routers := slices.Clone(egress)
	slices.Sort(routers)
	var best *classResult
	bs, broad := basis{}, false
	var capErr *encoders.CapabilityError
	for _, to := range routers {
		r := s.class(ctx, st, caps, from, to, prof, exact)
		var ce *encoders.CapabilityError
		switch {
		case r.Err == nil:
			if r.BasisOK {
				bs.union(r.Basis)
			} else {
				broad = true
			}
			if best == nil || r.Result.Path.Cost < best.Result.Path.Cost {
				best = &r
			}
		case errors.As(r.Err, &ce):
			broad = true
			if capErr == nil {
				capErr = ce
			}
		case errors.Is(r.Err, compute.ErrNoPath), errors.Is(r.Err, encoders.ErrNoSID):
		case errors.Is(r.Err, compute.ErrInvalid):
			return classResult{}, nil, false, invalid("the intent template cannot be computed")
		case ctx.Err() != nil:
			return classResult{}, nil, false, &apiError{Code: codes.Canceled, Message: "request cancelled"}
		default:
			return classResult{}, nil, false, &apiError{Code: codes.Internal, Message: "path computation failed"}
		}
	}
	switch {
	case best != nil:
		return *best, bs, broad, nil
	case capErr != nil:
		return classResult{}, nil, false, reasoned(commonpb.Reason_REASON_CAPABILITY_INSUFFICIENT, codes.FailedPrecondition, capErr.Reason).withDepth(capErr.RequiredSIDDepth)
	}
	return classResult{}, nil, false, noPath("no path satisfies the request")
}

func (e *apiError) withDepth(d uint32) *apiError {
	e.RequiredSD = d
	return e
}

// class returns one path class, computing it if the cache has no valid entry.
func (s *Service) class(ctx context.Context, st *registry, caps *commonpb.Capabilities, from, to string, prof *intentTemplate, exact encoders.Exactness) classResult {
	key := classKey{From: from, To: to, IntentTemplate: prof.name, Exact: exact, Caps: capsKey(caps)}
	seq, now := s.g.Sequence(), s.cfg.Now()
	if e, ok := st.classes.get(key, seq, now); ok {
		return e
	}
	res, err := st.engine.Compute(ctx, compute.Request{
		Source: from, Destination: to, IntentTemplate: prof.prepared, Exact: exact, Capabilities: caps,
	})
	e := classResult{Result: res, Err: err, Sequence: seq, At: now}
	if err == nil {
		e.Basis, e.BasisOK = basisOf(res)
	}
	if ctx.Err() == nil {
		// Taken before the computation, so a change that lands during it makes
		// the entry stale at once rather than wrong.
		st.classes.put(key, e)
	}
	return e
}

// buildInstructions writes the encoded path as an instruction. A path whose
// source and destination are one router has no SIDs and no instruction.
func buildInstructions(res compute.Result, caps *commonpb.Capabilities, dest netip.Prefix) ([]*commonpb.Instruction, *apiError) {
	carriers := res.Encoding.Carriers
	if len(carriers) == 0 {
		return nil, nil
	}
	flavor := chooseFlavor(caps)
	addrs := make([]netip.Addr, len(carriers))
	segs := make([]string, len(carriers))
	for i, c := range carriers {
		addrs[i], segs[i] = c.Address, c.Address.String()
	}
	in := &commonpb.Srv6Instruction{EncapFlavor: flavor, OuterDestination: segs[0], Segments: segs}
	if len(carriers) > 1 {
		// A reduced encapsulation carries the first segment in the outer
		// destination address and lists the rest; a full one lists them all.
		list, left := addrs[1:], len(addrs)-1
		if isReduced(flavor) {
			left = len(list)
		} else {
			list = addrs
		}
		if len(list) > int(caps.GetMaxSidDepth()) || len(list) > maxSRHSegments {
			return nil, reasoned(commonpb.Reason_REASON_CAPABILITY_INSUFFICIENT, codes.FailedPrecondition,
				fmt.Sprintf("the encapsulation needs an SRH of %d segments", len(list))).withDepth(uint32(len(list)))
		}
		in.Srh = buildSRH(list, byte(left), nextHeaderFor(flavor, dest))
	}
	return []*commonpb.Instruction{{Kind: &commonpb.Instruction_Srv6{Srv6: in}}}, nil
}

// metricsOf sums the path's link metrics. A metric a link lacks leaves the
// total absent; it is never counted as zero.
func metricsOf(res compute.Result) *commonpb.MetricSummary {
	m := &commonpb.MetricSummary{HopCount: uint32(len(res.Path.Hops))}
	var igp, te, delay uint64
	haveTE, haveDelay := true, true
	for _, h := range res.Path.Hops {
		igp += uint64(h.Link.GetIgpMetric())
		if h.Link.TeMetric == nil {
			haveTE = false
		} else {
			te += uint64(*h.Link.TeMetric)
		}
		if h.Link.DelayUs == nil {
			haveDelay = false
		} else {
			delay += uint64(*h.Link.DelayUs)
		}
	}
	m.IgpMetric = clamp32(igp)
	if haveTE && len(res.Path.Hops) > 0 {
		v := clamp32(te)
		m.TeMetric = &v
	}
	if haveDelay && len(res.Path.Hops) > 0 {
		v := clamp32(delay)
		m.DelayUs = &v
	}
	return m
}

func clamp32(v uint64) uint32 {
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}

// sameInstructions reports whether two instruction lists are identical.
func sameInstructions(a, b []*commonpb.Instruction) bool {
	return slices.EqualFunc(a, b, func(x, y *commonpb.Instruction) bool { return proto.Equal(x, y) })
}

// validName reports whether s is acceptable as an opaque identifier or name
// the endpoint chose: bounded and printable.
func validName(s string, limit int) bool {
	if len(s) > limit {
		return false
	}
	return !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}
