// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package identity

import (
	"context"
	"log/slog"
	"net/netip"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
)

// Caller is an authenticated caller: the principal plus whether it may use the
// operator API.
type Caller struct {
	Principal *identitypb.Principal
	Operator  bool
}

// Authenticate resolves a static token. Tokens are compared by hash, so no
// credential is held in memory or in the policy file.
func (p *Policy) Authenticate(token string) (Caller, bool) {
	if token == "" {
		return Caller{}, false
	}
	e, ok := p.byHash[HashToken(token)]
	if !ok {
		return Caller{}, false
	}
	return Caller{Principal: e.principal, Operator: e.operator}, true
}

// Version is the policy version carried in every decision.
func (p *Policy) Version() uint64 { return p.version }

// Service implements identitypb.IdentityServiceServer over a static policy.
// It is the dev-mode implementation: v1 swaps in identity-provider plugins.
type Service struct {
	identitypb.UnimplementedIdentityServiceServer
	policy *Policy
	log    *slog.Logger
}

// NewService returns a dev-mode IdentityService.
func NewService(p *Policy, log *slog.Logger) *Service {
	return &Service{policy: p, log: log}
}

// Authenticate implements identitypb.IdentityServiceServer.
func (s *Service) Authenticate(_ context.Context, req *identitypb.AuthenticateRequest) (*identitypb.AuthenticateResponse, error) {
	tok := req.GetCredential().GetStaticToken()
	c, ok := s.policy.Authenticate(tok)
	if !ok {
		// Neither the token nor the reason it failed is logged.
		s.log.Warn("authentication failed")
		return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
	}
	return &identitypb.AuthenticateResponse{Principal: c.Principal}, nil
}

// Authorize implements identitypb.IdentityServiceServer. A denial carries
// REASON_OUT_OF_POLICY and nothing about which rule failed; the audit log
// records the decision but not the rule either.
func (s *Service) Authorize(_ context.Context, req *identitypb.AuthorizeRequest) (*identitypb.AuthorizeResponse, error) {
	if req.GetAction() == nil {
		return nil, status.Error(codes.InvalidArgument, "action is required")
	}
	e, known := s.policy.byID[req.GetPrincipalId()]
	allowed := false
	if known {
		var err error
		if allowed, err = e.authorize(req); err != nil {
			return nil, err
		}
	}
	s.log.Info("authorize", "principal_id", req.GetPrincipalId(), "action", actionName(req), "allowed", allowed)
	resp := &identitypb.AuthorizeResponse{Allowed: allowed, PolicyVersion: s.policy.version}
	if !allowed {
		resp.Reason = commonpb.Reason_REASON_OUT_OF_POLICY
	}
	return resp, nil
}

func actionName(r *identitypb.AuthorizeRequest) string {
	switch r.GetAction().(type) {
	case *identitypb.AuthorizeRequest_Session:
		return "session"
	case *identitypb.AuthorizeRequest_Path:
		return "path"
	case *identitypb.AuthorizeRequest_AssociationGroup:
		return "association_group"
	}
	return "unknown"
}

// authorize returns an INVALID_ARGUMENT error for malformed input, and
// otherwise whether the request is inside policy.
func (e *entry) authorize(req *identitypb.AuthorizeRequest) (bool, error) {
	switch a := req.GetAction().(type) {
	case *identitypb.AuthorizeRequest_Session:
		return e.authorizeSession(a.Session)
	case *identitypb.AuthorizeRequest_Path:
		return e.authorizePath(a.Path)
	case *identitypb.AuthorizeRequest_AssociationGroup:
		return e.authorizeAssociationGroup(a.AssociationGroup)
	}
	return false, status.Error(codes.InvalidArgument, "unknown action")
}

// authorizeSession checks declared data-plane source addresses. A principal
// with no allowed source prefixes would be validated against its attachment
// node, which needs the topology service (WP3); until then it is denied.
func (e *entry) authorizeSession(s *identitypb.SessionAuthorization) (bool, error) {
	ok := true
	for _, a := range s.GetSourceAddresses() {
		addr, err := netip.ParseAddr(a)
		if err != nil {
			return false, status.Errorf(codes.InvalidArgument, "source address %q: %v", a, err)
		}
		if !covers(e.src, addr) {
			ok = false
		}
	}
	return ok, nil
}

func (e *entry) authorizePath(p *identitypb.PathAuthorization) (bool, error) {
	if p.GetIntentTemplate().GetName() == "" {
		return false, status.Error(codes.InvalidArgument, "intent template name is required")
	}
	dest, err := netip.ParsePrefix(p.GetResolvedDestinationPrefix())
	if err != nil {
		return false, status.Errorf(codes.InvalidArgument, "resolved destination prefix: %v", err)
	}
	src, err := netip.ParseAddr(p.GetSourceAddress())
	if err != nil {
		return false, status.Errorf(codes.InvalidArgument, "source address: %v", err)
	}
	// Every check runs, so the time taken does not reveal which one failed.
	ok := e.intentTemplates[p.GetIntentTemplate().GetName()]
	ok = coversPrefix(e.dest, dest.Masked()) && ok
	ok = covers(e.src, src) && ok
	if g := p.GetSecurityGroup(); g != "" {
		ok = e.securityGroups[g] && ok
	}
	return ok, nil
}

func (e *entry) authorizeAssociationGroup(g *identitypb.AssociationGroupAuthorization) (bool, error) {
	if g.GetIntentTemplate().GetName() == "" {
		return false, status.Error(codes.InvalidArgument, "intent template name is required")
	}
	for _, a := range g.GetMemberAddresses() {
		if _, err := netip.ParseAddr(a); err != nil {
			return false, status.Errorf(codes.InvalidArgument, "member address %q: %v", a, err)
		}
	}
	return e.intentTemplates[g.GetIntentTemplate().GetName()], nil
}

func covers(allowed []netip.Prefix, a netip.Addr) bool {
	for _, p := range allowed {
		if p.Contains(a.Unmap()) || p.Contains(a) {
			return true
		}
	}
	return false
}

// coversPrefix reports whether q lies inside one of the allowed prefixes, so
// an allowed 2001:db8::/32 permits 2001:db8:1::/48 but not the reverse.
func coversPrefix(allowed []netip.Prefix, q netip.Prefix) bool {
	for _, p := range allowed {
		if p.Addr().Is4() == q.Addr().Is4() && p.Bits() <= q.Bits() && p.Contains(q.Addr()) {
			return true
		}
	}
	return false
}

// OutOfPolicy is the error for a denied request: PERMISSION_DENIED with an
// ErrorDetail of REASON_OUT_OF_POLICY. It never names the rule.
func OutOfPolicy() error {
	st := status.New(codes.PermissionDenied, "request is outside policy")
	if withDetail, err := st.WithDetails(&commonpb.ErrorDetail{
		Reason: commonpb.Reason_REASON_OUT_OF_POLICY, Message: "request is outside policy",
	}); err == nil {
		st = withDetail
	}
	return st.Err()
}
