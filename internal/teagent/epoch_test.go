// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
)

func epochEnv(t *testing.T) *env {
	t.Helper()
	return newEnv(t, setup{dataset: "srv6-labs-22", intentTemplates: plainIntentTemplates()})
}

func (e *env) poll(t *testing.T, sinceSeq uint64, sinceEpoch string, ids ...string) *endpointpb.PollUpdatesResponse {
	t.Helper()
	r, err := e.client.PollUpdates(withToken(t.Context(), hostToken), &endpointpb.PollUpdatesRequest{
		PathIds: ids, SinceTopologySequence: sinceSeq, SinceTopologyEpoch: sinceEpoch,
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestEveryResultAndPollAnswerCarriesTheAgentsEpoch(t *testing.T) {
	e := epochEnv(t)
	epoch := e.svc.epoch.String()
	res := installedFor(t, e, "plain", loopback(18))
	if got := res.GetTopologyVersion().GetEpoch(); got != epoch || got == "" {
		t.Errorf("result epoch %q, want the agent's %q", got, epoch)
	}
	if r := e.poll(t, 0, "", res.GetPathId()); r.GetTopologyEpoch() != epoch {
		t.Errorf("poll answer epoch %q, want %q", r.GetTopologyEpoch(), epoch)
	}
	cl := e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	if w := cl.recv(t).GetWelcome(); w.GetTopologyEpoch() != epoch {
		t.Errorf("Welcome epoch %q, want %q", w.GetTopologyEpoch(), epoch)
	}
	// A session's own answers carry it too.
	r := cl.ask(t, pathReq("a", toAddress(loopback(18)), "plain")).GetResult()
	if r.GetTopologyVersion().GetEpoch() != epoch {
		t.Errorf("session result epoch %q", r.GetTopologyVersion().GetEpoch())
	}
}

// A poll with the agent's own epoch is answered from what the agent has
// computed; any other, or none with a sequence, recomputes every listed path.
func TestAPollFromAnotherEpochRecomputesEveryListedPath(t *testing.T) {
	e := epochEnv(t)
	epoch := e.svc.epoch.String()
	res := installedFor(t, e, "plain", loopback(18))
	res2 := installedFor(t, e, "plain", loopback(18))
	seq := res.GetTopologyVersion().GetSequence()
	ids := []string{res.GetPathId(), res2.GetPathId()}

	computed := func(sinceSeq uint64, sinceEpoch string) uint64 {
		t.Helper()
		before := e.svc.computations.Load()
		r := e.poll(t, sinceSeq, sinceEpoch, ids...)
		if len(r.GetUpdates()) != 0 {
			t.Fatalf("the topology did not change, yet the poll returned %v", r.GetUpdates())
		}
		return e.svc.computations.Load() - before
	}
	cases := []struct {
		name  string
		seq   uint64
		epoch string
		want  string // "none" or "all"
	}{
		{"the agent's epoch and sequence", seq, epoch, "none"},
		{"no claim at all", 0, "", "none"},
		{"another agent's epoch", seq, "another-agents-epoch", "all"},
		{"another epoch with no sequence", 0, "another-agents-epoch", "all"},
		{"no epoch with a sequence", seq, "", "all"},
		{"the agent's epoch and a sequence from the future", seq + 100, epoch, "all"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := computed(c.seq, c.epoch)
			// Two listed paths of one class: a recomputation computes the class
			// once and serves the second path from it.
			if c.want == "none" && n != 0 || c.want == "all" && n != 1 {
				t.Errorf("%d computations, want %s recomputed", n, c.want)
			}
		})
	}
}

func TestAPollWithATooLongEpochIsRefused(t *testing.T) {
	e := epochEnv(t)
	_, err := e.client.PollUpdates(withToken(t.Context(), hostToken), &endpointpb.PollUpdatesRequest{
		PathIds: []string{"p"}, SinceTopologyEpoch: strings.Repeat("x", maxIDLen+1),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Errorf("status %v", err)
	}
}

// A replayed path is kept without being recomputed only when it comes from
// this agent's epoch.
func TestAReplayedPathFromAnotherEpochIsRecomputed(t *testing.T) {
	e := epochEnv(t)
	first := installedFor(t, e, "plain", loopback(18))
	second := installedFor(t, e, "plain", loopback(18))
	third := installedFor(t, e, "plain", loopback(18))
	e.boot() // a new agent, a new epoch, the same graph and no leases
	epoch := e.svc.epoch.String()
	if epoch == first.GetTopologyVersion().GetEpoch() {
		t.Fatal("a restarted agent has the old epoch")
	}
	installedAt := func(r *commonpb.PathResult, epoch string) *endpointpb.InstalledPath {
		ip := installed(r)
		ip.TopologyEpoch = epoch
		return ip
	}
	// Warm the class, so what the replays cost is only what they recompute.
	installedFor(t, e, "plain", loopback(18))

	replay := func(ip *endpointpb.InstalledPath) uint64 {
		t.Helper()
		cl := e.dial(t, hostToken)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
		cl.recv(t)
		before := e.svc.computations.Load()
		rr := cl.replay(t, ip)
		if len(rr.GetKeptPathIds()) != 1 {
			t.Fatalf("replay %v: the path should be kept, it is still right", rr)
		}
		return e.svc.computations.Load() - before
	}
	if n := replay(installedAt(first, epoch)); n != 0 {
		t.Errorf("a path from the agent's own epoch was recomputed (%d computations)", n)
	}
	if n := replay(installedAt(second, "the-epoch-of-a-dead-agent")); n != 1 {
		t.Errorf("a path from another epoch: %d computations, want it recomputed", n)
	}
	// An older endpoint echoes no epoch: the sequence is not trusted.
	if n := replay(installedAt(third, "")); n != 1 {
		t.Errorf("a path with a sequence and no epoch: %d computations, want it recomputed", n)
	}
}

// An agent with no platform starts, says why it cannot answer, and serves once
// a feed delivers its first snapshot.
func TestAnAgentWithNoPlatformIsReadyWhenAFeedDeliversItsFirstSnapshot(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-22")
	registry := startRegistry(t, []string{"plain"})
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cfg := AgentConfig{Dev: true, Platform: "", PlatformAttributes: false, Registry: registry, RegistryToken: "x",
		AttributePoll: time.Hour, TemplatesFile: filepath.Join(t.TempDir(), "templates.pb"), PolicyFile: filepath.Join(t.TempDir(), "policy.pb"), Listen: lis.Addr().String()}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a config with no platform is refused: %v", err)
	}
	gate := make(chan struct{})
	f := &gatedFeed{name: "fake", elements: nt.Elements, gate: gate}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- RunFeeds(ctx, lis, cfg, nil, quiet, f) }()
	t.Cleanup(func() { cancel(); stopped(t, done) })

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
	// Until the feed delivers, and once the templates and policy are in, the
	// only thing missing is the topology, and the agent says so.
	var notReady error
	waitFor(t, func() bool {
		_, notReady = client.RequestPath(withToken(ctx, hostToken), req)
		return status.Code(notReady) == codes.Unavailable && strings.HasSuffix(status.Convert(notReady).Message(), "waiting for topology (feed: fake)")
	})
	var detail *commonpb.ErrorDetail
	for _, d := range status.Convert(notReady).Details() {
		if ed, ok := d.(*commonpb.ErrorDetail); ok {
			detail = ed
		}
	}
	if detail == nil || detail.GetReason() != commonpb.Reason_REASON_DRAINING {
		t.Errorf("the not-ready answer carries %v, want REASON_DRAINING", detail)
	}
	// A session is refused the same way.
	stream, err := client.Session(withToken(ctx, hostToken))
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.Unavailable {
		t.Errorf("session before the first snapshot: %v", err)
	}

	close(gate)
	var resp *endpointpb.RequestPathResponse
	waitFor(t, func() bool {
		resp, err = client.RequestPath(withToken(ctx, hostToken), req)
		return status.Code(err) != codes.Unavailable
	})
	if err != nil || resp.GetResponse().GetResult() == nil {
		t.Fatalf("response %v, error %v", resp, err)
	}
	// The feed has no sequence of its own, so the agent's starts at 1, and the
	// result names the epoch that sequence belongs to.
	tv := resp.GetResponse().GetResult().GetTopologyVersion()
	if tv.GetSequence() != 1 || tv.GetEpoch() == "" {
		t.Errorf("topology version %v", tv)
	}
}

// gatedFeed delivers one snapshot, when its gate opens, with no sequence.
type gatedFeed struct {
	name     string
	elements []*topologypb.Element
	gate     chan struct{}
}

func (f *gatedFeed) Name() string    { return f.name }
func (f *gatedFeed) Sequenced() bool { return false }
func (f *gatedFeed) Follow(ctx context.Context, s feed.Sink) error {
	select {
	case <-f.gate:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := s.Snapshot(0, f.elements); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestConfigWithoutAPlatform(t *testing.T) {
	base := AgentConfig{Dev: true, Registry: "r:1", PolicyFile: "p", AttributePoll: time.Second, Listen: "127.0.0.1:1",
		RegistryToken: "t"}
	on := base
	on.PlatformAttributes = true
	if err := on.Validate(); err == nil || !strings.Contains(err.Error(), "platform-attributes needs a platform") {
		t.Errorf("no platform with attributes on: %v", err)
	}
	cfg := base
	cfg.PlatformAttributes = false
	if err := cfg.Validate(); err != nil {
		t.Errorf("no platform, attributes off: %v", err)
	}
	cfg = base
	cfg.Platform, cfg.PlatformAttributes = "p:1", true
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), TokenEnv) {
		t.Errorf("a platform with no token: %v", err)
	}
}

// stopped waits for a cancelled Run to return and checks it was the cancel.
func stopped(t *testing.T, done <-chan error) {
	t.Helper()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
}
