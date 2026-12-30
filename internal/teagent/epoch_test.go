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

// The epoch decides how far the agent believes the client's state, never what
// the agent computes: a poll is rechecked against the agent's current answer
// whatever epoch it names, and a path that is no longer right is replaced.
func TestAPollIsRecheckedAgainstTheCurrentAnswerWhateverItsEpoch(t *testing.T) {
	e := epochEnv(t)
	for _, c := range []struct{ name, epoch string }{
		{"the agent's epoch", e.svc.epoch.String()},
		{"another agent's epoch", "another-agents-epoch"},
		{"no epoch", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := installedFor(t, e, "plain", loopback(18))
			if r := e.poll(t, res.GetTopologyVersion().GetSequence(), c.epoch, res.GetPathId()); len(r.GetUpdates()) != 0 {
				t.Fatalf("nothing changed, yet the poll returned %v", r.GetUpdates())
			}
			// Cut xrd18 off without telling the agent's push machinery, so only
			// the poll can find out.
			key := e.net.NodeKey["xrd18"]
			var kept = e.net.Elements[:0:0]
			for _, el := range e.net.Elements {
				if l := el.GetLink(); l != nil && (l.LocalNodeKey == key || l.RemoteNodeKey == key) {
					continue
				}
				kept = append(kept, el)
			}
			if err := e.net.Graph.Load(e.net.Graph.Sequence()+1, kept); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := e.net.Graph.Load(e.net.Graph.Sequence()+1, e.net.Elements); err != nil {
					t.Fatal(err)
				}
			}()
			r := e.poll(t, res.GetTopologyVersion().GetSequence(), c.epoch, res.GetPathId())
			if len(r.GetUpdates()) != 1 || r.GetUpdates()[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_WITHDRAW {
				t.Errorf("a path with no route left: %v", r.GetUpdates())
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

// A replayed path from another epoch is rechecked against the agent's current
// answer, as any other: kept if it is still right, replaced if it is not.
func TestAReplayFromAnotherEpochIsCheckedAgainstTheCurrentAnswer(t *testing.T) {
	e := epochEnv(t)
	right := installedFor(t, e, "plain", loopback(18))
	wrong := installedFor(t, e, "plain", loopback(18))
	other := installedFor(t, e, "plain", loopback(17))
	e.boot() // a new agent, a new epoch, the same graph and no leases
	if e.svc.epoch.String() == right.GetTopologyVersion().GetEpoch() {
		t.Fatal("a restarted agent has the old epoch")
	}
	ipRight, ipWrong := installed(right), installed(wrong)
	ipRight.TopologyEpoch, ipWrong.TopologyEpoch = "the-epoch-of-a-dead-agent", "the-epoch-of-a-dead-agent"
	// The endpoint's instructions for this one are those of another destination.
	ipWrong.Instructions = other.GetPrimary()

	cl := e.dial(t, hostToken)
	cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
	cl.recv(t)
	rr := cl.replay(t, ipRight, ipWrong)
	if len(rr.GetKeptPathIds()) != 1 || rr.GetKeptPathIds()[0] != right.GetPathId() {
		t.Errorf("kept %v, want only the path that is still right", rr.GetKeptPathIds())
	}
	if len(rr.GetUpdates()) != 1 || rr.GetUpdates()[0].GetPathId() != wrong.GetPathId() ||
		rr.GetUpdates()[0].GetKind() != endpointpb.UpdateKind_UPDATE_KIND_REPLACE {
		t.Errorf("updates %v, want a replacement for the path whose instructions differ", rr.GetUpdates())
	}
	if rep := rr.GetUpdates()[0].GetReplacement(); rep.GetTopologyVersion().GetEpoch() != e.svc.epoch.String() {
		t.Errorf("the replacement carries epoch %q", rep.GetTopologyVersion().GetEpoch())
	}
}

// Many endpoints failing over at once, all with a dead agent's epoch, make the
// agent compute each class once in total: the cache is the agent's own state
// and serves whatever the clients claim.
func TestFailoverWithAForeignEpochComputesEachClassOnce(t *testing.T) {
	e := epochEnv(t)
	const sessions = 20
	var held []*commonpb.PathResult
	for range sessions {
		held = append(held, installedFor(t, e, "plain", loopback(18)))
	}
	e.boot() // the dead agent is replaced by a new one with a cold cache
	before := e.svc.computations.Load()
	for _, r := range held {
		ip := installed(r)
		ip.TopologyEpoch = "the-epoch-of-a-dead-agent"
		cl := e.dial(t, hostToken)
		cl.send(&endpointpb.SessionRequest{Payload: &endpointpb.SessionRequest_Hello{Hello: hello(1)}})
		cl.recv(t)
		if rr := cl.replay(t, ip); len(rr.GetKeptPathIds()) != 1 {
			t.Fatalf("replay %v", rr)
		}
	}
	if n := e.svc.computations.Load() - before; n != 1 {
		t.Errorf("%d computations for %d replays of one class, want 1", n, sessions)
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
