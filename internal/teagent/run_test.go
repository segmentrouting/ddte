// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/internal/policy"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func fileOf(content string) func(string) ([]byte, error) {
	return func(string) ([]byte, error) { return []byte(content), nil }
}

func TestParseConfig(t *testing.T) {
	tok := map[string]string{TokenEnv: "dummy-token", RegistryTokenEnv: "dummy-registry-token"}
	merge := func(m map[string]string) map[string]string {
		out := map[string]string{TokenEnv: "dummy-token", RegistryTokenEnv: "dummy-registry-token"}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		file    string
		check   func(AgentConfig) bool
		wantErr string
	}{
		{name: "defaults", args: []string{"-dev"}, env: tok,
			check: func(c AgentConfig) bool {
				return c.Listen == "127.0.0.1:8444" && c.Platform == "" && c.AttributePoll == 30*time.Second && c.Registry == "127.0.0.1:8445" && !c.PlatformAttributes && c.TemplatesFile == "ddte-te-agent-templates.pb" && c.PolicyFile == "ddte-te-agent-policy.pb" && c.PlatformToken == "dummy-token"
			}},
		{name: "naming a platform turns its attributes on", args: []string{"-dev", "-platform", "p:1"}, env: tok,
			check: func(c AgentConfig) bool {
				return c.Platform == "p:1" && c.PlatformAttributes && c.PlatformToken == "dummy-token"
			}},
		{name: "a platform with attributes off", args: []string{"-dev", "-platform", "p:1", "-platform-attributes=false"}, env: tok,
			check: func(c AgentConfig) bool { return c.Platform == "p:1" && !c.PlatformAttributes }},
		{name: "attributes without a platform", args: []string{"-dev", "-platform-attributes"}, env: tok, wantErr: "platform-attributes needs a platform"},
		{name: "no platform needs no platform token", args: []string{"-dev"}, env: map[string]string{RegistryTokenEnv: "x"},
			check: func(c AgentConfig) bool { return c.Platform == "" && c.PlatformToken == "" }},
		{name: "service layer routers from flags", args: []string{"-dev", "-sl-router", "r05=127.0.0.1:57777", "-sl-router", "r06=127.0.0.1:57778", "-sl-tls-skip-verify", "-sl-hold-down", "45s", "-sl-domain", "r05=7"},
			env: map[string]string{RegistryTokenEnv: "x", "DDTE_TE_AGENT_SL_USERNAME": "lab", "DDTE_TE_AGENT_SL_PASSWORD": "pw"},
			check: func(c AgentConfig) bool {
				f := c.SLFeed
				return f != nil && len(f.Routers) == 2 && f.HoldDown == 45*time.Second && f.Routers[0].Username == "lab" && f.Routers[0].Domain != nil && *f.Routers[0].Domain == 7 && f.Routers[1].Domain == nil
			}},
		{name: "service layer routers from the environment", args: []string{"-dev"},
			env:   map[string]string{RegistryTokenEnv: "x", "DDTE_TE_AGENT_SL_ROUTER": "r05=127.0.0.1:1,r06=127.0.0.1:2", "DDTE_TE_AGENT_SL_INSECURE": "true"},
			check: func(c AgentConfig) bool { return c.SLFeed != nil && len(c.SLFeed.Routers) == 2 }},
		{name: "no service layer routers, no feed", args: []string{"-dev"}, env: tok, check: func(c AgentConfig) bool { return c.SLFeed == nil }},
		{name: "a bad service layer router", args: []string{"-dev", "-sl-router", "r05"}, env: tok, wantErr: "NAME=HOST:PORT"},
		{name: "plaintext off loopback needs allow-non-loopback", args: []string{"-dev", "-sl-router", "r05=192.0.2.5:57777", "-sl-insecure"}, env: tok, wantErr: "allow-non-loopback"},
		{name: "the dump is for dev mode only", args: []string{"-topology-dump", "/tmp/x.json"}, env: tok, wantErr: "dev"},
		{name: "the dump in dev mode", args: []string{"-dev", "-topology-dump", "/tmp/x.json"}, env: tok, check: func(c AgentConfig) bool { return c.TopologyDump == "/tmp/x.json" }},
		{name: "flag beats environment beats file", args: []string{"-config", "c.yaml", "-platform", "flag:1"},
			env:  merge(map[string]string{"DDTE_TE_AGENT_PLATFORM": "env:2", "DDTE_TE_AGENT_ATTRIBUTE_POLL": "5s", "DDTE_TE_AGENT_DEV": "true"}),
			file: "platform: file:3\nattribute-poll: 1s\nlease-duration: 2m\nregistry: reg:9\n",
			check: func(c AgentConfig) bool {
				return c.Platform == "flag:1" && c.AttributePoll == 5*time.Second && c.LeaseDuration == 2*time.Minute && c.Registry == "reg:9"
			}},
		{name: "not dev mode needs the registry certificate", args: nil, env: tok, wantErr: "registry connection needs mTLS"},
		{name: "not dev mode needs the listener certificate", args: []string{"-registry-tls-ca", "ca", "-registry-tls-cert", "c", "-registry-tls-key", "k"},
			env: map[string]string{TokenEnv: "x"}, wantErr: "Endpoint API needs mTLS"},
		{name: "not dev mode with every certificate", args: []string{"-registry-tls-ca", "ca", "-registry-tls-cert", "c", "-registry-tls-key", "k", "-tls-client-ca", "x"},
			env: map[string]string{TokenEnv: "x"}, wantErr: "go together"},
		{name: "mTLS outside dev mode, non-loopback", args: []string{"-listen", "0.0.0.0:9", "-registry-tls-ca", "ca", "-registry-tls-cert", "c", "-registry-tls-key", "k", "-tls-client-ca", "ca", "-tls-cert", "c", "-tls-key", "k"},
			env: map[string]string{TokenEnv: "x"}, check: func(c AgentConfig) bool { return !c.Dev && c.listenFiles().Complete() && c.Listen == "0.0.0.0:9" }},
		{name: "no policy file", args: []string{"-dev", "-policy-file", ""}, env: tok, wantErr: "policy-file is required"},
		{name: "no token", args: []string{"-dev", "-platform", "p:1"}, env: map[string]string{RegistryTokenEnv: "x"}, wantErr: TokenEnv},
		{name: "no registry credential", args: []string{"-dev"}, env: map[string]string{TokenEnv: "x"}, wantErr: RegistryTokenEnv},
		{name: "a registry certificate needs no registry token", args: []string{"-dev", "-registry-tls-ca", "ca", "-registry-tls-cert", "c", "-registry-tls-key", "k"},
			env: map[string]string{TokenEnv: "x"}, check: func(c AgentConfig) bool { return c.registryFiles().Complete() }},
		{name: "part of a registry certificate", args: []string{"-dev", "-registry-tls-cert", "c"}, env: tok, wantErr: "go together"},
		{name: "the token cannot come from a flag or file", args: []string{"-dev", "-config", "c.yaml"}, env: nil, file: "dev: true\nplatformtoken: x\n", wantErr: "field platformtoken not found"},
		{name: "not loopback", args: []string{"-dev", "-listen", "0.0.0.0:9"}, env: tok, wantErr: "not loopback"},
		{name: "empty host means every interface", args: []string{"-dev", "-listen", ":9"}, env: tok, wantErr: "not loopback"},
		{name: "non-loopback allowed on request", args: []string{"-dev", "-listen", "0.0.0.0:9", "-allow-non-loopback"}, env: tok,
			check: func(c AgentConfig) bool { return c.Listen == "0.0.0.0:9" }},
		{name: "a bad duration", args: []string{"-dev", "-attribute-poll", "soon"}, env: tok, wantErr: "soon"},
		{name: "a non-positive poll", args: []string{"-dev", "-attribute-poll", "0s"}, env: tok, wantErr: "attribute-poll must be positive"},
		{name: "no registry", args: []string{"-dev", "-registry", ""}, env: tok, wantErr: "registry is required"},
		{name: "platform attributes can be turned off", args: []string{"-dev", "-platform-attributes=false"}, env: tok,
			check: func(c AgentConfig) bool { return !c.PlatformAttributes }},
		{name: "unknown file key", args: []string{"-config", "c.yaml", "-dev"}, env: tok, file: "nope: 1\n", wantErr: "field nope not found"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.env
			if tc.file != "" && e == nil {
				e = map[string]string{}
			}
			cfg, err := ParseConfig(tc.args, envOf(e), fileOf(tc.file), io.Discard)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !tc.check(cfg) {
				t.Errorf("config %+v", cfg)
			}
		})
	}
}

