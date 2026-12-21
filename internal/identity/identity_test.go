// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package identity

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
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// Dummy tokens for tests only; the policy holds their hashes.
const (
	hostToken     = "dummy-host-token"
	operatorToken = "dummy-operator-token"
)

func testPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := NewPolicy(PolicyFile{Version: 7, Principals: []PrincipalSpec{
		{
			ID: "host-a", TokenSHA256: HashToken(hostToken), Tenant: "acme", Tier: "operator_managed",
			SecurityGroups: []string{"web"}, IntentTemplates: []string{"low-latency"},
			DestPrefix: []string{"2001:db8:1::/48", "10.0.0.0/8"}, SrcPrefix: []string{"2001:db8:a::/64"},
		},
		{
			ID: "no-src", TokenSHA256: HashToken("dummy-no-src"), Tenant: "acme", Tier: "tenant_managed",
			IntentTemplates: []string{"low-latency"}, DestPrefix: []string{"2001:db8:1::/48"},
		},
		{ID: "ops", TokenSHA256: HashToken(operatorToken), Tenant: "platform", Tier: "operator_managed", Operator: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func pathReq(id, intentTemplate, dest, src, securityGroup string) *identitypb.AuthorizeRequest {
	return &identitypb.AuthorizeRequest{PrincipalId: id, Action: &identitypb.AuthorizeRequest_Path{Path: &identitypb.PathAuthorization{
		IntentTemplate: &commonpb.IntentTemplateRef{Name: intentTemplate}, ResolvedDestinationPrefix: dest, SourceAddress: src, SecurityGroup: securityGroup,
	}}}
}

func sessionReq(id string, addrs ...string) *identitypb.AuthorizeRequest {
	return &identitypb.AuthorizeRequest{PrincipalId: id, Action: &identitypb.AuthorizeRequest_Session{
		Session: &identitypb.SessionAuthorization{SourceAddresses: addrs}}}
}

func TestAuthorize(t *testing.T) {
	svc := NewService(testPolicy(t), quiet)
	tests := []struct {
		name    string
		req     *identitypb.AuthorizeRequest
		allowed bool
		code    codes.Code
	}{
		{"path inside policy", pathReq("host-a", "low-latency", "2001:db8:1:5::/64", "2001:db8:a::1", ""), true, codes.OK},
		{"path to the allowed prefix itself", pathReq("host-a", "low-latency", "2001:db8:1::/48", "2001:db8:a::1", ""), true, codes.OK},
		{"path to a shorter prefix than allowed", pathReq("host-a", "low-latency", "2001:db8::/32", "2001:db8:a::1", ""), false, codes.OK},
		{"path to a wider prefix with the same network address", pathReq("host-a", "low-latency", "10.0.0.0/7", "2001:db8:a::1", ""), false, codes.OK},
		{"path to a prefix outside", pathReq("host-a", "low-latency", "2001:db8:2::/48", "2001:db8:a::1", ""), false, codes.OK},
		{"path with IPv4 inside", pathReq("host-a", "low-latency", "10.1.0.0/16", "2001:db8:a::1", ""), true, codes.OK},
		{"intent template not allowed", pathReq("host-a", "secret-intent-template", "2001:db8:1::/48", "2001:db8:a::1", ""), false, codes.OK},
		{"source not allowed", pathReq("host-a", "low-latency", "2001:db8:1::/48", "2001:db8:b::1", ""), false, codes.OK},
		{"security group allowed", pathReq("host-a", "low-latency", "2001:db8:1::/48", "2001:db8:a::1", "web"), true, codes.OK},
		{"security group not allowed", pathReq("host-a", "low-latency", "2001:db8:1::/48", "2001:db8:a::1", "db"), false, codes.OK},
		{"unknown principal", pathReq("ghost", "low-latency", "2001:db8:1::/48", "2001:db8:a::1", ""), false, codes.OK},
		{"no source prefixes is denied until topology can resolve the attachment node",
			pathReq("no-src", "low-latency", "2001:db8:1::/48", "2001:db8:a::1", ""), false, codes.OK},
		{"session inside", sessionReq("host-a", "2001:db8:a::1", "2001:db8:a::2"), true, codes.OK},
		{"session with one address outside", sessionReq("host-a", "2001:db8:a::1", "2001:db8:b::1"), false, codes.OK},
		{"session with no declared addresses", sessionReq("host-a"), true, codes.OK},
		{"association group request allowed intent template", &identitypb.AuthorizeRequest{PrincipalId: "host-a", Action: &identitypb.AuthorizeRequest_AssociationGroup{
			AssociationGroup: &identitypb.AssociationGroupAuthorization{IntentTemplate: &commonpb.IntentTemplateRef{Name: "low-latency"}, MemberAddresses: []string{"2001:db8:a::1"}}}}, true, codes.OK},
		{"association group request other intent template", &identitypb.AuthorizeRequest{PrincipalId: "host-a", Action: &identitypb.AuthorizeRequest_AssociationGroup{
			AssociationGroup: &identitypb.AssociationGroupAuthorization{IntentTemplate: &commonpb.IntentTemplateRef{Name: "x"}}}}, false, codes.OK},
		{"no action", &identitypb.AuthorizeRequest{PrincipalId: "host-a"}, false, codes.InvalidArgument},
		{"bad destination prefix", pathReq("host-a", "low-latency", "not-a-prefix", "2001:db8:a::1", ""), false, codes.InvalidArgument},
		{"bad source address", pathReq("host-a", "low-latency", "2001:db8:1::/48", "nope", ""), false, codes.InvalidArgument},
		{"missing intent template", pathReq("host-a", "", "2001:db8:1::/48", "2001:db8:a::1", ""), false, codes.InvalidArgument},
		{"bad session address", sessionReq("host-a", "nope"), false, codes.InvalidArgument},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := svc.Authorize(context.Background(), tc.req)
			if got := status.Code(err); got != tc.code {
				t.Fatalf("code = %v (%v), want %v", got, err, tc.code)
			}
			if tc.code != codes.OK {
				return
			}
			if resp.GetAllowed() != tc.allowed {
				t.Fatalf("allowed = %v, want %v", resp.GetAllowed(), tc.allowed)
			}
			wantReason := commonpb.Reason_REASON_UNSPECIFIED
			if !tc.allowed {
				wantReason = commonpb.Reason_REASON_OUT_OF_POLICY
			}
			if resp.GetReason() != wantReason {
				t.Fatalf("reason = %v, want %v", resp.GetReason(), wantReason)
			}
			if resp.GetPolicyVersion() != 7 {
				t.Fatalf("policy version = %d, want 7", resp.GetPolicyVersion())
			}
		})
	}
}

func TestAuthenticate(t *testing.T) {
	svc := NewService(testPolicy(t), quiet)
	resp, err := svc.Authenticate(context.Background(), &identitypb.AuthenticateRequest{
		Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: hostToken}}})
	if err != nil {
		t.Fatal(err)
	}
	p := resp.GetPrincipal()
	if p.GetPrincipalId() != "host-a" || p.GetTenantId() != "acme" || p.GetPolicyVersion() != 7 ||
		p.GetTrustTier() != identitypb.TrustTier_TRUST_TIER_OPERATOR_MANAGED {
		t.Fatalf("unexpected principal: %v", p)
	}
	for _, tok := range []string{"", "wrong", strings.ToUpper(hostToken)} {
		_, err := svc.Authenticate(context.Background(), &identitypb.AuthenticateRequest{
			Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: tok}}})
		if status.Code(err) != codes.Unauthenticated {
			t.Errorf("token %q: code = %v, want Unauthenticated", tok, status.Code(err))
		}
	}
}

