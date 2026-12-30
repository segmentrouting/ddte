// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package registry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/mtls/mtlstest"
)

// mtlsRegistry starts a registry outside dev mode: mTLS only, identities from
// client certificates.
func mtlsRegistry(t *testing.T) (lis net.Listener, pki *mtlstest.PKI, policyPath string, stop func()) {
	t.Helper()
	pki = mtlstest.New(t)
	server := pki.Server("registry")
	var err error
	if lis, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	policyPath = writePolicy(t, "1")
	cfg := Config{PostgresDSN: dsn(t), PostgresSchema: schemaName(t), PolicyFile: policyPath, PolicyPoll: 20 * time.Millisecond,
		TLSCert: server.Cert, TLSKey: server.Key, TLSClientCA: pki.CAFile}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, lis, cfg, quiet()) }()
	return lis, pki, policyPath, func() {
		cancel()
		if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Serve = %v", err)
		}
	}
}

func dialTLS(lis net.Listener, f mtls.Files, tune func(*tls.Config)) (*grpc.ClientConn, error) {
	tc, err := mtls.Client(f)
	if err != nil {
		return nil, err
	}
	if tune != nil {
		tune(tc)
	}
	return grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(tc)))
}

func mustPool(t *testing.T, path string) *x509.CertPool {
	t.Helper()
	pem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AppendCertsFromPEM(pem)
	return p
}

func wantCode(t *testing.T, what string, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Errorf("%s: code = %v (%v), want %v", what, status.Code(err), err, code)
	}
}

