// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/internal/replay"
	"github.com/segmentrouting/ddte/internal/topology/ingest"
	"github.com/segmentrouting/ddte/internal/topology/service"
	"github.com/segmentrouting/ddte/internal/topology/sources"
)

// These tests need a Postgres and a NATS server with JetStream, given as
// DDTE_TEST_POSTGRES_DSN and DDTE_TEST_NATS_URL. CI runs them against
// throwaway containers.
const (
	pgEnv   = "DDTE_TEST_POSTGRES_DSN"
	natsEnv = "DDTE_TEST_NATS_URL"
)

const datasetName = "srv6-labs-22"

type platformRun struct {
	conn *grpc.ClientConn
	logs *syncBuf
	stop func()
}

// startTopology runs the platform against the test Postgres and NATS.
func startTopology(t *testing.T, schema, policyPath string, tune ...func(*Config)) *platformRun {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	logs := &syncBuf{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	cfg := Config{Dev: true, PolicyFile: policyPath, PostgresDSN: os.Getenv(pgEnv), PostgresSchema: schema,
		NATSURL: os.Getenv(natsEnv), NATSStream: replay.StreamName, NATSStreamMaxAge: ingest.DefaultStreamMaxAge,
		SourceHoldDown: sources.DefaultHoldDown, SourceSweepWindow: sources.DefaultSweepWindow, ChangeLogRetention: 24 * time.Hour}
	for _, f := range tune {
		f(&cfg)
	}
	go func() { done <- Serve(ctx, lis, cfg, slog.New(slog.NewTextHandler(logs, nil))) }()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	var once bool
	stop := func() {
		if once {
			return
		}
		once = true
		_ = conn.Close()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Serve returned %v, want context.Canceled", err)
		}
	}
	t.Cleanup(stop)
	return &platformRun{conn: conn, logs: logs, stop: stop}
}

// eventually polls cond until it holds or the guard deadline passes. The
// platform ingests asynchronously, so an end-to-end test has to wait for it.
func eventually(t *testing.T, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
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

func snapshot(ctx context.Context, conn *grpc.ClientConn) (uint64, []*topologypb.Element, error) {
	s, err := topologypb.NewTopologyServiceClient(conn).GetSnapshot(ctx, &topologypb.GetSnapshotRequest{})
	if err != nil {
		return 0, nil, err
	}
	var (
		seq uint64
		els []*topologypb.Element
	)
	for {
		r, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return seq, els, nil
		}
		if err != nil {
			return 0, nil, err
		}
		seq = r.Sequence
		els = append(els, r.Elements...)
	}
}

