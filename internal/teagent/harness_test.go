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
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/policy"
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

// policyHolder is the agent's policy source in tests. Holding none is the
// case a restarted agent with no copy and no registry is in: every decision
// then fails closed.
type policyHolder struct{ p atomic.Pointer[policy.Policy] }

func (h *policyHolder) Current() *policy.Policy { return h.p.Load() }
func (h *policyHolder) set(p *policy.Policy)    { h.p.Store(p) }

// env is an agent over a dataset, an identity service and a client, all
// talking over real gRPC connections in memory.
type env struct {
	t      *testing.T
	net    *datasettest.Net
	svc    *Service
	clock  *fakeClock
	client endpointpb.EndpointServiceClient
	pol    *policyHolder
	policy *policy.Policy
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

func policyFor(intentTemplates []string) policy.File {
	return policy.File{Version: 3, Principals: []policy.PrincipalSpec{
		{
			ID: "host-a", TokenSHA256: policy.HashToken(hostToken), Tenant: "acme", Tier: "operator_managed",
			SecurityGroups: []string{"web"}, IntentTemplates: intentTemplates,
			DestPrefix: []string{"fc00::/16", "10.0.0.0/8", "2001:db8::/32"}, SrcPrefix: []string{"fc00::/16", "10.0.0.0/8"},
		},
		{
			ID: "host-b", TokenSHA256: policy.HashToken(otherToken), Tenant: "globex", Tier: "tenant_managed",
			IntentTemplates: intentTemplates, DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"},
		},
		{
			// May only reach xrd04's loopback, and only under one intent template.
			ID: "narrow", TokenSHA256: policy.HashToken(narrowToken), Tenant: "acme", Tier: "operator_managed",
			IntentTemplates: []string{"narrow-only"}, DestPrefix: []string{"fc00:0:4::/48"}, SrcPrefix: []string{"fc00::/16"},
		},
		{
			ID: "phone", TokenSHA256: policy.HashToken(tier3Token), Tenant: "acme", Tier: "untrusted",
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
	pol, err := policy.NewPolicy(policyFor(names))
	if err != nil {
		t.Fatal(err)
	}
	holder := &policyHolder{}
	holder.set(pol)

	e := &env{t: t, net: nt, clock: newClock(), pol: holder, policy: pol, cfg: s.cfg, defs: defs, intentTemplates: intentTemplates, services: map[string]netip.Prefix{}}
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
	svc, err := New(Options{Graph: e.net.Graph, Services: e.services, Policy: e.pol, Config: cfg, Log: quiet})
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
	auth := NewAuthenticator(e.pol, true, quiet)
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