func TestOutOfPolicyErrorCarriesReasonAndNoRule(t *testing.T) {
	st := status.Convert(OutOfPolicy())
	if st.Code() != codes.PermissionDenied {
		t.Fatalf("code = %v", st.Code())
	}
	d, ok := st.Details()[0].(*commonpb.ErrorDetail)
	if !ok || d.GetReason() != commonpb.Reason_REASON_OUT_OF_POLICY {
		t.Fatalf("details = %v", st.Details())
	}
}

func TestParsePolicyRejectsBadFiles(t *testing.T) {
	good := HashToken("x")
	tests := []struct{ name, yaml string }{
		{"unknown field", "version: 1\nprincipals:\n- {id: a, tenant: t, tier: untrusted, token_sha256: " + good + ", tennant: oops}\n"},
		{"bad tier", "principals:\n- {id: a, tenant: t, tier: gold, token_sha256: " + good + "}\n"},
		{"plain token instead of hash", "principals:\n- {id: a, tenant: t, tier: untrusted, token_sha256: hunter2}\n"},
		{"missing tenant", "principals:\n- {id: a, tier: untrusted, token_sha256: " + good + "}\n"},
		{"bad prefix", "principals:\n- {id: a, tenant: t, tier: untrusted, token_sha256: " + good + ", allowed_destination_prefixes: [1.2.3.4/99]}\n"},
		{"duplicate token", "principals:\n- {id: a, tenant: t, tier: untrusted, token_sha256: " + good + "}\n- {id: b, tenant: t, tier: untrusted, token_sha256: " + good + "}\n"},
		{"duplicate id", "principals:\n- {id: a, tenant: t, tier: untrusted, token_sha256: " + good + "}\n- {id: a, tenant: t, tier: untrusted, token_sha256: " + HashToken("y") + "}\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParsePolicy([]byte(tc.yaml)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestInterceptor(t *testing.T) {
	ic := NewInterceptor(testPolicy(t), InterceptorOptions{
		Public:       []string{"/pub.Service/"},
		OperatorOnly: []string{"/op.Service/"},
	}, quiet)
	handler := func(ctx context.Context, _ any) (any, error) {
		c, ok := CallerFromContext(ctx)
		if !ok {
			return "anonymous", nil
		}
		return c.Principal.GetPrincipalId(), nil
	}
	ctxWith := func(auth ...string) context.Context {
		return metadata.NewIncomingContext(context.Background(), metadata.Pairs(pairs(auth)...))
	}
	tests := []struct {
		name   string
		ctx    context.Context
		method string
		want   any
		code   codes.Code
	}{
		{"public needs no token", ctxWith(), "/pub.Service/Do", "anonymous", codes.OK},
		{"no token", ctxWith(), "/other.Service/Do", nil, codes.Unauthenticated},
		{"bad token", ctxWith("Bearer nope"), "/other.Service/Do", nil, codes.Unauthenticated},
		{"token without Bearer prefix", ctxWith(hostToken), "/other.Service/Do", nil, codes.Unauthenticated},
		{"host token", ctxWith("Bearer " + hostToken), "/other.Service/Do", "host-a", codes.OK},
		{"host token on operator method", ctxWith("Bearer " + hostToken), "/op.Service/Do", nil, codes.PermissionDenied},
		{"operator token on operator method", ctxWith("Bearer " + operatorToken), "/op.Service/Do", "ops", codes.OK},
		{"no metadata at all", context.Background(), "/other.Service/Do", nil, codes.Unauthenticated},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ic.Unary(tc.ctx, nil, &grpc.UnaryServerInfo{FullMethod: tc.method}, handler)
			if status.Code(err) != tc.code {
				t.Fatalf("code = %v (%v), want %v", status.Code(err), err, tc.code)
			}
			if got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if tc.code == codes.PermissionDenied {
				d, _ := status.Convert(err).Details()[0].(*commonpb.ErrorDetail)
				if d.GetReason() != commonpb.Reason_REASON_OUT_OF_POLICY {
					t.Fatalf("operator denial reason = %v", d.GetReason())
				}
			}
		})
	}
}

func pairs(auth []string) []string {
	var kv []string
	for _, a := range auth {
		kv = append(kv, "authorization", a)
	}
	return kv
}

func TestDecisionsNeverLogCredentials(t *testing.T) {
	var buf strings.Builder
	log := slog.New(slog.NewTextHandler(&buf, nil))
	svc := NewService(testPolicy(t), log)
	_, _ = svc.Authenticate(context.Background(), &identitypb.AuthenticateRequest{
		Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: "dummy-wrong-token"}}})
	_, _ = svc.Authorize(context.Background(), pathReq("host-a", "x", "2001:db8:1::/48", "2001:db8:a::1", ""))
	if strings.Contains(buf.String(), "dummy-wrong-token") || strings.Contains(buf.String(), hostToken) {
		t.Fatalf("log contains a token:\n%s", buf.String())
	}
	if buf.Len() == 0 {
		t.Fatal("expected audit log output")
	}
}
