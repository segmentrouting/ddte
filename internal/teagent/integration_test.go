// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package teagent

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"gopkg.in/yaml.v3"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/internal/platform"
	ddteregistry "github.com/segmentrouting/ddte/internal/registry"
	"github.com/segmentrouting/ddte/internal/replay"
	"github.com/segmentrouting/ddte/internal/topology/service"
)

// These tests need a Postgres and a NATS server with JetStream, given as
// DDTE_TEST_POSTGRES_DSN and DDTE_TEST_NATS_URL. CI runs them against
// throwaway containers.
const (
	pgEnv       = "DDTE_TEST_POSTGRES_DSN"
	natsEnv     = "DDTE_TEST_NATS_URL"
	opsToken    = "dummy-ops-token"
	integration = "srv6-labs-22"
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

func opsCtx(ctx context.Context) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+opsToken)
}

func startGo(t *testing.T, what string, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("%s returned %v, want context.Canceled", what, err)
		}
	})
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return lis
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

func dropSchema(t *testing.T, schema string) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), os.Getenv(pgEnv))
	if err != nil {
		t.Errorf("connect to drop schema %s: %v", schema, err)
		return
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
		t.Errorf("drop schema %s: %v", schema, err)
	}
}

// eventually polls cond until it holds or the guard deadline passes. The
// platform ingests asynchronously, so an end-to-end test has to wait for it.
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
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s: %s", what, last)
}

// linkLines returns the ls_link messages of the dataset that carry a link
// between two routers, found by the link addresses the model holds for them.
func linkLines(t *testing.T, nt *datasettest.Net, a, b string) [][]byte {
	t.Helper()
	ka, kb := nt.NodeKey[a], nt.NodeKey[b]
	addrs := map[string]bool{}
	for _, el := range nt.Elements {
		if l := el.GetLink(); l != nil && ((l.LocalNodeKey == ka && l.RemoteNodeKey == kb) || (l.LocalNodeKey == kb && l.RemoteNodeKey == ka)) {
			addrs[l.LocalIp+"|"+l.RemoteIp] = true
		}
	}
	var lines [][]byte
	err := dataset.EachMessage(filepath.Join(nt.Dir, "gobmp", dataset.FileName("ls_link")), func(line []byte) error {
		var m struct {
			Local  string `json:"local_link_ip"`
			Remote string `json:"remote_link_ip"`
		}
		if err := json.Unmarshal(line, &m); err != nil {
			return err
		}
		if addrs[m.Local+"|"+m.Remote] {
			lines = append(lines, append([]byte(nil), line...))
		}
		return nil
	})
	if err != nil || len(lines) == 0 {
		t.Fatalf("no ls_link messages for %s-%s (%v)", a, b, err)
	}
	return lines
}

// TestAgentAgainstThePlatform runs the whole chain: the replay collector
// publishes the BGP-LS dataset to NATS, the platform ingests it into Postgres,
// the TE agent follows the platform's topology feed and registry, and
// every TE scenario is answered through the Endpoint API. Then a link is
// withdrawn through the collector and only the session that depends on it is
// told.
func TestAgentAgainstThePlatform(t *testing.T) {
	for _, set := range []string{integration, "srv6-labs-7-node-parallel"} {
		t.Run(set, func(t *testing.T) { agentAgainstThePlatform(t, set) })
	}
}

