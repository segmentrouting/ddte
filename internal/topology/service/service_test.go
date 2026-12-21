// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeStore keeps changes in memory with the same contract as the real store:
// inclusive first, next past everything looked at, ErrTooOld and ErrAhead.
type fakeStore struct {
	mu        sync.Mutex
	changes   []*topologypb.TopologyChange
	oldest    uint64 // first retained sequence
	published uint64
	failWith  error
}

func newFakeStore() *fakeStore { return &fakeStore{oldest: 1} }

func nodeEl(key string, layers ...topologypb.Layer) *topologypb.Element {
	if len(layers) == 0 {
		layers = []topologypb.Layer{topologypb.Layer_LAYER_IGP_V6}
	}
	return &topologypb.Element{Layers: layers, Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: key}}}
}

func (f *fakeStore) Apply(_ context.Context, cs []topology.Change) ([]*topologypb.TopologyChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*topologypb.TopologyChange
	for _, c := range cs {
		tc := &topologypb.TopologyChange{Sequence: uint64(len(f.changes)) + f.oldest, Op: c.Op, Element: c.Element, Source: c.Source}
		f.changes = append(f.changes, tc)
		out = append(out, tc)
	}
	return out, nil
}

func (f *fakeStore) SetValues(context.Context, []store.Assignment) (uint32, uint32, []*topologypb.TopologyChange, error) {
	return 0, 0, nil, nil
}

func (f *fakeStore) latest() uint64 { return f.oldest + uint64(len(f.changes)) - 1 }

func matches(e *topologypb.Element, layers []topologypb.Layer) bool {
	if len(layers) == 0 {
		return true
	}
	for _, l := range e.GetLayers() {
		for _, w := range layers {
			if l == w {
				return true
			}
		}
	}
	return false
}

func (f *fakeStore) Snapshot(_ context.Context, layers []topologypb.Layer, chunk int, fn func(uint64, []*topologypb.Element, bool) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	var els []*topologypb.Element
	for _, c := range f.changes {
		if matches(c.Element, layers) {
			els = append(els, c.Element)
		}
	}
	seq := uint64(0)
	if len(f.changes) > 0 {
		seq = f.latest()
	}
	for len(els) > chunk {
		if err := fn(seq, els[:chunk], false); err != nil {
			return err
		}
		els = els[chunk:]
	}
	return fn(seq, els, true)
}

func (f *fakeStore) Changes(_ context.Context, first uint64, layers []topologypb.Layer, limit int) ([]*topologypb.TopologyChange, uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, 0, f.failWith
	}
	if first == 0 {
		first = 1
	}
	latest := f.oldest - 1 + uint64(len(f.changes))
	switch {
	case first < f.oldest:
		return nil, 0, store.ErrTooOld
	case first > latest+1:
		return nil, 0, store.ErrAhead
	}
	var out []*topologypb.TopologyChange
	for _, c := range f.changes {
		if c.Sequence >= first && matches(c.Element, layers) {
			out = append(out, c)
			if len(out) == limit {
				return out, c.Sequence + 1, nil
			}
		}
	}
	return out, latest + 1, nil
}

func (f *fakeStore) Unpublished(_ context.Context, limit int) ([]*topologypb.TopologyChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*topologypb.TopologyChange
	for _, c := range f.changes {
		if c.Sequence > f.published {
			out = append(out, c)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeStore) MarkPublished(_ context.Context, seq uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seq > f.published {
		f.published = seq
	}
	return nil
}

func (f *fakeStore) Prune(_ context.Context, _ time.Time) (int64, error) { return 0, nil }

func upsert(e *topologypb.Element) topology.Change {
	return topology.Change{Op: topologypb.ChangeOp_CHANGE_OP_UPSERT, Element: e, Source: "test"}
}

// serve starts the service on a loopback port and returns a client.
func serve(t *testing.T, st Store, opts Options) (topologypb.TopologyServiceClient, *Service) {
	t.Helper()
	svc := New(st, quiet, opts)
	lis, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	topologypb.RegisterTopologyServiceServer(srv, svc)
	go func() { _ = srv.Serve(lis) }()
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(); srv.Stop() })
	return topologypb.NewTopologyServiceClient(conn), svc
}

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // a guard against a hang, not a timing assumption
	t.Cleanup(cancel)
	return ctx
}