func TestLoadServices(t *testing.T) {
	good, err := LoadServices("s.yaml", fileOf("services:\n  llm: 2001:db8:b::7/48\n  v4: 10.1.2.3/8\n"))
	if err != nil {
		t.Fatal(err)
	}
	if good["llm"] != netip.MustParsePrefix("2001:db8:b::/48") || good["v4"] != netip.MustParsePrefix("10.0.0.0/8") {
		t.Errorf("services %v", good)
	}
	if m, err := LoadServices("", nil); m != nil || err != nil {
		t.Errorf("no file: %v, %v", m, err)
	}
	for name, content := range map[string]string{
		"a bad prefix":   "services:\n  x: nope\n",
		"an empty name":  "services:\n  \"\": 10.0.0.0/8\n",
		"an unknown key": "svc:\n  x: 10.0.0.0/8\n",
		"not a map":      "services: [a]\n",
	} {
		if _, err := LoadServices("s.yaml", fileOf(content)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := LoadServices("s.yaml", func(string) ([]byte, error) { return nil, errors.New("gone") }); err == nil {
		t.Error("an unreadable file was accepted")
	}
	if m, err := LoadServices("s.yaml", fileOf("")); err != nil || len(m) != 0 {
		t.Errorf("an empty file: %v, %v", m, err)
	}
}

const agentToken = "dummy-agent-operator-token"

// startPlatform runs a stand-in for ddte-platform on a loopback port: the real
// IdentityService and interceptor (so the agent's operator token is checked,
// as in dev mode), a scripted topology, and an operator API.
func startPlatform(t *testing.T, nt *datasettest.Net, names []string, withAttributes bool) string {
	t.Helper()
	pf := policyFor(names)
	pf.Principals = append(pf.Principals, identity.PrincipalSpec{
		ID: "agent", TokenSHA256: identity.HashToken(agentToken), Tenant: "ops", Tier: "operator_managed", Operator: true,
	})
	pol, err := identity.NewPolicy(pf)
	if err != nil {
		t.Fatal(err)
	}
	ic := identity.NewInterceptor(pol, identity.InterceptorOptions{
		Public:       []string{"/ddte.identity.v1alpha1.IdentityService/"},
		OperatorOnly: []string{"/ddte.operator.v1alpha1.", "/ddte.topology.v1alpha1."},
	}, quiet)
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(ic.Unary), grpc.ChainStreamInterceptor(ic.Stream))
	identitypb.RegisterIdentityServiceServer(srv, identity.NewService(pol, quiet))
	topologypb.RegisterTopologyServiceServer(srv, &fakeTopology{snapshots: []fakeSnapshot{{seq: 7, chunks: [][]*topologypb.Element{nt.Elements}}}})
	if withAttributes {
		op := &fakeOperator{}
		operatorpb.RegisterAttributeServiceServer(srv, op)
	}

	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); <-done })
	return lis.Addr().String()
}

