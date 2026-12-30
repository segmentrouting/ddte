// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"sync"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// scriptedFeed is a feed a test drives: Follow hands its sink to the test and
// waits for the context to end.
type scriptedFeed struct {
	name      string
	sequenced bool
	sinks     chan feed.Sink
}

func newScriptedFeed(name string, sequenced bool) *scriptedFeed {
	return &scriptedFeed{name: name, sequenced: sequenced, sinks: make(chan feed.Sink, 4)}
}

func (f *scriptedFeed) Name() string    { return f.name }
func (f *scriptedFeed) Sequenced() bool { return f.sequenced }
func (f *scriptedFeed) Follow(ctx context.Context, s feed.Sink) error {
	f.sinks <- s
	<-ctx.Done()
	return ctx.Err()
}

// sink waits for the feed to be started and returns the sink it was given.
func (f *scriptedFeed) sink(t *testing.T) feed.Sink {
	t.Helper()
	select {
	case s := <-f.sinks:
		return s
	case <-t.Context().Done():
		t.Fatal("the feed was never started")
		return nil
	}
}

// builderUnderTest runs a builder over feeds and records what it tells the agent.
type builderUnderTest struct {
	b       *TopologyBuilder
	mu      sync.Mutex
	reloads []uint64
	deltas  []graph.Delta
	done    chan error
	cancel  context.CancelFunc
}

func runBuilder(t *testing.T, feeds ...feed.Feed) *builderUnderTest {
	t.Helper()
	u := &builderUnderTest{done: make(chan error, 1)}
	u.b = &TopologyBuilder{
		Graph: graph.New(), Epoch: NewEpoch(), Feeds: feeds, Log: quiet,
		OnReload: func(seq uint64) { u.mu.Lock(); u.reloads = append(u.reloads, seq); u.mu.Unlock() },
		OnChange: func(d graph.Delta) { u.mu.Lock(); u.deltas = append(u.deltas, d); u.mu.Unlock() },
	}
	ctx, cancel := context.WithCancel(t.Context())
	u.cancel = cancel
	go func() { u.done <- u.b.Run(ctx) }()
	t.Cleanup(func() { cancel(); stopped(t, u.done) })
	return u
}

func (u *builderUnderTest) counts() (reloads int, deltas []graph.Delta) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.reloads), append([]graph.Delta(nil), u.deltas...)
}

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestBuilderWaitsForTheFirstSnapshotAndSaysWhich(t *testing.T) {
	f := newScriptedFeed("fake", false)
	u := runBuilder(t, f)
	s := f.sink(t)
	if isClosed(u.b.Ready()) {
		t.Fatal("ready before a snapshot")
	}
	if got, want := u.b.Waiting(), "topology (feed: fake)"; got != want {
		t.Errorf("waiting for %q, want %q", got, want)
	}
	if got := u.b.Active(); got != "fake" {
		t.Errorf("active feed %q", got)
	}
	if err := s.Snapshot(0, []*topologypb.Element{nodeEl("a")}); err != nil {
		t.Fatal(err)
	}
	if !isClosed(u.b.Ready()) || u.b.Waiting() != "" {
		t.Errorf("not ready after a snapshot: waiting for %q", u.b.Waiting())
	}
}

func TestBuilderWithNoFeedStartsAndStaysNotReady(t *testing.T) {
	u := runBuilder(t)
	if isClosed(u.b.Ready()) {
		t.Error("ready with no feed")
	}
	if got, want := u.b.Waiting(), "topology (no topology feed is configured)"; got != want {
		t.Errorf("waiting for %q, want %q", got, want)
	}
	select {
	case err := <-u.done:
		t.Errorf("Run returned %v", err)
	default:
	}
}

func TestBuilderAssignsTheAgentsSequenceToAFeedWithNone(t *testing.T) {
	f := newScriptedFeed("sl", false)
	u := runBuilder(t, f)
	s := f.sink(t)
	if err := s.Snapshot(0, []*topologypb.Element{nodeEl("a"), nodeEl("b")}); err != nil {
		t.Fatal(err)
	}
	if got := u.b.Graph.Sequence(); got != 1 {
		t.Errorf("sequence %d after the snapshot, want 1", got)
	}
	if err := s.Changes([]*topologypb.TopologyChange{
		change(0, topologypb.ChangeOp_CHANGE_OP_UPSERT, nodeEl("c")),
		change(0, topologypb.ChangeOp_CHANGE_OP_DELETE, nodeEl("a")),
		change(0, topologypb.ChangeOp_CHANGE_OP_UPSERT, nodeEl("d")),
	}); err != nil {
		t.Fatal(err)
	}
	if got := u.b.Graph.Sequence(); got != 4 {
		t.Errorf("sequence %d after a batch of three, want 4", got)
	}
	if s.Sequence() != 4 {
		t.Errorf("the sink reports sequence %d", s.Sequence())
	}
	reloads, deltas := u.counts()
	if reloads != 1 || len(deltas) != 1 || len(deltas[0].Added) != 2 || len(deltas[0].Removed) != 1 {
		t.Errorf("reloads %d, deltas %+v: want one reload and one batch of two added, one removed", reloads, deltas)
	}
}

