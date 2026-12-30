// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/mtls/mtlstest"
	"github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// fakePolicyRegistry serves WatchPolicy from messages a test sends; a nil
// message ends the stream, and the first fail calls are refused.
type fakePolicyRegistry struct {
	registrypb.UnimplementedPolicyServiceServer
	mu    sync.Mutex
	calls int
	fail  int
	msgs  chan *registrypb.WatchPolicyResponse
}

func newFakePolicyRegistry() *fakePolicyRegistry {
	return &fakePolicyRegistry{msgs: make(chan *registrypb.WatchPolicyResponse, 16)}
}

func (f *fakePolicyRegistry) WatchPolicy(_ *registrypb.WatchPolicyRequest, s registrypb.PolicyService_WatchPolicyServer) error {
	f.mu.Lock()
	f.calls++
	failing := f.calls <= f.fail
	f.mu.Unlock()
	if failing {
		return status.Error(codes.Unavailable, "registry is down")
	}
	for {
		select {
		case m := <-f.msgs:
			if m == nil {
				return nil
			}
			if err := s.Send(m); err != nil {
				return err
			}
		case <-s.Context().Done():
			return s.Context().Err()
		}
	}
}

// policyOf builds a policy of the given version with a token principal and,
// optionally, one more that the second call adds.
func policyOf(t *testing.T, version uint64, extra ...policy.PrincipalSpec) *policy.Policy {
	t.Helper()
	f := policy.File{Version: version, Principals: []policy.PrincipalSpec{
		{ID: "host-a", TokenSHA256: policy.HashToken(hostToken), Tenant: "acme", Tier: "operator_managed",
			IntentTemplates: []string{"plain"}, DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"}},
	}}
	f.Principals = append(f.Principals, extra...)
	p, err := policy.NewPolicy(f)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func policyMsg(p *policy.Policy) *registrypb.WatchPolicyResponse {
	return &registrypb.WatchPolicyResponse{Policy: p.Proto(true)}
}

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newLog() (*slog.Logger, *logBuf) {
	b := &logBuf{}
	return slog.New(slog.NewTextHandler(b, nil)), b
}

func TestPolicySyncAppliesOnlyNewerVersions(t *testing.T) {
	log, out := newLog()
	ps := &PolicySync{Dev: true, Log: log, Path: filepath.Join(t.TempDir(), "policy.pb")}
	if ps.Current() != nil || ps.Status().Held {
		t.Fatal("a policy is held before any is received")
	}
	ps.receive(policyOf(t, 5).Proto(true))
	if ps.Current().Version() != 5 {
		t.Fatalf("version %d", ps.Current().Version())
	}
	select {
	case <-ps.Ready():
	default:
		t.Fatal("not ready with a policy")
	}
	// The same version is a no-op; a newer one replaces.
	ps.receive(policyOf(t, 5).Proto(true))
	ps.receive(policyOf(t, 6).Proto(true))
	if ps.Current().Version() != 6 {
		t.Fatalf("version %d, want 6", ps.Current().Version())
	}
	// A lower one is kept out, logged once per version, counted, and shown.
	for range 3 {
		ps.receive(policyOf(t, 4).Proto(true))
	}
	if ps.Current().Version() != 6 {
		t.Fatalf("a lower version replaced the held one: %d", ps.Current().Version())
	}
	if n := strings.Count(out.String(), "registry serves a policy older than the one held"); n != 1 {
		t.Errorf("logged %d times, want once", n)
	}
	if lower, _ := ps.Rejected(); lower != 3 {
		t.Errorf("counted %d lower versions, want 3", lower)
	}
	if d := ps.Status().Detail(); !strings.Contains(d, "registry serves policy version 4, older than held 6") {
		t.Errorf("detail %q", d)
	}
	// Another lower version is logged on its own; a newer one clears the note.
	ps.receive(policyOf(t, 3).Proto(true))
	if n := strings.Count(out.String(), "registry serves a policy older"); n != 2 {
		t.Errorf("logged %d times, want 2", n)
	}
	ps.receive(policyOf(t, 7).Proto(true))
	if d := ps.Status().Detail(); strings.Contains(d, "older") || !strings.Contains(d, "version 7") {
		t.Errorf("detail %q", d)
	}
}

func TestPolicySyncDropsTokensOutsideDevMode(t *testing.T) {
	for _, dev := range []bool{true, false} {
		ps := &PolicySync{Dev: dev, Log: quiet}
		ps.receive(policyOf(t, 1).Proto(true)) // a registry that sent the hashes
		_, ok := ps.Current().Authenticate(hostToken)
		if ok != dev {
			t.Errorf("dev=%v: token resolves = %v", dev, ok)
		}
	}
}

func TestPolicySyncKeepsTheHeldPolicyWhenOneDoesNotValidate(t *testing.T) {
	log, out := newLog()
	ps := &PolicySync{Dev: true, Log: log}
	ps.receive(policyOf(t, 1).Proto(true))
	bad := policyOf(t, 2).Proto(true)
	bad.Principals = append(bad.Principals, bad.Principals[0]) // a duplicate ID
	ps.receive(bad)
	if ps.Current().Version() != 1 {
		t.Errorf("version %d", ps.Current().Version())
	}
	if _, invalid := ps.Rejected(); invalid != 1 {
		t.Errorf("counted %d invalid", invalid)
	}
	if strings.Contains(out.String(), hostToken) || strings.Contains(out.String(), policy.HashToken(hostToken)) {
		t.Error("the log holds a credential")
	}
}

func TestPolicyDiskCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "policy.pb")
	ps := &PolicySync{Dev: true, Path: path, Log: quiet}
	ps.receive(policyOf(t, 9).Proto(true))
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", fi.Mode().Perm())
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".policy-*")); len(m) != 0 {
		t.Errorf("temporary files left: %v", m)
	}

	t.Run("a restart with the copy and no registry is ready", func(t *testing.T) {
		re := &PolicySync{Dev: true, Path: path, Log: quiet}
		re.LoadSaved()
		select {
		case <-re.Ready():
		default:
			t.Fatal("not ready from the disk copy")
		}
		if re.Current().Version() != 9 {
			t.Errorf("version %d", re.Current().Version())
		}
		if _, ok := re.Current().Authenticate(hostToken); !ok {
			t.Error("the dev-mode copy lost its token")
		}
	})
	t.Run("no copy and no registry is not ready", func(t *testing.T) {
		re := &PolicySync{Dev: true, Path: filepath.Join(t.TempDir(), "none.pb"), Log: quiet}
		re.LoadSaved()
		select {
		case <-re.Ready():
			t.Fatal("ready with no policy")
		default:
		}
		if re.Current() != nil || re.Status().Detail() != "no policy held" {
			t.Errorf("held %v, detail %q", re.Current(), re.Status().Detail())
		}
	})
	t.Run("a copy with wider permissions is ignored", func(t *testing.T) {
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		log, out := newLog()
		re := &PolicySync{Dev: true, Path: path, Log: log}
		re.LoadSaved()
		if re.Current() != nil {
			t.Fatal("a world-readable copy was used")
		}
		if !strings.Contains(out.String(), "wider than 0600") {
			t.Errorf("log %q", out.String())
		}
	})
	t.Run("a copy that does not parse is ignored", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad.pb")
		if err := os.WriteFile(bad, []byte("not a policy"), 0o600); err != nil {
			t.Fatal(err)
		}
		re := &PolicySync{Dev: true, Path: bad, Log: quiet}
		re.LoadSaved()
		if re.Current() != nil {
			t.Fatal("garbage was used")
		}
	})
	t.Run("outside dev mode a copy's tokens are dropped, and none are written", func(t *testing.T) {
		p2 := filepath.Join(t.TempDir(), "p.pb")
		ps := &PolicySync{Dev: false, Path: p2, Log: quiet}
		ps.receive(policyOf(t, 1).Proto(true))
		b, err := os.ReadFile(p2)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(policy.HashToken(hostToken))) {
			t.Error("the disk copy holds a token hash")
		}
	})
}