// startRegistry runs a stand-in for ddte-registry that serves the given
// templates to every watcher.
func startRegistry(t *testing.T, names []string) string {
	t.Helper()
	var ts []*registrypb.IntentTemplate
	for _, n := range names {
		ts = append(ts, &registrypb.IntentTemplate{Name: n})
	}
	return startRegistryWith(t, ts)
}

// startRegistryWith is startRegistry for templates that carry more than a name.
func startRegistryWith(t *testing.T, templates []*registrypb.IntentTemplate) string {
	t.Helper()
	var names []string
	for _, tpl := range templates {
		names = append(names, tpl.GetName())
	}
	reg := newFakeRegistry()
	srv := grpc.NewServer()
	registrypb.RegisterIntentTemplateServiceServer(srv, reg)
	pol, err := policy.NewPolicy(policyFor(names))
	if err != nil {
		t.Fatal(err)
	}
	pr := newFakePolicyRegistry()
	pr.msgs <- &registrypb.WatchPolicyResponse{Policy: pol.Proto(true)}
	registrypb.RegisterPolicyServiceServer(srv, pr)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	reg.msgs <- &registrypb.WatchTemplatesResponse{Version: 1, IntentTemplates: templates}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); <-done })
	return lis.Addr().String()
}

func TestRunServesEndpointsFromThePlatformAndTheRegistry(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-22")
	platform := startPlatform(t, nt, []string{"plain"}, true)
	registry := startRegistry(t, []string{"plain"})
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Dev: true, Platform: platform, PlatformToken: agentToken, Registry: registry, PlatformAttributes: true,
		AttributePoll: time.Hour, TemplatesFile: filepath.Join(t.TempDir(), "templates.pb"), PolicyFile: filepath.Join(t.TempDir(), "policy.pb"), Listen: lis.Addr().String()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, lis, cfg, nil, quiet) }()

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := endpointpb.NewEndpointServiceClient(conn)
	req := &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{loopback(1)},
		Request: pathReq("r", toAddress(loopback(18)), "plain"),
	}
	// The agent answers UNAVAILABLE until it holds a topology and a template set.
	var resp *endpointpb.RequestPathResponse
	waitFor(t, func() bool {
		resp, err = client.RequestPath(withToken(ctx, hostToken), req)
		return status.Code(err) != codes.Unavailable
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.GetResponse().GetResult().GetPrimary()[0].GetSrv6().GetOuterDestination(); got != "fc00:0:18::" {
		t.Errorf("outer destination %q, want the uN of xrd18", got)
	}
	if resp.GetResponse().GetResult().GetTopologyVersion().GetSequence() != 7 {
		t.Errorf("topology version %v", resp.GetResponse().GetResult().GetTopologyVersion())
	}
	// A credential that is not the endpoint's does not work.
	if _, err := client.RequestPath(withToken(ctx, "wrong"), req); status.Code(err) != codes.Unauthenticated {
		t.Errorf("wrong token: %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
}

func TestRunRefusesABadServicesFile(t *testing.T) {
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Dev: true, Platform: "127.0.0.1:1", PlatformToken: "x", ServicesFile: "s.yaml", AttributePoll: time.Hour}
	if err := Run(t.Context(), lis, cfg, fileOf("services:\n  x: nope\n"), quiet); err == nil {
		t.Error("Run accepted a bad services file")
	}
}

// An agent with no platform attribute registry is ready as soon as it has a
// topology and a template set: the platform stand-in serves no operator API,
// and the agent reads none.
func TestRunWithoutPlatformAttributesIsReadyWithATemplateSet(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-22")
	platform := startPlatform(t, nt, []string{"plain"}, false)
	registry := startRegistry(t, []string{"plain"})
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Dev: true, Platform: platform, PlatformToken: agentToken, Registry: registry, PlatformAttributes: false,
		AttributePoll: time.Hour, TemplatesFile: filepath.Join(t.TempDir(), "templates.pb"), PolicyFile: filepath.Join(t.TempDir(), "policy.pb"), Listen: lis.Addr().String()}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, lis, cfg, nil, quiet) }()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	client := endpointpb.NewEndpointServiceClient(conn)
	req := &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{loopback(1)},
		Request: pathReq("r", toAddress(loopback(18)), "plain"),
	}
	var resp *endpointpb.RequestPathResponse
	waitFor(t, func() bool {
		resp, err = client.RequestPath(withToken(ctx, hostToken), req)
		return status.Code(err) != codes.Unavailable
	})
	if err != nil || resp.GetResponse().GetResult() == nil {
		t.Fatalf("response %v, error %v", resp, err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
}
