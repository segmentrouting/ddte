// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"gopkg.in/yaml.v3"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/mtls/mtlstest"
	"github.com/segmentrouting/ddte/internal/platform"
	basepolicy "github.com/segmentrouting/ddte/internal/policy"
	"github.com/segmentrouting/ddte/internal/registry"
	"github.com/segmentrouting/ddte/internal/replay"
	"github.com/segmentrouting/ddte/internal/teagent"
	"github.com/segmentrouting/ddte/internal/topology/service"
)

// The tests need a Postgres and a NATS server with JetStream, as the
// integration tests do. The lab test needs containerlab as well.
const (
	pgEnv   = "DDTE_TEST_POSTGRES_DSN"
	natsEnv = "DDTE_TEST_NATS_URL"

	// Dummy tokens: they exist only for the lifetime of a test run.
	opsToken    = "dummy-e2e-ops-token"
	agentToken  = "dummy-e2e-agent-token"
	hostToken   = "dummy-e2e-host-a-token"
	endpointURI = "spiffe://ddte.dev/endpoint/host-a"
)

type syncLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncLog) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func withToken(ctx context.Context, token string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

// eventually polls until cond holds or the guard deadline passes. The platform
// ingests asynchronously, so an end-to-end test has to wait for it.
func eventually(t *testing.T, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		ok, why := cond()
		if ok {
			return
		}
		last = why
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s: %s", what, last)
}

func startGo(t *testing.T, what string, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("%s returned %v, want context.Canceled", what, err)
			}
		case <-time.After(30 * time.Second):
			t.Errorf("%s did not stop within 30 s", what)
		}
	})
}