func recvSeqs(t *testing.T, s topologypb.TopologyService_WatchChangesClient, want int) []uint64 {
	t.Helper()
	var seqs []uint64
	for len(seqs) < want {
		r, err := s.Recv()
		if err != nil {
			t.Fatalf("after %d changes: %v", len(seqs), err)
		}
		for _, c := range r.Changes {
			seqs = append(seqs, c.Sequence)
		}
	}
	return seqs
}

func equal(a, b []uint64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWatchChangesBacklogThenLive(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{PollInterval: time.Hour})
	if _, err := svc.Apply(context.Background(), []topology.Change{upsert(nodeEl("a")), upsert(nodeEl("b")), upsert(nodeEl("c"))}); err != nil {
		t.Fatal(err)
	}
	ctx := testCtx(t)
	w, err := cl.WatchChanges(ctx, &topologypb.WatchChangesRequest{FromSequence: 2})
	if err != nil {
		t.Fatal(err)
	}
	// from_sequence is inclusive.
	if got := recvSeqs(t, w, 2); !equal(got, []uint64{2, 3}) {
		t.Fatalf("backlog = %v, want [2 3]", got)
	}
	// Caught up: the stream now blocks until a write wakes it.
	if _, err := svc.Apply(context.Background(), []topology.Change{upsert(nodeEl("d"))}); err != nil {
		t.Fatal(err)
	}
	if got := recvSeqs(t, w, 1); !equal(got, []uint64{4}) {
		t.Fatalf("live = %v, want [4]", got)
	}
}

func TestWatchChangesFromZeroStartsAtTheBeginning(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{PollInterval: time.Hour})
	if _, err := svc.Apply(context.Background(), []topology.Change{upsert(nodeEl("a")), upsert(nodeEl("b"))}); err != nil {
		t.Fatal(err)
	}
	w, err := cl.WatchChanges(testCtx(t), &topologypb.WatchChangesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := recvSeqs(t, w, 2); !equal(got, []uint64{1, 2}) {
		t.Fatalf("got %v", got)
	}
}

func TestWatchChangesPagesWithoutWaiting(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{PollInterval: time.Hour, WatchBatch: 2})
	var cs []topology.Change
	for _, k := range []string{"a", "b", "c", "d", "e"} {
		cs = append(cs, upsert(nodeEl(k)))
	}
	if _, err := svc.Apply(context.Background(), cs); err != nil {
		t.Fatal(err)
	}
	w, err := cl.WatchChanges(testCtx(t), &topologypb.WatchChangesRequest{FromSequence: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Five changes in pages of two arrive although nothing wakes the stream.
	if got := recvSeqs(t, w, 5); !equal(got, []uint64{1, 2, 3, 4, 5}) {
		t.Fatalf("got %v", got)
	}
}

func TestWatchChangesLayerFilterDoesNotRepeat(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{PollInterval: time.Hour})
	v4 := nodeEl("v4", topologypb.Layer_LAYER_IGP_V4)
	apply := func(es ...*topologypb.Element) {
		var cs []topology.Change
		for _, e := range es {
			cs = append(cs, upsert(e))
		}
		if _, err := svc.Apply(context.Background(), cs); err != nil {
			t.Fatal(err)
		}
	}
	apply(nodeEl("a"), v4, nodeEl("b")) // sequences 1, 2, 3; only 2 is IPv4
	w, err := cl.WatchChanges(testCtx(t), &topologypb.WatchChangesRequest{Layers: []topologypb.Layer{topologypb.Layer_LAYER_IGP_V4}})
	if err != nil {
		t.Fatal(err)
	}
	if got := recvSeqs(t, w, 1); !equal(got, []uint64{2}) {
		t.Fatalf("got %v", got)
	}
	apply(nodeEl("c"))                                  // sequence 4, not IPv4: the stream must stay quiet
	apply(nodeEl("v4b", topologypb.Layer_LAYER_IGP_V4)) // sequence 5
	if got := recvSeqs(t, w, 1); !equal(got, []uint64{5}) {
		t.Fatalf("got %v, want [5] and no repeat of 2", got)
	}
}

