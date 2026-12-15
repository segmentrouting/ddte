// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package wante

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	operatorpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/operator/v1alpha1"
	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
	"github.com/segmentrouting/dsdn/pkg/graph"
)

func nodeEl(key string) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: key, Name: key}}}
}

func linkEl(key, from, to string, igp uint32) *topologypb.Element {
	id := uint32(1)
	return &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: key, LocalNodeKey: from, RemoteNodeKey: to, IgpMetric: igp, LocalLinkId: &id, MtId: 2}}}
}

func change(seq uint64, op topologypb.ChangeOp, el *topologypb.Element) *topologypb.TopologyChange {
	return &topologypb.TopologyChange{Sequence: seq, Op: op, Element: el}
}

// fakeTopology is a TopologyService whose behaviour a test scripts.
type fakeTopology struct {
	topologypb.UnimplementedTopologyServiceServer
	mu sync.Mutex
	// snapshots are served in turn; the last repeats.
	snapshots []fakeSnapshot
	snapCalls int
	// watches are run in turn for each WatchChanges call; past the end a call
	// blocks until the client goes away.
	watches    []func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error
	watchCalls int
	watchFrom  []uint64
}

type fakeSnapshot struct {
	seq    uint64
	chunks [][]*topologypb.Element
	// badSecondChunk makes the second chunk carry a different sequence.
	badSecondChunk bool
}

func (f *fakeTopology) GetSnapshot(_ *topologypb.GetSnapshotRequest, stream grpc.ServerStreamingServer[topologypb.GetSnapshotResponse]) error {
	f.mu.Lock()
	i := min(f.snapCalls, len(f.snapshots)-1)
	f.snapCalls++
	snap := f.snapshots[i]
	f.mu.Unlock()
	for n, c := range snap.chunks {
		seq := snap.seq
		if snap.badSecondChunk && n == 1 {
			seq++
		}
		if err := stream.Send(&topologypb.GetSnapshotResponse{Sequence: seq, Elements: c, Last: n == len(snap.chunks)-1}); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeTopology) WatchChanges(req *topologypb.WatchChangesRequest, stream grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error {
	f.mu.Lock()
	f.watchFrom = append(f.watchFrom, req.GetFromSequence())
	var run func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error
	if f.watchCalls < len(f.watches) {
		run = f.watches[f.watchCalls]
	}
	f.watchCalls++
	f.mu.Unlock()
	if run == nil {
		<-stream.Context().Done()
		return stream.Context().Err()
	}
	return run(req, stream)
}

func (f *fakeTopology) calls() (snapshots int, froms []uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snapCalls, append([]uint64(nil), f.watchFrom...)
}

func startFeed(t *testing.T, ft *fakeTopology) (*Feed, chan uint64, chan graph.Delta, context.CancelFunc) {
	t.Helper()
	conn := serve(t, func(s *grpc.Server) { topologypb.RegisterTopologyServiceServer(s, ft) })
	reloads, changes := make(chan uint64, 10), make(chan graph.Delta, 10)
	f := &Feed{
		Client: topologypb.NewTopologyServiceClient(conn), Graph: graph.New(), Backoff: time.Millisecond, Log: quiet,
		OnReload: func(seq uint64) { reloads <- seq },
		OnChange: func(d graph.Delta) { changes <- d },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- f.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("Run returned %v", err)
		}
	})
	return f, reloads, changes, cancel
}

func upsert() topologypb.ChangeOp { return topologypb.ChangeOp_CHANGE_OP_UPSERT }

