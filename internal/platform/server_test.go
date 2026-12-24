// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package platform

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/identity"
)

// Dummy tokens for tests only.
const (
	hostToken = "dummy-host-token"
	opsToken  = "dummy-ops-token"
)

type syncBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// start runs the platform on an ephemeral loopback port and returns a
// connection and the captured log.
func start(t *testing.T) (*grpc.ClientConn, *syncBuf) {
	t.Helper()
	policy := "version: 3\nprincipals:\n" +
		"- {id: host-a, tenant: acme, tier: operator_managed, token_sha256: " + identity.HashToken(hostToken) + ",\n" +
		"   allowed_intent_templates: [low-latency], allowed_destination_prefixes: ['2001:db8:1::/48'], allowed_source_prefixes: ['2001:db8:a::/64']}\n" +
		"- {id: ops, tenant: platform, tier: operator_managed, operator: true, token_sha256: " + identity.HashToken(opsToken) + "}\n"
	path := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, lis, Config{Dev: true, PolicyFile: path}, slog.New(slog.NewTextHandler(logs, nil)))
	}()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Serve returned %v, want context.Canceled", err)
		}
	})
	return conn, logs
}

func as(token string) context.Context {
	return metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+token)
}

// TestWP5Acceptance walks the brief's WP5 criteria over real gRPC: a static
// token maps to a tenant; an operator registers an attribute, sets values and
// creates an intent template; a request outside policy is OUT_OF_POLICY.
func TestWP5Acceptance(t *testing.T) {
	conn, logs := start(t)

	t.Run("static token maps to a tenant", func(t *testing.T) {
		resp, err := identitypb.NewIdentityServiceClient(conn).Authenticate(context.Background(), &identitypb.AuthenticateRequest{
			Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: hostToken}}})
		if err != nil {
			t.Fatal(err)
		}
		if p := resp.Principal; p.TenantId != "acme" || p.PrincipalId != "host-a" || p.PolicyVersion != 3 {
			t.Fatalf("principal = %v", p)
		}
		_, err = identitypb.NewIdentityServiceClient(conn).Authenticate(context.Background(), &identitypb.AuthenticateRequest{
			Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: "wrong"}}})
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("code = %v", status.Code(err))
		}
	})

	t.Run("operator registers an attribute, sets values and creates an intent template", func(t *testing.T) {
		attrs := operatorpb.NewAttributeServiceClient(conn)
		intentTemplates := registrypb.NewIntentTemplateServiceClient(conn)
		ctx := as(opsToken)
		if _, err := attrs.RegisterAttribute(ctx, &operatorpb.RegisterAttributeRequest{Definition: &operatorpb.AttributeDefinition{
			Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
			AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED}}); err != nil {
			t.Fatal(err)
		}
		set, err := attrs.SetAttributeValues(ctx, &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{{
			ElementKey: "link-1", Attribute: "country_codes",
			Value: &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: "BEL"}}}}})
		if err != nil || set.Pending != 1 || set.Applied != 0 {
			t.Fatalf("set = %v, %v", set, err)
		}
		if _, err := intentTemplates.CreateIntentTemplate(ctx, &registrypb.CreateIntentTemplateRequest{IntentTemplate: &registrypb.IntentTemplate{
			Name: "low-latency", LinkFilter: "link.attributes.country_codes == 'BEL'", Cost: "link.delay_us"}}); err != nil {
			t.Fatal(err)
		}
		// An intent template naming an unregistered attribute is refused.
		_, err = intentTemplates.CreateIntentTemplate(ctx, &registrypb.CreateIntentTemplateRequest{IntentTemplate: &registrypb.IntentTemplate{
			Name: "bad", LinkFilter: "link.attributes.unregistered == 'x'"}})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatalf("code = %v", status.Code(err))
		}
	})

	t.Run("operator API refuses a caller without the operator role", func(t *testing.T) {
		_, err := operatorpb.NewAttributeServiceClient(conn).ListAttributes(as(hostToken), &operatorpb.ListAttributesRequest{})
		wantOutOfPolicy(t, err)
	})

	t.Run("the intent template service refuses a caller without the operator role", func(t *testing.T) {
		// The service moved to the registry package; it must stay operator-only.
		tpl := registrypb.NewIntentTemplateServiceClient(conn)
		_, err := tpl.CreateIntentTemplate(as(hostToken), &registrypb.CreateIntentTemplateRequest{IntentTemplate: &registrypb.IntentTemplate{Name: "x"}})
		wantOutOfPolicy(t, err)
		_, err = tpl.ListIntentTemplates(as(hostToken), &registrypb.ListIntentTemplatesRequest{})
		wantOutOfPolicy(t, err)
	})

	t.Run("operator API refuses a missing or bad token", func(t *testing.T) {
		_, err := operatorpb.NewAttributeServiceClient(conn).ListAttributes(context.Background(), &operatorpb.ListAttributesRequest{})
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("code = %v", status.Code(err))
		}
		_, err = operatorpb.NewAttributeServiceClient(conn).ListAttributes(as("bad"), &operatorpb.ListAttributesRequest{})
		if status.Code(err) != codes.Unauthenticated {
			t.Fatalf("code = %v", status.Code(err))
		}
	})

	t.Run("request outside policy is denied with OUT_OF_POLICY", func(t *testing.T) {
		id := identitypb.NewIdentityServiceClient(conn)
		path := func(intentTemplate, dest string) *identitypb.AuthorizeRequest {
			return &identitypb.AuthorizeRequest{PrincipalId: "host-a", Action: &identitypb.AuthorizeRequest_Path{Path: &identitypb.PathAuthorization{
				IntentTemplate: &commonpb.IntentTemplateRef{Name: intentTemplate}, ResolvedDestinationPrefix: dest, SourceAddress: "2001:db8:a::1"}}}
		}
		ok, err := id.Authorize(context.Background(), path("low-latency", "2001:db8:1::/64"))
		if err != nil || !ok.Allowed {
			t.Fatalf("in-policy request: %v, %v", ok, err)
		}
		for name, req := range map[string]*identitypb.AuthorizeRequest{
			"other intent template": path("gold", "2001:db8:1::/64"),
			"other destination":     path("low-latency", "2001:db8:99::/64"),
		} {
			resp, err := id.Authorize(context.Background(), req)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if resp.Allowed || resp.Reason != commonpb.Reason_REASON_OUT_OF_POLICY {
				t.Fatalf("%s: response = %v", name, resp)
			}
		}
	})

	t.Run("logs hold no credentials", func(t *testing.T) {
		out := logs.String()
		for _, tok := range []string{hostToken, opsToken, "Bearer"} {
			if strings.Contains(out, tok) {
				t.Fatalf("log contains %q:\n%s", tok, out)
			}
		}
		if !strings.Contains(out, "DEV MODE") {
			t.Fatalf("no dev-mode startup warning:\n%s", out)
		}
	})
}

func wantOutOfPolicy(t *testing.T, err error) {
	t.Helper()
	st := status.Convert(err)
	if st.Code() != codes.PermissionDenied {
		t.Fatalf("code = %v (%v)", st.Code(), err)
	}
	for _, d := range st.Details() {
		if ed, ok := d.(*commonpb.ErrorDetail); ok && ed.Reason == commonpb.Reason_REASON_OUT_OF_POLICY {
			return
		}
	}
	t.Fatalf("no OUT_OF_POLICY detail in %v", st.Details())
}

func TestServeFailsOnMissingPolicyFile(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	err = Serve(context.Background(), lis, Config{Dev: true, PolicyFile: filepath.Join(t.TempDir(), "missing.yaml")}, slog.New(slog.NewTextHandler(&syncBuf{}, nil)))
	if err == nil {
		t.Fatal("expected an error")
	}
}