func TestPolicySyncWatchesAndReconnects(t *testing.T) {
	reg := newFakePolicyRegistry()
	reg.fail = 2
	conn := serve(t, func(srv *grpc.Server) { registrypb.RegisterPolicyServiceServer(srv, reg) })
	ctx, cancel := context.WithCancel(t.Context())
	var sleeps []time.Duration
	ps := &PolicySync{Client: registrypb.NewPolicyServiceClient(conn), Dev: true, Log: quiet,
		Sleep: func(ctx context.Context, d time.Duration) error { sleeps = append(sleeps, d); return ctx.Err() }}
	done := make(chan error, 1)
	go func() { done <- ps.Run(ctx) }()
	reg.msgs <- policyMsg(policyOf(t, 1))
	<-ps.Ready()
	reg.msgs <- policyMsg(policyOf(t, 2))
	waitFor(t, func() bool { return ps.Status().Version == 2 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
	if len(sleeps) < 2 || sleeps[0] != time.Second || sleeps[1] != 2*time.Second {
		t.Errorf("backoff %v, want 1s then 2s", sleeps)
	}
}

// The agent decides from its copy, so a registry that is gone changes nothing.
func TestAgentDecidesWithTheRegistryStopped(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.pb")
	seed := &PolicySync{Dev: true, Path: path, Log: quiet}
	seed.receive(policyOf(t, 4).Proto(true))

	// A restarted agent: the registry client points nowhere.
	ps := &PolicySync{Dev: true, Path: path, Log: quiet}
	ps.LoadSaved()
	svc, err := New(Options{Graph: graph.New(), Policy: ps, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	svc.MarkReady()
	auth := NewAuthenticator(ps, true, quiet)
	conn := serve(t, func(srv *grpc.Server) { endpointpb.RegisterEndpointServiceServer(srv, svc) },
		grpc.UnaryInterceptor(auth.Unary), grpc.StreamInterceptor(auth.Stream))
	cl := endpointpb.NewEndpointServiceClient(conn)
	if _, err := cl.RenewLeases(withToken(t.Context(), hostToken), &endpointpb.RenewLeasesRequest{}); err != nil {
		t.Fatalf("authenticated call with the registry stopped: %v", err)
	}
	// A new session starts during the outage.
	st, err := cl.Session(withToken(t.Context(), hostToken))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}}); err != nil {
		t.Fatal(err)
	}
	r, err := st.Recv()
	if err != nil || r.GetWelcome() == nil {
		t.Fatalf("no welcome: %v, %v", r, err)
	}
}

func TestAuthenticatorCredentials(t *testing.T) {
	pki := mtlstest.New(t)
	srvFiles := pki.Server("agent", "localhost")
	holder := &policyHolder{}
	holder.set(policyOf(t, 1,
		policy.PrincipalSpec{ID: "cert-host", Tenant: "acme", Tier: "operator_managed", IntentTemplates: []string{"plain"},
			DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"},
			Certificates: []policy.CertificateSpec{{SANURI: "spiffe://ddte.dev/endpoint/cert-host"}}},
		policy.PrincipalSpec{ID: "an-agent", Tenant: "ops", Tier: "operator_managed", Agent: true,
			Certificates: []policy.CertificateSpec{{SANURI: "spiffe://ddte.dev/te-agent/an-agent"}}},
	))
	svc, err := New(Options{Graph: graph.New(), Policy: holder, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	svc.MarkReady()

	serveTLS := func(dev bool) string {
		tc, err := mtls.Server(mtls.Files{Cert: srvFiles.Cert, Key: srvFiles.Key, CA: pki.CAFile})
		if err != nil {
			t.Fatal(err)
		}
		a := NewAuthenticator(holder, dev, quiet)
		srv := grpc.NewServer(grpc.Creds(credentials.NewTLS(tc)), grpc.UnaryInterceptor(a.Unary), grpc.StreamInterceptor(a.Stream))
		endpointpb.RegisterEndpointServiceServer(srv, svc)
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { defer close(done); _ = srv.Serve(lis) }()
		t.Cleanup(func() { srv.Stop(); <-done })
		return lis.Addr().String()
	}
	call := func(addr string, f mtls.Files, token string) codes.Code {
		var tc *tls.Config
		if f.Cert == "" {
			pem, err := os.ReadFile(pki.CAFile)
			if err != nil {
				t.Fatal(err)
			}
			roots := x509.NewCertPool()
			roots.AppendCertsFromPEM(pem)
			tc = &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: roots}
		} else {
			var err error
			if tc, err = mtls.Client(mtls.Files{Cert: f.Cert, Key: f.Key, CA: pki.CAFile}); err != nil {
				t.Fatal(err)
			}
		}
		tc.ServerName = "localhost"
		conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		if token != "" {
			ctx = withToken(ctx, token)
		}
		_, err = endpointpb.NewEndpointServiceClient(conn).RenewLeases(ctx, &endpointpb.RenewLeasesRequest{})
		return status.Code(err)
	}
	for _, dev := range []bool{false, true} {
		addr := serveTLS(dev)
		// A client with no certificate does not get past the handshake.
		if got := call(addr, mtls.Files{}, hostToken); got == codes.OK {
			t.Errorf("dev=%v: a client with no certificate was served", dev)
		}
		good := pki.Client("cert-host", "spiffe://ddte.dev/endpoint/cert-host")
		if got := call(addr, good, ""); got != codes.OK {
			t.Errorf("dev=%v: a certificate that maps to a principal: %v", dev, got)
		}
		stranger := pki.Client("stranger", "spiffe://ddte.dev/endpoint/stranger")
		if got := call(addr, stranger, ""); got != codes.Unauthenticated {
			t.Errorf("dev=%v: a certificate that maps to no principal: %v", dev, got)
		}
		agent := pki.Client("an-agent", "spiffe://ddte.dev/te-agent/an-agent")
		if got := call(addr, agent, ""); got != codes.PermissionDenied {
			t.Errorf("dev=%v: an agent-role principal on the Endpoint API: %v", dev, got)
		}
		// A bearer token is not a credential on a TLS connection, even in dev mode.
		if got := call(addr, stranger, hostToken); got != codes.Unauthenticated {
			t.Errorf("dev=%v: a token over TLS: %v", dev, got)
		}
	}
}

func TestAuthenticatorTokensOutsideDevMode(t *testing.T) {
	holder := &policyHolder{}
	holder.set(policyOf(t, 1))
	for _, dev := range []bool{true, false} {
		svc, err := New(Options{Graph: graph.New(), Policy: holder, Log: quiet})
		if err != nil {
			t.Fatal(err)
		}
		svc.MarkReady()
		a := NewAuthenticator(holder, dev, quiet)
		conn := serve(t, func(srv *grpc.Server) { endpointpb.RegisterEndpointServiceServer(srv, svc) },
			grpc.UnaryInterceptor(a.Unary), grpc.StreamInterceptor(a.Stream))
		_, err = endpointpb.NewEndpointServiceClient(conn).RenewLeases(withToken(t.Context(), hostToken), &endpointpb.RenewLeasesRequest{})
		want := codes.OK
		if !dev {
			want = codes.Unauthenticated
		}
		if got := status.Code(err); got != want {
			t.Errorf("dev=%v: %v, want %v", dev, got, want)
		}
	}
}

// A policy change decides each principal's next request, lease renewals
// included, and withdraws nothing it already issued.
func TestPolicyChangeTakesEffectOnTheNextRequest(t *testing.T) {
	e := newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: []*registrypb.IntentTemplate{{Name: "plain"}}})
	cl := e.open(t, hostToken, hello(1))
	res := cl.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()
	lease := res.GetLease().GetLeaseId()
	renew := func() *endpointpb.RenewResult {
		r, err := e.client.RenewLeases(withToken(t.Context(), hostToken), &endpointpb.RenewLeasesRequest{
			Renewals: []*endpointpb.LeaseRenewal{{LeaseId: lease}}})
		if err != nil {
			t.Fatal(err)
		}
		return r.GetResult()
	}
	if r := renew(); len(r.GetRenewed()) != 1 {
		t.Fatalf("renewal before the change: %v", r)
	}

	// The new policy no longer lets host-a use the template.
	f := policyFor([]string{"other-only"})
	changed, err := policy.NewPolicy(policy.File{Version: 4, Principals: f.Principals})
	if err != nil {
		t.Fatal(err)
	}
	e.pol.set(changed)
	if r := renew(); len(r.GetRenewed()) != 0 || len(r.GetExpiredLeaseIds()) != 1 {
		t.Errorf("renewal after the change: %v", r)
	}
	// The next request is decided by it, too.
	resp, err := e.client.RequestPath(withToken(t.Context(), hostToken), &endpointpb.RequestPathRequest{
		Capabilities: bothModes, SourceAddresses: []string{loopback(1)}, Request: pathReq("b", toAddress(loopback(18)), "plain")})
	if got := resp.GetResponse().GetError().GetReason(); err != nil || got != commonpb.Reason_REASON_OUT_OF_POLICY {
		t.Errorf("request after the change: %v, %v", resp, err)
	}
	// The held path was not withdrawn: the lease is still there, and the
	// original policy renews it again.
	if l, ok := e.svc.leases.get("host-a", lease); !ok || l.LeaseID != lease {
		t.Error("the lease was withdrawn by the policy change")
	}
	e.pol.set(e.policy)
	if r := renew(); len(r.GetRenewed()) != 1 {
		t.Errorf("renewal after the policy returned: %v", r)
	}
}