func TestFeedSnapshotThenChanges(t *testing.T) {
	ft := &fakeTopology{
		snapshots: []fakeSnapshot{{seq: 10, chunks: [][]*topologypb.Element{{nodeEl("a")}, {nodeEl("b"), linkEl("ab", "a", "b", 5)}}}},
		watches: []func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error{
			func(_ *topologypb.WatchChangesRequest, s grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error {
				// An identical upsert first (no delta), then a new node.
				_ = s.Send(&topologypb.WatchChangesResponse{Changes: []*topologypb.TopologyChange{change(11, upsert(), nodeEl("a"))}})
				_ = s.Send(&topologypb.WatchChangesResponse{Changes: []*topologypb.TopologyChange{change(12, upsert(), nodeEl("c"))}})
				<-s.Context().Done()
				return s.Context().Err()
			},
		},
	}
	f, reloads, changes, _ := startFeed(t, ft)
	if seq := <-reloads; seq != 10 {
		t.Fatalf("reload at %d", seq)
	}
	<-f.Ready()
	d := <-changes
	if len(d.Added) != 1 || d.Added[0] != "c" || d.Sequence != 12 {
		t.Errorf("delta %+v", d)
	}
	if f.Graph.Sequence() != 12 {
		t.Errorf("graph at %d", f.Graph.Sequence())
	}
	top, err := f.Graph.Topology(graph.Selector{MT: 2})
	if err != nil || top.Len() != 3 || len(top.Edges()) != 1 {
		t.Errorf("topology: %v, %d nodes", err, top.Len())
	}
	if snaps, froms := ft.calls(); snaps != 1 || len(froms) != 1 || froms[0] != 11 {
		t.Errorf("%d snapshots, watches from %v; want one snapshot and a watch from 11", snaps, froms)
	}
}

func TestFeedTakesANewSnapshotWhenTheLogIsTooShort(t *testing.T) {
	ft := &fakeTopology{
		snapshots: []fakeSnapshot{
			{seq: 10, chunks: [][]*topologypb.Element{{nodeEl("a")}}},
			{seq: 50, chunks: [][]*topologypb.Element{{nodeEl("a"), nodeEl("z")}}},
		},
		watches: []func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error{
			func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error {
				return status.Error(codes.OutOfRange, "the log starts at 40")
			},
		},
	}
	f, reloads, _, _ := startFeed(t, ft)
	if a, b := <-reloads, <-reloads; a != 10 || b != 50 {
		t.Fatalf("reloads at %d and %d", a, b)
	}
	// The watch after the second snapshot must ask from 51.
	waitFor(t, func() bool { _, froms := ft.calls(); return len(froms) == 2 })
	if _, froms := ft.calls(); froms[0] != 11 || froms[1] != 51 {
		t.Errorf("watches from %v, want 11 then 51", froms)
	}
	if f.Graph.Sequence() != 50 {
		t.Errorf("graph at %d", f.Graph.Sequence())
	}
}

func TestFeedResumesAfterAStreamError(t *testing.T) {
	ft := &fakeTopology{
		snapshots: []fakeSnapshot{{seq: 10, chunks: [][]*topologypb.Element{{nodeEl("a")}}}},
		watches: []func(*topologypb.WatchChangesRequest, grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error{
			func(_ *topologypb.WatchChangesRequest, s grpc.ServerStreamingServer[topologypb.WatchChangesResponse]) error {
				_ = s.Send(&topologypb.WatchChangesResponse{Changes: []*topologypb.TopologyChange{change(11, upsert(), nodeEl("b"))}})
				return status.Error(codes.Unavailable, "restarting")
			},
		},
	}
	_, reloads, changes, _ := startFeed(t, ft)
	<-reloads
	<-changes
	waitFor(t, func() bool { _, froms := ft.calls(); return len(froms) == 2 })
	snaps, froms := ft.calls()
	if snaps != 1 || froms[1] != 12 {
		t.Errorf("%d snapshots, watches from %v; want no new snapshot and a resume from 12", snaps, froms)
	}
}

func TestFeedRetriesABrokenSnapshot(t *testing.T) {
	ft := &fakeTopology{snapshots: []fakeSnapshot{
		{seq: 10, chunks: [][]*topologypb.Element{{nodeEl("a")}, {nodeEl("b")}}, badSecondChunk: true},
		{seq: 11, chunks: [][]*topologypb.Element{{nodeEl("a")}}},
	}}
	f, reloads, _, _ := startFeed(t, ft)
	if seq := <-reloads; seq != 11 {
		t.Errorf("the first loaded snapshot is %d; the inconsistent one must not load", seq)
	}
	if f.Graph.Sequence() != 11 {
		t.Errorf("graph at %d", f.Graph.Sequence())
	}
}

func TestFeedStopsWithItsContext(t *testing.T) {
	ft := &fakeTopology{snapshots: []fakeSnapshot{{seq: 1, chunks: [][]*topologypb.Element{{nodeEl("a")}}}}}
	_, reloads, _, cancel := startFeed(t, ft)
	<-reloads
	cancel() // the cleanup checks that Run returns context.Canceled
}

// waitFor polls until cond holds. It is for waiting on another goroutine's
// effect, with the test's own timeout as the bound.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting")
		}
		time.Sleep(time.Millisecond)
	}
}

