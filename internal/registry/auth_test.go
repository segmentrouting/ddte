// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package registry

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/internal/registry/caller"
)

const (
	agentToken = "dummy-agent-token"
	opsToken   = "dummy-ops-token"
	bothToken  = "dummy-both-token"
	hostToken  = "dummy-host-token"
)

type fixedPolicy struct{ p *basepolicy.Policy }

func (f fixedPolicy) Current() *basepolicy.Policy { return f.p }

func testAuth(t *testing.T, dev bool) *authenticator {
	t.Helper()
	p, err := basepolicy.NewPolicy(basepolicy.File{Version: 1, Principals: []basepolicy.PrincipalSpec{
		{ID: "agent-a", Tenant: "platform", Tier: "operator_managed", Agent: true, TokenSHA256: basepolicy.HashToken(agentToken)},
		{ID: "ops", Tenant: "platform", Tier: "operator_managed", Operator: true, TokenSHA256: basepolicy.HashToken(opsToken)},
		{ID: "both", Tenant: "platform", Tier: "operator_managed", Agent: true, Operator: true, TokenSHA256: basepolicy.HashToken(bothToken)},
		{ID: "host", Tenant: "acme", Tier: "operator_managed", TokenSHA256: basepolicy.HashToken(hostToken)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return &authenticator{policy: fixedPolicy{p}, dev: dev, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func withToken(tok string) context.Context {
	if tok == "" {
		return context.Background()
	}
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+tok))
}

// Every method is refused with no credential and with the wrong role, and
// allowed for the right one. The table is walked, so a method added to it is
// covered without a new test.
func TestEveryMethodChecksTheCallersRole(t *testing.T) {
	a := testAuth(t, true)
	handler := func(ctx context.Context, _ any) (any, error) { return caller.Identity(ctx), nil }
	for method, need := range methodRoles {
		t.Run(method, func(t *testing.T) {
			call := func(tok string) (any, error) {
				return a.unary(withToken(tok), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			}
			if need == rolePublic {
				if _, err := call(""); err != nil {
					t.Fatalf("a public method refused no credential: %v", err)
				}
				return
			}
			if _, err := call(""); status.Code(err) != codes.Unauthenticated {
				t.Errorf("no credential: code = %v, want Unauthenticated", status.Code(err))
			}
			if _, err := call("not-a-token"); status.Code(err) != codes.Unauthenticated {
				t.Errorf("bad token: code = %v, want Unauthenticated", status.Code(err))
			}
			for tok, roles := range map[string]role{agentToken: roleAgent, opsToken: roleOperator, bothToken: roleAgent | roleOperator, hostToken: 0} {
				got, err := call(tok)
				if roles&need != 0 {
					if err != nil || got == "" {
						t.Errorf("token with roles %b refused: %v", roles, err)
					}
					continue
				}
				if status.Code(err) != codes.PermissionDenied {
					t.Errorf("token with roles %b: code = %v, want PermissionDenied", roles, status.Code(err))
					continue
				}
				d, _ := status.Convert(err).Details()[0].(*commonpb.ErrorDetail)
				if d.GetReason() != commonpb.Reason_REASON_OUT_OF_POLICY {
					t.Errorf("reason = %v, want REASON_OUT_OF_POLICY", d.GetReason())
				}
			}
		})
	}
}

func TestAMethodWithNoRoleIsRefused(t *testing.T) {
	a := testAuth(t, true)
	_, err := a.unary(withToken(bothToken), nil, &grpc.UnaryServerInfo{FullMethod: "/ddte.registry.v1alpha1.NewService/New"},
		func(context.Context, any) (any, error) { return nil, nil })
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("code = %v, want PermissionDenied", status.Code(err))
	}
}

// Static tokens are dev mode only.
func TestAStaticTokenIsIgnoredOutsideDevMode(t *testing.T) {
	a := testAuth(t, false)
	_, err := a.unary(withToken(opsToken), nil, &grpc.UnaryServerInfo{FullMethod: tpl + "ListColors"},
		func(context.Context, any) (any, error) { return nil, nil })
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("code = %v, want Unauthenticated", status.Code(err))
	}
}

func TestTheRoleTableCoversWhatTheServerRegisters(t *testing.T) {
	srv := grpc.NewServer()
	registrypb.RegisterBandwidthServiceServer(srv, registrypb.UnimplementedBandwidthServiceServer{})
	registrypb.RegisterGroupServiceServer(srv, registrypb.UnimplementedGroupServiceServer{})
	registrypb.RegisterPolicyServiceServer(srv, registrypb.UnimplementedPolicyServiceServer{})
	registrypb.RegisterIntentTemplateServiceServer(srv, registrypb.UnimplementedIntentTemplateServiceServer{})
	registrypb.RegisterRegistryViewServiceServer(srv, registrypb.UnimplementedRegistryViewServiceServer{})
	if err := checkRoles(srv); err != nil {
		t.Fatal(err)
	}
	// And it notices a method that is not in the table.
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: "ddte.registry.v1alpha1.NewService", HandlerType: (*any)(nil),
		Methods: []grpc.MethodDesc{{MethodName: "New"}},
	}, struct{}{})
	if err := checkRoles(srv); err == nil || !strings.Contains(err.Error(), "NewService/New") {
		t.Fatalf("checkRoles = %v, want it to name the unguarded method", err)
	}
	// Every entry in the table is a real method, so a rename cannot leave a
	// stale entry that guards nothing.
	srv2 := grpc.NewServer()
	registrypb.RegisterBandwidthServiceServer(srv2, registrypb.UnimplementedBandwidthServiceServer{})
	registrypb.RegisterGroupServiceServer(srv2, registrypb.UnimplementedGroupServiceServer{})
	registrypb.RegisterPolicyServiceServer(srv2, registrypb.UnimplementedPolicyServiceServer{})
	registrypb.RegisterIntentTemplateServiceServer(srv2, registrypb.UnimplementedIntentTemplateServiceServer{})
	registrypb.RegisterRegistryViewServiceServer(srv2, registrypb.UnimplementedRegistryViewServiceServer{})
	have := map[string]bool{}
	for name, info := range srv2.GetServiceInfo() {
		for _, m := range info.Methods {
			have["/"+name+"/"+m.Name] = true
		}
	}
	for method := range methodRoles {
		if !strings.HasPrefix(method, "/grpc.health") && !have[method] {
			t.Errorf("methodRoles has %s, which no service registers", method)
		}
	}
}