func TestOutOfRangeAndInvalidArguments(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{PollInterval: time.Hour})
	if _, err := svc.Apply(context.Background(), []topology.Change{upsert(nodeEl("a")), upsert(nodeEl("b"))}); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	st.oldest = 2 // pretend sequence 1 was pruned
	st.changes = st.changes[1:]
	st.mu.Unlock()

	watch := func(req *topologypb.WatchChangesRequest) error {
		w, err := cl.WatchChanges(testCtx(t), req)
		if err != nil {
			return err
		}
		_, err = w.Recv()
		return err
	}
	if err := watch(&topologypb.WatchChangesRequest{FromSequence: 1}); status.Code(err) != codes.OutOfRange {
		t.Fatalf("pruned sequence = %v, want OutOfRange", err)
	}
	if err := watch(&topologypb.WatchChangesRequest{FromSequence: 9}); status.Code(err) != codes.OutOfRange {
		t.Fatalf("future sequence = %v, want OutOfRange", err)
	}
	if err := watch(&topologypb.WatchChangesRequest{Layers: []topologypb.Layer{topologypb.Layer_LAYER_UNSPECIFIED}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unspecified layer = %v, want InvalidArgument", err)
	}
	if err := watch(&topologypb.WatchChangesRequest{Layers: []topologypb.Layer{99}}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("unknown layer = %v, want InvalidArgument", err)
	}
	s, err := cl.GetSnapshot(testCtx(t), &topologypb.GetSnapshotRequest{Layers: []topologypb.Layer{99}})
	if err == nil {
		_, err = s.Recv()
	}
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("snapshot with an unknown layer = %v", err)
	}
}

func TestStoreFailureDoesNotLeakItsMessage(t *testing.T) {
	st := newFakeStore()
	st.failWith = errors.New("pq: password authentication failed for user secretuser")
	cl, _ := serve(t, st, Options{PollInterval: time.Hour})
	for name, call := range map[string]func() error{
		"snapshot": func() error {
			s, err := cl.GetSnapshot(testCtx(t), &topologypb.GetSnapshotRequest{})
			if err != nil {
				return err
			}
			_, err = s.Recv()
			return err
		},
		"watch": func() error {
			w, err := cl.WatchChanges(testCtx(t), &topologypb.WatchChangesRequest{})
			if err != nil {
				return err
			}
			_, err = w.Recv()
			return err
		},
	} {
		err := call()
		if status.Code(err) != codes.Internal || contains(status.Convert(err).Message(), "secretuser") {
			t.Errorf("%s: %v; want Internal with no store detail", name, err)
		}
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func TestSnapshotChunks(t *testing.T) {
	st := newFakeStore()
	cl, svc := serve(t, st, Options{SnapshotChunk: 2, PollInterval: time.Hour})
	var cs []topology.Change
	for _, k := range []string{"a", "b", "c", "d", "e"} {
		cs = append(cs, upsert(nodeEl(k)))
	}
	if _, err := svc.Apply(context.Background(), cs); err != nil {
		t.Fatal(err)
	}
	s, err := cl.GetSnapshot(testCtx(t), &topologypb.GetSnapshotRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for {
		r, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if r.Sequence != 5 {
			t.Fatalf("sequence = %d, want 5 in every chunk", r.Sequence)
		}
		sizes = append(sizes, len(r.Elements))
		if r.Last != (len(sizes) == 3) {
			t.Fatalf("chunk %d has last = %v", len(sizes), r.Last)
		}
	}
	if len(sizes) != 3 || sizes[0] != 2 || sizes[1] != 2 || sizes[2] != 1 {
		t.Fatalf("chunks = %v, want [2 2 1]", sizes)
	}
}

func TestClientLeavingEndsTheStream(t *testing.T) {
	cl, _ := serve(t, newFakeStore(), Options{PollInterval: time.Hour})
	ctx, cancel := context.WithCancel(testCtx(t))
	w, err := cl.WatchChanges(ctx, &topologypb.WatchChangesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := w.Recv(); status.Code(err) != codes.Canceled {
		t.Fatalf("after cancel: %v", err)
	}
}

func TestNotifierDoesNotMissAWakeBetweenReadAndWait(t *testing.T) {
	n := NewNotifier()
	ch := n.Wait() // a waiter takes the channel, then reads...
	n.Notify()     // ...and a write lands before it blocks
	select {
	case <-ch:
	default:
		t.Fatal("the wake-up was lost")
	}
	select {
	case <-n.Wait():
		t.Fatal("a fresh waiter must not see an old wake-up")
	default:
	}
}