func TestBuilderKeepsTheSequenceOfAFeedThatHasOne(t *testing.T) {
	f := newScriptedFeed("platform", true)
	u := runBuilder(t, f)
	s := f.sink(t)
	if err := s.Snapshot(40, []*topologypb.Element{nodeEl("a")}); err != nil {
		t.Fatal(err)
	}
	if err := s.Changes([]*topologypb.TopologyChange{change(41, topologypb.ChangeOp_CHANGE_OP_UPSERT, nodeEl("b")), change(45, topologypb.ChangeOp_CHANGE_OP_UPSERT, nodeEl("c"))}); err != nil {
		t.Fatal(err)
	}
	if got := u.b.Graph.Sequence(); got != 45 {
		t.Errorf("sequence %d, want the feed's 45", got)
	}
	// A change that alters nothing a computation sees is not reported.
	if err := s.Changes([]*topologypb.TopologyChange{change(46, topologypb.ChangeOp_CHANGE_OP_DELETE, nodeEl("zz"))}); err != nil {
		t.Fatal(err)
	}
	if _, deltas := u.counts(); len(deltas) != 1 {
		t.Errorf("%d batches reported, want 1", len(deltas))
	}
}

func TestChangingTheActiveFeedRenewsTheEpochAndRefusesTheOldFeed(t *testing.T) {
	a, b := newScriptedFeed("sl", false), newScriptedFeed("platform", true)
	u := runBuilder(t, a, b)
	sa := a.sink(t)
	if err := sa.Snapshot(0, []*topologypb.Element{nodeEl("x")}); err != nil {
		t.Fatal(err)
	}
	before := u.b.Epoch.String()

	if err := u.b.Activate("nope"); err == nil {
		t.Error("activated a feed that is not there")
	}
	if err := u.b.Activate("sl"); err != nil || u.b.Epoch.String() != before {
		t.Errorf("activating the active feed changed something: %v", err)
	}
	if err := u.b.Activate("platform"); err != nil {
		t.Fatal(err)
	}
	sb := b.sink(t) // the new feed is running, so the switch is done
	if after := u.b.Epoch.String(); after == before || after == "" {
		t.Errorf("epoch %q after a switch, was %q", after, before)
	}
	if got := u.b.Active(); got != "platform" {
		t.Errorf("active feed %q", got)
	}
	if err := sa.Changes([]*topologypb.TopologyChange{change(0, topologypb.ChangeOp_CHANGE_OP_UPSERT, nodeEl("late"))}); !errors.Is(err, errSuperseded) {
		t.Errorf("the old feed's change: %v, want it refused", err)
	}
	if err := sa.Snapshot(0, nil); !errors.Is(err, errSuperseded) {
		t.Errorf("the old feed's snapshot: %v, want it refused", err)
	}
	// The new feed's snapshot replaces the graph, with its own sequence, and
	// the agent rechecks every path (OnReload).
	if err := sb.Snapshot(900, []*topologypb.Element{nodeEl("y")}); err != nil {
		t.Fatal(err)
	}
	if got := u.b.Graph.Sequence(); got != 900 {
		t.Errorf("sequence %d, want 900", got)
	}
	if reloads, _ := u.counts(); reloads != 2 {
		t.Errorf("%d reloads, want 2", reloads)
	}
	if !isClosed(u.b.Ready()) {
		t.Error("the agent went not ready on a switch")
	}
}

func TestEveryEpochIsNew(t *testing.T) {
	seen := map[string]bool{}
	for range 50 {
		e := NewEpoch().String()
		if len(e) < 32 || seen[e] {
			t.Fatalf("epoch %q is short or repeated", e)
		}
		seen[e] = true
	}
	a, b := newTestService(t), newTestService(t)
	if a.epoch.String() == b.epoch.String() {
		t.Error("two services started with one epoch")
	}
	r := NewEpoch()
	was := r.String()
	if now := r.Renew(); now == was || now != r.String() {
		t.Errorf("Renew gave %q after %q, String says %q", now, was, r.String())
	}
}

func newTestService(t *testing.T) *Service {
	t.Helper()
	s, err := New(Options{Graph: graph.New(), Policy: &policyHolder{}, Log: quiet})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