func resetBus(t *testing.T) {
	t.Helper()
	nc, err := nats.Connect(os.Getenv(natsEnv))
	if err != nil {
		t.Fatalf("connect to NATS at %s: %v", natsEnv, err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{replay.StreamName, service.ChangeStream} {
		if err := js.DeleteStream(context.Background(), name); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			t.Fatal(err)
		}
	}
}

// stack is the control plane the lab test runs against: the replay collector's
// dataset in NATS, the platform, and a TE agent.
type stack struct {
	// Agent is the address hosts reach the TE agent at.
	Agent string
	// Endpoint is host-a's client certificate, its key and the CA that verifies the
	// TE agent. The Endpoint API serves mTLS, and the certificate is the
	// identity the policy maps to host-a.
	Endpoint mtls.Files
}

// startStack runs the control plane in this process. The TE agent listens
// on agentHost so that a container can reach it; use 127.0.0.1 when no
// container needs to.
func startStack(t *testing.T, agentHost string) stack {
	t.Helper()
	for _, env := range []string{pgEnv, natsEnv} {
		if os.Getenv(env) == "" {
			t.Fatalf("set %s to run the end-to-end tests", env)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	resetBus(t)
	nt := datasettest.Load(t, "srv6-labs-5-node")

	var names []string
	intentTemplates := IntentTemplates()
	for _, p := range intentTemplates {
		names = append(names, p.GetName())
	}
	policy := identity.PolicyFile{Version: 1, Principals: []identity.PrincipalSpec{
		{ID: "ops", Tenant: "platform", Tier: "operator_managed", Operator: true, TokenSHA256: identity.HashToken(opsToken)},
		{ID: "te-agent", Tenant: "platform", Tier: "operator_managed", Agent: true, TokenSHA256: identity.HashToken(agentToken)},
		{
			ID: "host-a", Tenant: "lab", Tier: "operator_managed", TokenSHA256: identity.HashToken(hostToken), IntentTemplates: names,
			SrcPrefix: []string{HostANet}, DestPrefix: []string{HostBNet},
			Certificates: []basepolicy.CertificateSpec{{SANURI: endpointURI}},
		},
	}}
	raw, err := yaml.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policyPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("t_e2e_%d", os.Getpid())

	// The collector: publish the dataset the way GoBMP would.
	pub, err := replay.DialNATS(ctx, replay.NATSOptions{URL: os.Getenv(natsEnv), Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()
	if err := replay.New(pub, replay.SystemClock{}, replay.Options{Dir: filepath.Join(nt.Dir, "gobmp"), Loops: 1}).Run(ctx); err != nil {
		t.Fatal(err)
	}

	platLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pcfg := platform.Config{Dev: true, PolicyFile: policyPath, PostgresDSN: os.Getenv(pgEnv), PostgresSchema: schema,
		NATSURL: os.Getenv(natsEnv), NATSStream: replay.StreamName, ChangeLogRetention: 24 * time.Hour}
	startGo(t, "the platform", func(ctx context.Context) error {
		return platform.Serve(ctx, platLis, pcfg, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	pconn, err := grpc.NewClient(platLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pconn.Close() })

	// The operator's attribute and its values, through the operator API. Values
	// for links the platform has not ingested yet stay pending, so poll until
	// none do.
	attrs := operatorpb.NewAttributeServiceClient(pconn)
	assigns := CountryAssignments(nt.Elements, nt.NodeKey)
	eventually(t, "the platform to apply the country codes", func() (bool, string) {
		_, err := attrs.RegisterAttribute(withToken(ctx, opsToken), &operatorpb.RegisterAttributeRequest{Definition: CountryCodesDefinition()})
		if err != nil && !strings.Contains(err.Error(), "already") {
			return false, err.Error()
		}
		resp, err := attrs.SetAttributeValues(withToken(ctx, opsToken), &operatorpb.SetAttributeValuesRequest{Assignments: assigns})
		if err != nil {
			return false, err.Error()
		}
		return resp.Pending == 0 && int(resp.Applied) == len(assigns), fmt.Sprintf("%d applied, %d pending of %d", resp.Applied, resp.Pending, len(assigns))
	})

	// The registry, which holds the intent templates. It checks the operator
	// attribute names in them against the platform's attribute registry, so it
	// starts after the attributes are registered.
	regLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rcfg := registry.Config{Dev: true, PostgresDSN: os.Getenv(pgEnv), PostgresSchema: schema + "_registry",
		Platform: platLis.Addr().String(), PlatformToken: opsToken, PolicyFile: policyPath, PolicyPoll: time.Minute,
		SweepInterval: time.Minute, EventRetention: time.Hour, CapacityHoldDown: 5 * time.Minute, DesignationLease: 30 * time.Second}
	startGo(t, "the registry", func(ctx context.Context) error {
		return registry.Serve(ctx, regLis, rcfg, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	rconn, err := grpc.NewClient(regLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rconn.Close() })
	cps := registrypb.NewIntentTemplateServiceClient(rconn)
	eventually(t, "the registry to take the intent templates", func() (bool, string) {
		for _, p := range intentTemplates {
			_, err := cps.CreateIntentTemplate(withToken(ctx, opsToken), &registrypb.CreateIntentTemplateRequest{IntentTemplate: p})
			if err != nil && !strings.Contains(err.Error(), "already") {
				return false, err.Error()
			}
		}
		return true, ""
	})

	agentLis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort(agentHost, "0"))
	if err != nil {
		t.Fatal(err)
	}
	// The Endpoint API serves mTLS; the server certificate names the address
	// hosts dial. The registry and platform connections stay dev mode here.
	pki := mtlstest.New(t)
	var agentIP net.IP
	if host, _, err := net.SplitHostPort(agentLis.Addr().String()); err == nil {
		agentIP = net.ParseIP(host)
	}
	srv := pki.ServerAt("agent-server", agentIP)
	endpointFiles := pki.Client("host-a", endpointURI)
	cfg, err := teagent.ParseConfig([]string{"--dev", "--platform", platLis.Addr().String(), "--registry", regLis.Addr().String(),
		"--tls-cert", srv.Cert, "--tls-key", srv.Key, "--tls-client-ca", pki.CAFile,
		"--templates-file", filepath.Join(t.TempDir(), "templates.pb"), "--policy-file", filepath.Join(t.TempDir(), "policy.pb"),
		"--attribute-poll", "200ms"},
		func(k string) string {
			switch k {
			case teagent.TokenEnv:
				return opsToken
			case teagent.RegistryTokenEnv:
				return agentToken
			}
			return ""
		}, os.ReadFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	startGo(t, "the TE agent", func(ctx context.Context) error {
		return teagent.Run(ctx, agentLis, cfg, os.ReadFile, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	return stack{Agent: agentLis.Addr().String(), Endpoint: endpointFiles}
}

// ask requests the path to host-b with an intent template, as host-a would, and waits
// until the agent has the topology to answer.
func (s stack) ask(t *testing.T, intentTemplate string) *commonpb.PathResult {
	t.Helper()
	tc, err := mtls.Client(s.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(s.Agent, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	client := endpointpb.NewEndpointServiceClient(conn)
	var res *commonpb.PathResult
	eventually(t, "a path for "+intentTemplate, func() (bool, string) {
		resp, err := client.RequestPath(t.Context(), &endpointpb.RequestPathRequest{
			Capabilities:    &commonpb.Capabilities{MaxSidDepth: 8, UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA}},
			SourceAddresses: []string{HostASource},
			Request: &endpointpb.PathRequest{
				RequestId:   "e2e-" + intentTemplate,
				Destination: &commonpb.Destination{Target: &commonpb.Destination_Address{Address: HostBAddr}},
				Template:    &endpointpb.PathRequest_IntentTemplate{IntentTemplate: &commonpb.IntentTemplateRef{Name: intentTemplate}},
			},
		})
		if err != nil {
			return false, err.Error()
		}
		if res = resp.GetResponse().GetResult(); res == nil {
			return false, fmt.Sprint(resp.GetResponse())
		}
		return true, ""
	})
	return res
}

// TestTheStackAnswersWithTheExpectedCarriers needs no lab: it asks the control
// plane for host-a's three paths and checks the instruction, so a mistake in the
// dataset, the intent templates or the policy shows up before any traffic is sent.
func TestTheStackAnswersWithTheExpectedCarriers(t *testing.T) {
	s := startStack(t, "127.0.0.1")
	for intentTemplate, carrier := range map[string]string{
		IntentTemplateLowDelay: CarrierLowDelay, IntentTemplateAvoidR2: CarrierAvoidR2, IntentTemplateAvoidBelgium: CarrierAvoidBelgium,
	} {
		in := s.ask(t, intentTemplate).GetPrimary()[0].GetSrv6()
		if got := strings.Join(in.GetSegments(), ","); got != carrier {
			t.Errorf("%s: segments %s, want %s", intentTemplate, got, carrier)
		}
	}
}