func counts(els []*topologypb.Element) (nodes, bgpNodes, links0, links2 int) {
	for _, e := range els {
		switch k := e.GetKind().(type) {
		case *topologypb.Element_Node:
			nodes++
		case *topologypb.Element_BgpNode:
			bgpNodes++
		case *topologypb.Element_Link:
			if k.Link.MtId == 2 {
				links2++
			} else {
				links0++
			}
		}
	}
	return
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

func resetStreams(t *testing.T, url string) {
	t.Helper()
	nc, err := nats.Connect(url)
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

// TestTopologyEndToEnd is the brief's WP3 acceptance run against real
// services: the replay collector publishes the dataset to NATS, the platform
// ingests it into Postgres, and a client reads it over gRPC.
func TestTopologyEndToEnd(t *testing.T) {
	for _, env := range []string{pgEnv, natsEnv} {
		if os.Getenv(env) == "" {
			t.Fatalf("set %s to run the topology integration test", env)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	resetStreams(t, os.Getenv(natsEnv))

	policy := "version: 1\nprincipals:\n" +
		"- {id: host-a, tenant: acme, tier: operator_managed, token_sha256: " + identity.HashToken(hostToken) + "}\n" +
		"- {id: ops, tenant: platform, tier: operator_managed, operator: true, token_sha256: " + identity.HashToken(opsToken) + "}\n"
	policyPath := filepath.Join(t.TempDir(), "policy.yaml")
	if err := os.WriteFile(policyPath, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("t_platform_%d", os.Getpid())
	t.Cleanup(func() { dropSchema(t, schema) })

	// The collector side: publish the dataset the way GoBMP would.
	pub, err := replay.DialNATS(ctx, replay.NATSOptions{URL: os.Getenv(natsEnv), Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pub.Close() }()
	dir := filepath.Join("..", "..", "lab", "datasets", datasetName, "gobmp")
	if err := replay.New(pub, replay.SystemClock{}, replay.Options{Dir: dir, Loops: 1}).Run(ctx); err != nil {
		t.Fatal(err)
	}
	m, err := dataset.LoadManifest(filepath.Join("..", "..", "lab", "datasets", datasetName, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	p := startTopology(t, schema, policyPath)
	topo := topologypb.NewTopologyServiceClient(p.conn)

	var seq uint64
	var els []*topologypb.Element
	eventually(t, "the store to match the manifest", func() (bool, string) {
		s, e, err := snapshot(as(opsToken), p.conn)
		if err != nil {
			return false, err.Error()
		}
		n, b, l0, l2 := counts(e)
		w := m.Model
		seq, els = s, e
		return n == w.IGPRouters && b == w.BGPNodes && l0 == w.ISISLinks.MT0 && l2 == w.ISISLinks.MT2,
			fmt.Sprintf("have %d nodes, %d BGP nodes, %d/%d links; want %d, %d, %d/%d", n, b, l0, l2, w.IGPRouters, w.BGPNodes, w.ISISLinks.MT0, w.ISISLinks.MT2)
	})

	t.Run("an endpoint token cannot read topology", func(t *testing.T) {
		_, _, err := snapshot(as(hostToken), p.conn)
		wantOutOfPolicy(t, err)
	})

	t.Run("change stream carries every sequence in order", func(t *testing.T) {
		nc, err := nats.Connect(os.Getenv(natsEnv))
		if err != nil {
			t.Fatal(err)
		}
		defer nc.Close()
		js, _ := jetstream.New(nc)
		eventually(t, "every change to reach the change stream", func() (bool, string) {
			st, err := js.Stream(ctx, service.ChangeStream)
			if err != nil {
				return false, err.Error()
			}
			info, err := st.Info(ctx)
			if err != nil {
				return false, err.Error()
			}
			return info.State.Msgs == seq, fmt.Sprintf("stream holds %d, want %d", info.State.Msgs, seq)
		})
		st, _ := js.Stream(ctx, service.ChangeStream)
		for want := uint64(1); want <= seq; want++ {
			raw, err := st.GetMsg(ctx, want)
			if err != nil {
				t.Fatalf("stream message %d: %v", want, err)
			}
			var c topologypb.TopologyChange
			if err := proto.Unmarshal(raw.Data, &c); err != nil || c.Sequence != want {
				t.Fatalf("message %d carries sequence %d (%v)", want, c.Sequence, err)
			}
		}
	})

	t.Run("operator values apply to an element and wait for a missing one", func(t *testing.T) {
		var nodeKey string
		for _, e := range els {
			if n := e.GetNode(); n != nil {
				nodeKey = n.Key
				break
			}
		}
		attrs := operatorpb.NewAttributeServiceClient(p.conn)
		if _, err := attrs.RegisterAttribute(as(opsToken), &operatorpb.RegisterAttributeRequest{Definition: &operatorpb.AttributeDefinition{
			Name: "country_code", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
			AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_NODE},
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED}}); err != nil {
			t.Fatal(err)
		}
		val := &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: "BEL"}}
		resp, err := attrs.SetAttributeValues(as(opsToken), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{
			{ElementKey: nodeKey, Attribute: "country_code", Value: val},
			{ElementKey: "no-such-node", Attribute: "country_code", Value: val},
		}})
		if err != nil || resp.Applied != 1 || resp.Pending != 1 {
			t.Fatalf("set = %v, %v; want 1 applied and 1 pending", resp, err)
		}
		_, after, err := snapshot(as(opsToken), p.conn)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range after {
			if n := e.GetNode(); n != nil && n.Key == nodeKey {
				if got := n.Attributes["country_code"].GetStringValue(); got != "BEL" {
					t.Fatalf("node %s carries %q, want BEL", nodeKey, got)
				}
				return
			}
		}
		t.Fatalf("node %s missing from the snapshot", nodeKey)
	})

	t.Run("operator values apply to every BGP node and IGP prefix of the dataset", func(t *testing.T) {
		attrs := operatorpb.NewAttributeServiceClient(p.conn)
		if _, err := attrs.RegisterAttribute(as(opsToken), &operatorpb.RegisterAttributeRequest{Definition: &operatorpb.AttributeDefinition{
			Name: "region", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
			AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_BGP_NODE, operatorpb.ElementKind_ELEMENT_KIND_PREFIX},
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN}}); err != nil {
			t.Fatal(err)
		}
		_, before, err := snapshot(as(opsToken), p.conn)
		if err != nil {
			t.Fatal(err)
		}
		var keys []string
		var bgpNodes, prefixes int
		for _, e := range before {
			switch k := e.GetKind().(type) {
			case *topologypb.Element_BgpNode:
				bgpNodes++
				keys = append(keys, k.BgpNode.Key)
			case *topologypb.Element_Prefix:
				prefixes++
				keys = append(keys, k.Prefix.Key)
			}
		}
		if bgpNodes != m.Model.BGPNodes || prefixes == 0 {
			t.Fatalf("snapshot has %d BGP nodes (want %d) and %d prefixes (want some)", bgpNodes, m.Model.BGPNodes, prefixes)
		}
		var assigns []*operatorpb.AttributeAssignment
		for _, k := range keys {
			assigns = append(assigns, &operatorpb.AttributeAssignment{ElementKey: k, Attribute: "region",
				Value: &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: "emea"}}})
		}
		resp, err := attrs.SetAttributeValues(as(opsToken), &operatorpb.SetAttributeValuesRequest{Assignments: assigns})
		if err != nil {
			t.Fatal(err)
		}
		// Applied, not held: every key names an element that exists.
		if int(resp.Applied) != len(keys) || resp.Pending != 0 {
			t.Fatalf("set %d values: %d applied, %d pending", len(keys), resp.Applied, resp.Pending)
		}
		_, after, err := snapshot(as(opsToken), p.conn)
		if err != nil {
			t.Fatal(err)
		}
		var gotBgp, gotPrefix int
		for _, e := range after {
			switch k := e.GetKind().(type) {
			case *topologypb.Element_BgpNode:
				if k.BgpNode.Attributes["region"].GetStringValue() != "emea" {
					t.Errorf("BGP node %s carries %v, want emea", k.BgpNode.Key, k.BgpNode.Attributes)
				}
				gotBgp++
			case *topologypb.Element_Prefix:
				if k.Prefix.Attributes["region"].GetStringValue() != "emea" {
					t.Errorf("prefix %s carries %v, want emea", k.Prefix.Key, k.Prefix.Attributes)
				}
				gotPrefix++
			}
		}
		if gotBgp != bgpNodes || gotPrefix != prefixes {
			t.Errorf("snapshot after has %d BGP nodes and %d prefixes, want %d and %d", gotBgp, gotPrefix, bgpNodes, prefixes)
		}
	})

	// The values above moved the sequence; take it again before watching.
	seq, _, err = snapshot(as(opsToken), p.conn)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("a withdrawn node appears on the change stream", func(t *testing.T) {
		w, err := topo.WatchChanges(as(opsToken), &topologypb.WatchChangesRequest{FromSequence: seq + 1})
		if err != nil {
			t.Fatal(err)
		}
		first, err := os.ReadFile(filepath.Join(dir, dataset.FileName("ls_node")))
		if err != nil {
			t.Fatal(err)
		}
		line := strings.SplitN(string(first), "\n", 2)[0]
		del, err := dataset.SetStringField([]byte(line), "action", "del")
		if err != nil {
			t.Fatal(err)
		}
		if err := pub.Publish(ctx, dataset.Subject("ls_node"), del); err != nil {
			t.Fatal(err)
		}
		for {
			r, err := w.Recv()
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range r.Changes {
				if c.Op == topologypb.ChangeOp_CHANGE_OP_DELETE && c.Element.GetNode() != nil {
					// Removing a router also removes what hangs off it, so
					// its delete is one of several, written in one
					// transaction: a snapshot now is final.
					if c.Sequence < seq+1 {
						t.Fatalf("delete has sequence %d, want at least %d", c.Sequence, seq+1)
					}
					var err error
					if seq, _, err = snapshot(as(opsToken), p.conn); err != nil {
						t.Fatal(err)
					}
					return
				}
			}
		}
	})

	t.Run("a restart rebuilds the same state", func(t *testing.T) {
		before, beforeEls, err := snapshot(as(opsToken), p.conn)
		if err != nil || before != seq {
			t.Fatalf("snapshot at %d (%v), want %d", before, err, seq)
		}
		p.stop()
		p2 := startTopology(t, schema, policyPath)
		eventually(t, "the restarted platform to catch up", func() (bool, string) {
			return strings.Contains(p2.logs.String(), "topology feed caught up"), "not caught up yet"
		})
		after, afterEls, err := snapshot(as(opsToken), p2.conn)
		if err != nil {
			t.Fatal(err)
		}
		if after != before || len(afterEls) != len(beforeEls) {
			t.Fatalf("restart moved sequence %d -> %d, elements %d -> %d", before, after, len(beforeEls), len(afterEls))
		}
	})
}