func TestMTLSRolesFollowTheCertificate(t *testing.T) {
	lis, pki, _, stop := mtlsRegistry(t)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	agent, err := dialTLS(lis, pki.Client("agent", agentURI), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = agent.Close() }()
	ops, err := dialTLS(lis, pki.Client("ops", opsURI), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ops.Close() }()
	host, err := dialTLS(lis, pki.Client("host", endpointURI), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Close() }()
	stranger, err := dialTLS(lis, pki.Client("stranger", "spiffe://ddte.dev/te-agent/nobody"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stranger.Close() }()

	key := &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g"}
	designate := func(c *grpc.ClientConn) error {
		_, err := registrypb.NewGroupServiceClient(c).Designate(ctx, &registrypb.DesignateRequest{Key: key, AgentAddress: "a.example.net:9000"}, grpc.WaitForReady(true))
		return err
	}
	listColors := func(c *grpc.ClientConn) error {
		_, err := registrypb.NewIntentTemplateServiceClient(c).ListColors(ctx, &registrypb.ListColorsRequest{}, grpc.WaitForReady(true))
		return err
	}
	if err := designate(agent); err != nil {
		t.Errorf("the agent's own method: %v", err)
	}
	if err := listColors(ops); err != nil {
		t.Errorf("the operator's own method: %v", err)
	}
	wantCode(t, "an operator on an agent method", designate(ops), codes.PermissionDenied)
	wantCode(t, "an agent on an operator method", listColors(agent), codes.PermissionDenied)
	wantCode(t, "a host on an agent method", designate(host), codes.PermissionDenied)
	wantCode(t, "a host on an operator method", listColors(host), codes.PermissionDenied)
	wantCode(t, "a certificate that matches no principal, agent method", designate(stranger), codes.Unauthenticated)
	wantCode(t, "a certificate that matches no principal, operator method", listColors(stranger), codes.Unauthenticated)

	// WatchTemplates is for agents and operators.
	for name, c := range map[string]*grpc.ClientConn{"agent": agent, "operator": ops} {
		w, err := registrypb.NewIntentTemplateServiceClient(c).WatchTemplates(ctx, &registrypb.WatchTemplatesRequest{}, grpc.WaitForReady(true))
		if err == nil {
			_, err = w.Recv()
		}
		if err != nil {
			t.Errorf("%s WatchTemplates: %v", name, err)
		}
	}
	w, err := registrypb.NewIntentTemplateServiceClient(host).WatchTemplates(ctx, &registrypb.WatchTemplatesRequest{}, grpc.WaitForReady(true))
	if err == nil {
		_, err = w.Recv()
	}
	wantCode(t, "a host on WatchTemplates", err, codes.PermissionDenied)

	// A static token means nothing outside dev mode, and tokens are never sent.
	pw, err := registrypb.NewPolicyServiceClient(agent).WatchPolicy(ctx, &registrypb.WatchPolicyRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	m, err := pw.Recv()
	if err != nil || m.GetPolicy().GetVersion() != 1 || len(m.GetPolicy().GetPrincipals()) != 3 {
		t.Fatalf("WatchPolicy first = %v, %v", m, err)
	}
	for _, p := range m.GetPolicy().GetPrincipals() {
		if len(p.GetStaticTokenSha256()) != 0 {
			t.Errorf("%s: a token hash was sent outside dev mode", p.GetPrincipal().GetPrincipalId())
		}
	}
	// The error of a server stream arrives on the first Recv.
	ow, err := registrypb.NewPolicyServiceClient(ops).WatchPolicy(ctx, &registrypb.WatchPolicyRequest{}, grpc.WaitForReady(true))
	if err == nil {
		_, err = ow.Recv()
	}
	wantCode(t, "an operator on WatchPolicy", err, codes.PermissionDenied)
}

func TestMTLSRefusesWhatItShould(t *testing.T) {
	lis, pki, policyPath, stop := mtlsRegistry(t)
	defer stop()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	agentFiles := pki.Client("agent", agentURI)
	call := func(c *grpc.ClientConn) error {
		_, err := registrypb.NewGroupServiceClient(c).GetDesignation(ctx, &registrypb.GetDesignationRequest{
			Key: &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g"}}, grpc.WaitForReady(false))
		return err
	}

	// No client certificate: the handshake fails.
	noCert, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: mustPool(t, pki.CAFile)})))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = noCert.Close() }()
	wantCode(t, "no client certificate", call(noCert), codes.Unavailable)

	// A certificate from another CA.
	other := mtlstest.New(t).Client("agent", agentURI)
	other.CA = pki.CAFile
	rogue, err := dialTLS(lis, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rogue.Close() }()
	wantCode(t, "a certificate from another CA", call(rogue), codes.Unavailable)

	// TLS 1.2 is refused.
	old, err := dialTLS(lis, agentFiles, func(c *tls.Config) { c.MinVersion, c.MaxVersion = tls.VersionTLS12, tls.VersionTLS12 })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = old.Close() }()
	wantCode(t, "TLS 1.2", call(old), codes.Unavailable)

	// A static token on a connection with no certificate gets nowhere, and a
	// plaintext client cannot talk to the listener at all.
	plain, err := dialDev(lis, agentToken)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plain.Close() }()
	wantCode(t, "plaintext with a token", call(plain), codes.Unavailable)

	// The right certificate works; a policy change reaches a watching agent,
	// and a file whose version is not higher does not.
	good, err := dialTLS(lis, agentFiles, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = good.Close() }()
	w, err := registrypb.NewPolicyServiceClient(good).WatchPolicy(ctx, &registrypb.WatchPolicyRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	if m, err := w.Recv(); err != nil || m.GetPolicy().GetVersion() != 1 {
		t.Fatalf("first = %v, %v", m, err)
	}
	if err := os.WriteFile(policyPath, []byte(strings.Replace(policyText("1"), "host-h", "host-changed", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	// That was the same version, so it was ignored. This one is taken, and
	// the next message is version 3.
	if err := os.WriteFile(policyPath, []byte(strings.Replace(policyText("3"), "host-h", "host-changed", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := w.Recv()
	if err != nil || m.GetPolicy().GetVersion() != 3 {
		t.Fatalf("after the change = %v, %v; want version 3", m, err)
	}
	found := false
	for _, p := range m.GetPolicy().GetPrincipals() {
		found = found || p.GetPrincipal().GetPrincipalId() == "host-changed"
	}
	if !found {
		t.Fatal("the changed principal is not in the new policy")
	}
}
