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
	"github.com/segmentrouting/ddte/internal/policy"
)

// The policy file, its decisions and its types are in internal/policy, which
// the TE agent and the registry use as well. The aliases keep this package's
// names for the platform's callers.
type (
	// Caller is an authenticated caller: the principal plus its roles.
	Caller = policy.Caller
	// Policy is a validated policy.
	Policy = policy.Policy
	// PolicyFile is the policy file.
	PolicyFile = policy.File
	// PrincipalSpec is one principal in the policy file.
	PrincipalSpec = policy.PrincipalSpec
)

var (
	// HashToken returns the hex SHA-256 of a token.
	HashToken = policy.HashToken
	// LoadPolicyFile reads and validates a policy file.
	LoadPolicyFile = policy.LoadPolicyFile
	// ParsePolicy parses and validates policy file contents.
	ParsePolicy = policy.ParsePolicy
	// NewPolicy validates a policy file's contents.
	NewPolicy = policy.NewPolicy
)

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
	allowed := false
	if _, known := s.policy.Lookup(req.GetPrincipalId()); known {
		var err error
		if allowed, err = s.decide(req); err != nil {
			return nil, err
		}
	}
	s.log.Info("authorize", "principal_id", req.GetPrincipalId(), "action", actionName(req), "allowed", allowed)
	resp := &identitypb.AuthorizeResponse{Allowed: allowed, PolicyVersion: s.policy.Version()}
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

// decide returns an INVALID_ARGUMENT error for malformed input, and otherwise
// whether the request is inside policy.
func (s *Service) decide(req *identitypb.AuthorizeRequest) (bool, error) {
	id := req.GetPrincipalId()
	switch a := req.GetAction().(type) {
	case *identitypb.AuthorizeRequest_Session:
		var addrs []netip.Addr
		for _, x := range a.Session.GetSourceAddresses() {
			addr, err := netip.ParseAddr(x)
			if err != nil {
				return false, status.Errorf(codes.InvalidArgument, "source address %q: %v", x, err)
			}
			addrs = append(addrs, addr)
		}
		return s.policy.AuthorizeSession(id, addrs), nil
	case *identitypb.AuthorizeRequest_Path:
		p := a.Path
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
		return s.policy.AuthorizePath(id, policy.PathRequest{
			IntentTemplate: p.GetIntentTemplate().GetName(), Destination: dest, Source: src, SecurityGroup: p.GetSecurityGroup(),
		}), nil
	case *identitypb.AuthorizeRequest_AssociationGroup:
		g := a.AssociationGroup
		if g.GetIntentTemplate().GetName() == "" {
			return false, status.Error(codes.InvalidArgument, "intent template name is required")
		}
		for _, m := range g.GetMemberAddresses() {
			if _, err := netip.ParseAddr(m); err != nil {
				return false, status.Errorf(codes.InvalidArgument, "member address %q: %v", m, err)
			}
		}
		return s.policy.AuthorizeAssociationGroup(id, g.GetIntentTemplate().GetName()), nil
	}
	return false, status.Error(codes.InvalidArgument, "unknown action")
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
