// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package registry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

// role is who may call a method. A method may allow more than one.
type role uint8

const (
	// rolePublic needs no credential.
	rolePublic role = 0
	// roleAgent is a TE agent (the policy's agent: true).
	roleAgent role = 1 << iota
	// roleOperator is an operator or a tool acting for one (operator: true).
	roleOperator
)

const (
	bw  = "/ddte.registry.v1alpha1.BandwidthService/"
	grp = "/ddte.registry.v1alpha1.GroupService/"
	pol = "/ddte.registry.v1alpha1.PolicyService/"
	tpl = "/ddte.registry.v1alpha1.IntentTemplateService/"
	vw  = "/ddte.registry.v1alpha1.RegistryViewService/"
)

// methodRoles is the one place that says who may call each method. The
// interceptor refuses a method that is not in it, and a test checks that every
// method the server registers is, so a new method cannot be served unguarded.
//
//   - The bandwidth and group registries and the policy stream are the agents'.
//   - WatchTemplates is read by agents and, for tools, by operators.
//   - Templates and colors are written and read by operators; agents get them
//     only through WatchTemplates.
//   - The views are operators'.
var methodRoles = map[string]role{
	bw + "Reserve": roleAgent, bw + "Resize": roleAgent, bw + "Move": roleAgent, bw + "Release": roleAgent,
	bw + "Confirm": roleAgent, bw + "WatchAvailable": roleAgent, bw + "WatchPreemptions": roleAgent,
	grp + "Designate": roleAgent, grp + "Renew": roleAgent, grp + "GetDesignation": roleAgent,
	pol + "WatchPolicy":          roleAgent,
	tpl + "WatchTemplates":       roleAgent | roleOperator,
	tpl + "CreateIntentTemplate": roleOperator, tpl + "GetIntentTemplate": roleOperator,
	tpl + "ListIntentTemplates": roleOperator, tpl + "DeleteIntentTemplate": roleOperator,
	tpl + "SetColor": roleOperator, tpl + "GetColor": roleOperator,
	tpl + "ListColors": roleOperator, tpl + "DeleteColor": roleOperator,
	vw + "ListReservations": roleOperator, vw + "ListAssociationGroups": roleOperator,
	"/grpc.health.v1.Health/Check": rolePublic, "/grpc.health.v1.Health/List": rolePublic, "/grpc.health.v1.Health/Watch": rolePublic,
}

// authenticator is the registry's one place a caller is identified. The
// identity comes from the verified client certificate; in dev mode, when the
// call is not on a TLS connection, from a static token. It then checks the
// method's role, and puts the caller in the context for the services.
type authenticator struct {
	policy interface{ Current() *basepolicy.Policy }
	dev    bool
	log    *slog.Logger
}

func (a *authenticator) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	ctx, err := a.check(ctx, info.FullMethod)
	if err != nil {
		return nil, err
	}
	return h(ctx, req)
}

func (a *authenticator) stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
	ctx, err := a.check(ss.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return h(srv, &callerStream{ServerStream: ss, ctx: ctx})
}

type callerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *callerStream) Context() context.Context { return s.ctx }

func (a *authenticator) check(ctx context.Context, method string) (context.Context, error) {
	need, known := methodRoles[method]
	if !known {
		// Fail closed: a method with no entry is refused to everyone.
		a.log.Error("method has no role; refused", "method", method)
		return nil, outOfPolicy()
	}
	if need == rolePublic {
		return ctx, nil
	}
	c, err := a.identify(ctx)
	if err != nil {
		// Neither the credential nor the reason it failed is logged or sent.
		a.log.Warn("unauthenticated call", "method", method)
		return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
	}
	if (need&roleAgent == 0 || !c.Agent) && (need&roleOperator == 0 || !c.Operator) {
		a.log.Info("call denied for its role", "principal_id", c.ID(), "method", method)
		return nil, outOfPolicy()
	}
	return caller.NewContext(ctx, caller.Caller{ID: c.ID(), Operator: c.Operator, Agent: c.Agent}), nil
}

var errNoCredential = errors.New("no credential")

func (a *authenticator) identify(ctx context.Context) (basepolicy.Caller, error) {
	pol := a.policy.Current()
	if p, ok := peer.FromContext(ctx); ok {
		if ti, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			chains := ti.State.VerifiedChains
			if len(chains) == 0 || len(chains[0]) == 0 {
				return basepolicy.Caller{}, errNoCredential
			}
			return pol.AuthenticateCertificate(chains[0][0])
		}
	}
	if !a.dev {
		return basepolicy.Caller{}, errNoCredential
	}
	if tok := bearer(ctx); tok != "" {
		if c, ok := pol.Authenticate(tok); ok {
			return c, nil
		}
	}
	return basepolicy.Caller{}, errNoCredential
}

// bearer returns the token from "authorization: Bearer <token>", or "".
func bearer(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	for _, v := range md.Get("authorization") {
		if tok, found := strings.CutPrefix(v, "Bearer "); found {
			return tok
		}
	}
	return ""
}

func outOfPolicy() error {
	return caller.Failure(codes.PermissionDenied, commonpb.Reason_REASON_OUT_OF_POLICY, "request is outside policy")
}

// checkRoles is run when the server starts: every method the server
// registered must have an entry in methodRoles, so a new method cannot be
// served without someone deciding who may call it.
func checkRoles(srv *grpc.Server) error {
	var missing []string
	for name, info := range srv.GetServiceInfo() {
		for _, m := range info.Methods {
			if _, ok := methodRoles["/"+name+"/"+m.Name]; !ok {
				missing = append(missing, "/"+name+"/"+m.Name)
			}
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return fmt.Errorf("methods with no role in methodRoles: %s", strings.Join(missing, ", "))
	}
	return nil
}