func agentAgainstThePlatform(t *testing.T, set string) {
	for _, env := range []string{pgEnv, natsEnv} {
		if os.Getenv(env) == "" {
			t.Fatalf("set %s to run the agent integration test", env)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	resetBus(t)

	nt := datasettest.Load(t, set)
	defs := nt.LoadScenarioAttributes(t)
	scenarios := nt.Scenarios(t)
	var intentTemplates []*registrypb.IntentTemplate
	names := []string{}
	for _, sc := range scenarios {
		p := sc.IntentTemplate(nt)
		p.Name = pname(sc)
		intentTemplates = append(intentTemplates, p)
		names = append(names, p.Name)
	}

	policy := identity.PolicyFile{Version: 3, Principals: []identity.PrincipalSpec{
		{ID: "ops", Tenant: "platform", Tier: "operator_managed", Operator: true, TokenSHA256: identity.HashToken(opsToken)},
		{ID: "te-agent", Tenant: "platform", Tier: "operator_managed", Agent: true, TokenSHA256: identity.HashToken(agentToken)},
		{
			ID: "host-a", Tenant: "acme", Tier: "operator_managed", TokenSHA256: identity.HashToken(hostToken), IntentTemplates: names,
			DestPrefix: []string{"fc00::/16"}, SrcPrefix: []string{"fc00::/16"},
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
	schema := fmt.Sprintf("t_teagent_%d_%d", os.Getpid(), len(set))
	t.Cleanup(func() { dropSchema(t, schema) })

	// The collector side: publish the dataset the way GoBMP would.
	pub, err := replay.DialNATS(ctx, replay.NATSOptions{URL: os.Getenv(natsEnv), Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()
	if err := replay.New(pub, replay.SystemClock{}, replay.Options{Dir: filepath.Join(nt.Dir, "gobmp"), Loops: 1}).Run(ctx); err != nil {
		t.Fatal(err)
	}

	// The platform.
	platLis := listen(t)
	pcfg := platform.Config{Dev: true, PolicyFile: policyPath, PostgresDSN: os.Getenv(pgEnv), PostgresSchema: schema,
		NATSURL: os.Getenv(natsEnv), NATSStream: replay.StreamName, ChangeLogRetention: 24 * time.Hour}
	startGo(t, "the platform", func(ctx context.Context) error {
		return platform.Serve(ctx, platLis, pcfg, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	pconn, err := grpc.NewClient(platLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pconn.Close() }()

	// The operator's side: the scenario attribute, its values and the intent templates.
	attrs := operatorpb.NewAttributeServiceClient(pconn)
	eventually(t, "the platform to hold the whole dataset", func() (bool, string) {
		_, err := attrs.RegisterAttribute(opsCtx(ctx), &operatorpb.RegisterAttributeRequest{Definition: defs[0]})
		if err != nil && !strings.Contains(err.Error(), "already") {
			return false, err.Error()
		}
		var assigns []*operatorpb.AttributeAssignment
		for _, el := range nt.Elements {
			if l := el.GetLink(); l != nil && l.Attributes["country_codes"] != nil {
				assigns = append(assigns, &operatorpb.AttributeAssignment{ElementKey: l.Key, Attribute: "country_codes", Value: l.Attributes["country_codes"]})
			}
		}
		resp, err := attrs.SetAttributeValues(opsCtx(ctx), &operatorpb.SetAttributeValuesRequest{Assignments: assigns})
		if err != nil {
			return false, err.Error()
		}
		return resp.Pending == 0, fmt.Sprintf("%d applied, %d pending", resp.Applied, resp.Pending)
	})
	// The registry, which holds the intent templates. It checks the operator
	// attribute names in them against the platform, so it starts after the
	// attributes are registered.
	regLis := listen(t)
	rcfg := ddteregistry.Config{Dev: true, PostgresDSN: os.Getenv(pgEnv), PostgresSchema: schema + "_registry",
		Platform: platLis.Addr().String(), PlatformToken: opsToken, PolicyFile: policyPath, PolicyPoll: time.Minute,
		SweepInterval: time.Minute, EventRetention: time.Hour, CapacityHoldDown: 5 * time.Minute, DesignationLease: 30 * time.Second}
	startGo(t, "the registry", func(ctx context.Context) error {
		return ddteregistry.Serve(ctx, regLis, rcfg, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	rconn, err := grpc.NewClient(regLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rconn.Close() }()
	cps := registrypb.NewIntentTemplateServiceClient(rconn)
	eventually(t, "the registry to take the intent templates", func() (bool, string) {
		for _, p := range intentTemplates {
			_, err := cps.CreateIntentTemplate(opsCtx(ctx), &registrypb.CreateIntentTemplateRequest{IntentTemplate: p})
			if err != nil && !strings.Contains(err.Error(), "already") {
				return false, err.Error()
			}
		}
		return true, ""
	})

	// The agent.
	agentLis := listen(t)
	cfg, err := ParseConfig([]string{"--dev", "--platform", platLis.Addr().String(), "--registry", regLis.Addr().String(), "--templates-file", filepath.Join(t.TempDir(), "templates.pb"), "--policy-file", filepath.Join(t.TempDir(), "policy.pb"), "--attribute-poll", "200ms"},
		func(k string) string {
			switch k {
			case TokenEnv:
				return opsToken
			case RegistryTokenEnv:
				return agentToken
			}
			return ""
		}, os.ReadFile, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	startGo(t, "the agent", func(ctx context.Context) error {
		return Run(ctx, agentLis, cfg, os.ReadFile, slog.New(slog.NewTextHandler(&syncLog{}, nil)))
	})
	aconn, err := grpc.NewClient(agentLis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = aconn.Close() }()
	e := &env{t: t, net: nt, client: endpointpb.NewEndpointServiceClient(aconn)}

	var wants []scenarioWant
	datasettest.ReadScenarioField(t, filepath.Join(nt.Dir, "scenarios", "expected_carriers.json"), "requests", &wants)
	byID := map[string]scenarioWant{}
	for _, w := range wants {
		byID[w.ID] = w
	}
	ask := func(sc datasettest.Scenario) *endpointpb.PathResponse {
		req := pathReq(sc.ID, toAddress(loopback(routerNumber(t, sc.Dest))), pname(sc))
		if sc.Exactness() == 1 {
			bw := uint64(1_000_000)
			req.BandwidthBps = &bw
		}
		resp, err := e.client.RequestPath(withToken(ctx, hostToken), &endpointpb.RequestPathRequest{
			Capabilities: sc.Capabilities(), SourceAddresses: []string{loopback(routerNumber(t, sc.Source))}, Request: req,
		})
		if err != nil {
			return nil
		}
		return resp.GetResponse()
	}

	// Wait for the platform to hold the whole dataset, then for the agent to
	// have caught up with it: a path computed at or after the platform's
	// sequence has seen every element.
	var want uint64
	eventually(t, "the platform to hold the whole dataset", func() (bool, string) {
		seq, nodes, links, prefixes, err := platformCounts(ctx, pconn)
		if err != nil {
			return false, err.Error()
		}
		want = seq
		wn, wl, wp := elementCounts(nt.Elements)
		return nodes == wn && links == wl && prefixes == wp, fmt.Sprintf("have %d/%d/%d nodes, links, prefixes; want %d/%d/%d", nodes, links, prefixes, wn, wl, wp)
	})
	probe := scenarios[0]
	eventually(t, "the agent to catch up with the platform", func() (bool, string) {
		r := ask(probe).GetResult()
		return r != nil && r.GetTopologyVersion().GetSequence() >= want, fmt.Sprintf("the agent is behind (want %d): %v", want, ask(probe))
	})
	for _, sc := range scenarios {
		t.Run("scenario/"+sc.ID, func(t *testing.T) {
			resp := ask(sc)
			if resp == nil {
				t.Fatal("the request failed")
			}
			checkPath(t, resp, byID[sc.ID])
		})
	}

	if set != integration {
		return
	}
	t.Run("a withdrawn link is pushed to the affected session only", func(t *testing.T) {
		var g10 datasettest.Scenario
		for _, sc := range scenarios {
			if sc.ID == "g10-uA-hop-off-shortest-path" {
				g10 = sc
			}
		}
		stream := func(sc datasettest.Scenario) endpointpb.EndpointService_SessionClient {
			s, err := e.client.Session(withToken(ctx, hostToken))
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: &endpointpb.Hello{
				Capabilities: bothModes, SourceAddresses: []string{loopback(routerNumber(t, sc.Source))}}}}); err != nil {
				t.Fatal(err)
			}
			if r, err := s.Recv(); err != nil || r.GetWelcome() == nil {
				t.Fatalf("welcome: %v, %v", r, err)
			}
			return s
		}
		path := func(s endpointpb.EndpointService_SessionClient, sc datasettest.Scenario, to int) *commonpb.PathResult {
			req := pathReq("p", toAddress(loopback(to)), pname(sc))
			if err := s.Send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_PathRequest{PathRequest: req}}); err != nil {
				t.Fatal(err)
			}
			r, err := s.Recv()
			if err != nil || r.GetPathResponse().GetResult() == nil {
				t.Fatalf("path: %v, %v", r, err)
			}
			return r.GetPathResponse().GetResult()
		}
		// A depends on the xrd03-xrd04 link; B takes the default IGP path
		// between other routers.
		g10.Source = "xrd03"
		sa := stream(g10)
		ra := path(sa, g10, 4)
		plain := scenarios[0] // g01, the default IGP path
		sb := stream(plain)
		path(sb, plain, routerNumber(t, plain.Dest))

		updates := make(chan *endpointpb.PathUpdate, 4)
		go func() {
			for {
				r, err := sa.Recv()
				if err != nil {
					close(updates)
					return
				}
				if u := r.GetPathUpdate(); u != nil {
					updates <- u
				}
			}
		}()
		bUpdates := make(chan *endpointpb.PathUpdate, 4)
		go func() {
			for {
				r, err := sb.Recv()
				if err != nil {
					close(bUpdates)
					return
				}
				if u := r.GetPathUpdate(); u != nil {
					bUpdates <- u
				}
			}
		}()

		// The collector withdraws the link, in both directions.
		for _, line := range linkLines(t, nt, "xrd03", "xrd04") {
			del, err := dataset.SetStringField(line, "action", "del")
			if err != nil {
				t.Fatal(err)
			}
			if err := pub.Publish(ctx, dataset.Subject("ls_link"), del); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case u := <-updates:
			if u.GetPathId() != ra.GetPathId() {
				t.Errorf("update is for %s, want %s", u.GetPathId(), ra.GetPathId())
			}
			if u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE && u.GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW {
				t.Errorf("update kind %v", u.GetKind())
			}
		case <-time.After(60 * time.Second):
			t.Fatal("the affected session was never told")
		}
		select {
		case u := <-bUpdates:
			t.Errorf("the unaffected session was sent %v", u)
		default:
		}
	})
}

// pname is the scenario's intent template name as the registry accepts it: lower case.
func pname(sc datasettest.Scenario) string { return strings.ToLower(sc.ID) }

func elementCounts(els []*topologypb.Element) (nodes, links, prefixes int) {
	for _, el := range els {
		switch el.GetKind().(type) {
		case *topologypb.Element_Node:
			nodes++
		case *topologypb.Element_Link:
			links++
		case *topologypb.Element_Prefix:
			prefixes++
		}
	}
	return
}

// platformCounts reads a snapshot of the platform's topology.
func platformCounts(ctx context.Context, conn *grpc.ClientConn) (seq uint64, nodes, links, prefixes int, err error) {
	s, err := topologypb.NewTopologyServiceClient(conn).GetSnapshot(opsCtx(ctx), &topologypb.GetSnapshotRequest{})
	if err != nil {
		return 0, 0, 0, 0, err
	}
	for {
		r, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return seq, nodes, links, prefixes, nil
		}
		if err != nil {
			return 0, 0, 0, 0, err
		}
		seq = r.Sequence
		n, l, p := elementCounts(r.Elements)
		nodes, links, prefixes = nodes+n, links+l, prefixes+p
	}
}