// --- Registry sync --------------------------------------------------------------

type fakeOperator struct {
	operatorpb.UnimplementedAttributeServiceServer
	operatorpb.UnimplementedConstraintProfileServiceServer
	mu       sync.Mutex
	defs     []*operatorpb.AttributeDefinition
	profiles []*operatorpb.ConstraintProfile
	fail     bool
}

func (f *fakeOperator) set(d []*operatorpb.AttributeDefinition, p []*operatorpb.ConstraintProfile, fail bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defs, f.profiles, f.fail = d, p, fail
}

func (f *fakeOperator) ListAttributes(context.Context, *operatorpb.ListAttributesRequest) (*operatorpb.ListAttributesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, status.Error(codes.Unavailable, "down")
	}
	return &operatorpb.ListAttributesResponse{Definitions: f.defs}, nil
}

func (f *fakeOperator) ListConstraintProfiles(context.Context, *operatorpb.ListConstraintProfilesRequest) (*operatorpb.ListConstraintProfilesResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &operatorpb.ListConstraintProfilesResponse{Profiles: f.profiles}, nil
}

func TestRegistrySync(t *testing.T) {
	op := &fakeOperator{}
	conn := serve(t, func(s *grpc.Server) {
		operatorpb.RegisterAttributeServiceServer(s, op)
		operatorpb.RegisterConstraintProfileServiceServer(s, op)
	})
	var applied int
	var applyErr error
	var lastProfiles []*operatorpb.ConstraintProfile
	r := &RegistrySync{
		Attributes: operatorpb.NewAttributeServiceClient(conn), Profiles: operatorpb.NewConstraintProfileServiceClient(conn), Log: quiet,
		Apply: func(_ []*operatorpb.AttributeDefinition, p []*operatorpb.ConstraintProfile) error {
			applied++
			lastProfiles = p
			return applyErr
		},
	}
	select {
	case <-r.Ready():
		t.Fatal("ready before any sync")
	default:
	}
	op.set(nil, []*operatorpb.ConstraintProfile{{Name: "a"}}, false)
	r.SyncOnce(t.Context())
	<-r.Ready()
	if applied != 1 {
		t.Fatalf("applied %d times", applied)
	}
	r.SyncOnce(t.Context())
	if applied != 1 {
		t.Errorf("an unchanged registry was applied again (%d)", applied)
	}
	op.set(nil, []*operatorpb.ConstraintProfile{{Name: "a"}, {Name: "b"}}, false)
	r.SyncOnce(t.Context())
	if applied != 2 || len(lastProfiles) != 2 {
		t.Errorf("a changed registry: applied %d, %d profiles", applied, len(lastProfiles))
	}
	// An operator that cannot be read leaves the last registry in place.
	op.set(nil, nil, true)
	r.SyncOnce(t.Context())
	if applied != 2 {
		t.Errorf("a failed read applied a registry (%d)", applied)
	}
	// A registry the agent only partly accepts still counts as applied.
	op.set(nil, []*operatorpb.ConstraintProfile{{Name: "bad"}}, false)
	applyErr = errors.New("profile bad does not compile")
	r.SyncOnce(t.Context())
	r.SyncOnce(t.Context())
	if applied != 3 {
		t.Errorf("a partly applied registry was retried each poll (%d)", applied)
	}
}

func TestRegistrySyncRunStops(t *testing.T) {
	op := &fakeOperator{}
	conn := serve(t, func(s *grpc.Server) {
		operatorpb.RegisterAttributeServiceServer(s, op)
		operatorpb.RegisterConstraintProfileServiceServer(s, op)
	})
	r := &RegistrySync{
		Attributes: operatorpb.NewAttributeServiceClient(conn), Profiles: operatorpb.NewConstraintProfileServiceClient(conn),
		Interval: time.Hour, Log: quiet,
		Apply: func([]*operatorpb.AttributeDefinition, []*operatorpb.ConstraintProfile) error { return nil },
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- r.Run(ctx) }()
	<-r.Ready()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
}

func TestTokenCredentials(t *testing.T) {
	md, err := tokenCredentials{token: "dummy"}.GetRequestMetadata(t.Context())
	if err != nil || md["authorization"] != "Bearer dummy" {
		t.Errorf("%v, %v", md, err)
	}
}
