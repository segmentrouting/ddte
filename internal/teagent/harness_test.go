// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/identity"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// Dummy tokens for tests only; the policy holds their hashes.
const (
	hostToken   = "dummy-host-token"
	otherToken  = "dummy-other-token"
	narrowToken = "dummy-narrow-token"
	tier3Token  = "dummy-tier3-token"
)

// fakeClock is the agent's clock in tests: it moves only when told to.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock { return &fakeClock{t: time.Unix(1_800_000_000, 0)} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// flaky wraps an identity client and fails on demand.
type flaky struct {
	identitypb.IdentityServiceClient
	mu    sync.Mutex
	down  bool
	empty bool
}

func (f *flaky) setDown(d bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = d
}

func (f *flaky) setEmpty(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.empty = v
}

func (f *flaky) isEmpty() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.empty
}

func (f *flaky) isDown() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.down
}

func (f *flaky) Authenticate(ctx context.Context, in *identitypb.AuthenticateRequest, o ...grpc.CallOption) (*identitypb.AuthenticateResponse, error) {
	if f.isDown() {
		return nil, fmt.Errorf("identity is down")
	}
	if f.isEmpty() {
		return &identitypb.AuthenticateResponse{Principal: &commonpb.Principal{}}, nil
	}
	return f.IdentityServiceClient.Authenticate(ctx, in, o...)
}

func (f *flaky) Authorize(ctx context.Context, in *identitypb.AuthorizeRequest, o ...grpc.CallOption) (*identitypb.AuthorizeResponse, error) {
	if f.isDown() {
		return nil, fmt.Errorf("identity is down")
	}
	return f.IdentityServiceClient.Authorize(ctx, in, o...)
}

// env is an agent over a dataset, an identity service and a client, all
// talking over real gRPC connections in memory.
type env struct {
	t      *testing.T
	net    *datasettest.Net
	svc    *Service
	clock  *fakeClock
	client endpointpb.EndpointServiceClient
	id     *flaky
	nextID int

	cfg             Config
	defs            []*operatorpb.AttributeDefinition
	intentTemplates []*registrypb.IntentTemplate
	services        map[string]netip.Prefix
}

type setup struct {
	dataset         string
	cfg             Config
	intentTemplates []*registrypb.IntentTemplate
	// services is the static service map.
	services map[string]string
}

func policyFor(intentTemplates []string) identity.PolicyFile {
	return identity.PolicyFile{Version: 3, Principals: []identity.PrincipalSpec{
		{
			ID: "host-a", TokenSHA256: identity.HashToken(hostToken), Tenant: "acme", Tier: "operator_managed",
			SecurityGroups: []string{"web"}, IntentTemplates: intentTemplates,
			DestPrefix: []string{"fc00::/16", "10.0.0.0/8", "2001:db8::/32"}, SrcPrefix: []string{"fc00::/16", "10.0.0.0/8"},
		},
		{
			ID: "host-b", TokenSHA256: identity.HashToken(otherToken), Tenant: "globex", Tier: "tenant_managed",
			IntentTemplates: intentTemplates, DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"},
		},
		{
			// May only reach xrd04's loopback, and only under one intent template.
			ID: "narrow", TokenSHA256: identity.HashToken(narrowToken), Tenant: "acme", Tier: "operator_managed",
			IntentTemplates: []string{"narrow-only"}, DestPrefix: []string{"fc00:0:4::/48"}, SrcPrefix: []string{"fc00::/16"},
		},
		{
			ID: "phone", TokenSHA256: identity.HashToken(tier3Token), Tenant: "acme", Tier: "untrusted",
			IntentTemplates: intentTemplates, DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"},
		},
	}}
}

func serve(t *testing.T, register func(*grpc.Server), opts ...grpc.ServerOption) *grpc.ClientConn {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	srv := grpc.NewServer(opts...)
	register(srv)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(lis)
	}()
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		srv.Stop()
		<-done
	})
	return conn
}

// newEnv starts an agent over the dataset. Every scenario of the dataset is
// registered as an intent template named by its ID, and policy allows them.
func newEnv(t *testing.T, s setup) *env {
	t.Helper()
	nt := datasettest.Load(t, s.dataset)
	defs := nt.LoadScenarioAttributes(t)
	var names []string
	intentTemplates := append([]*registrypb.IntentTemplate(nil), s.intentTemplates...)
	for _, sc := range nt.Scenarios(t) {
		intentTemplates = append(intentTemplates, sc.IntentTemplate(nt))
	}
	for _, p := range intentTemplates {
		names = append(names, p.GetName())
	}
	// Policy may allow an intent template the registry lacks, as when an intent template is
	// deleted after policy was written.
	names = append(names, "ghost")
	pol, err := identity.NewPolicy(policyFor(names))
	if err != nil {
		t.Fatal(err)
	}
	idConn := serve(t, func(srv *grpc.Server) {
		identitypb.RegisterIdentityServiceServer(srv, identity.NewService(pol, quiet))
	})
	fid := &flaky{IdentityServiceClient: identitypb.NewIdentityServiceClient(idConn)}

	e := &env{t: t, net: nt, clock: newClock(), id: fid, cfg: s.cfg, defs: defs, intentTemplates: intentTemplates, services: map[string]netip.Prefix{}}
	for name, p := range s.services {
		e.services[name] = netip.MustParsePrefix(p)
	}
	e.boot()
	return e
}

// boot starts an agent over the env's graph, registry and identity service. It
// can be called again to restart the agent: the new one has no leases and no
// sessions, as after a crash.
func (e *env) boot() {
	t := e.t
	t.Helper()
	cfg := e.cfg
	cfg.Now = e.clock.Now
	svc, err := New(Options{Graph: e.net.Graph, Services: e.services, Identity: e.id, Config: cfg, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	svc.newID = func(prefix string) string {
		e.nextID++
		return fmt.Sprintf("%s%d", prefix, e.nextID)
	}
	if err := svc.SetRegistry(e.defs, e.intentTemplates); err != nil {
		t.Fatal(err)
	}
	svc.MarkReady()
	auth := NewAuthenticator(e.id, quiet)
	conn := serve(t, func(srv *grpc.Server) { endpointpb.RegisterEndpointServiceServer(srv, svc) },
		grpc.UnaryInterceptor(auth.Unary), grpc.StreamInterceptor(auth.Stream))
	e.svc, e.client = svc, endpointpb.NewEndpointServiceClient(conn)
}

func withToken(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

// loopback is a router's IPv6 loopback, which the dataset advertises.
func loopback(router int) string { return fmt.Sprintf("fc00:0:%d::1", router) }

type contextT = context.Context

func contextWithTimeoutOf(t *testing.T, d time.Duration) (context.Context, func()) {
	t.Helper()
	return context.WithTimeout(t.Context(), d)
}

// advertise returns a prefix and its advertisements by each router key.
func advertise(cidr, name string, routers ...string) []*topologypb.Element {
	p := netip.MustParsePrefix(cidr)
	els := []*topologypb.Element{{Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{
		Key: name, Prefix: p.Addr().String(), Length: uint32(p.Bits()), PrefixClass: topologypb.PrefixClass_PREFIX_CLASS_OTHER}}}}
	for _, r := range routers {
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: &topologypb.PrefixAdvertisement{
			Key: name + "@" + r, AdvertiserKey: r, PrefixKey: name, Source: &topologypb.PrefixAdvertisement_Igp{Igp: &topologypb.IgpPrefixAttributes{}}}}})
	}
	return els
}
