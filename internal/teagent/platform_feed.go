// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// feedLayers are the layers the agent follows. Path computation uses the IGP
// only, but the destination index needs the advertised prefixes, and the
// platform puts those in the composite layers alone; a composite layer holds
// the IGP elements too. The graph ignores the BGP elements it also carries.
var feedLayers = []topologypb.Layer{topologypb.Layer_LAYER_COMPOSITE_V4, topologypb.Layer_LAYER_COMPOSITE_V6}

// Feed keeps a graph current from a TopologyService: one snapshot, then the
// change stream from the snapshot's sequence plus one. If the stream says the
// service's change log no longer reaches that far (OUT_OF_RANGE), or it
// fails otherwise, the feed takes a new snapshot or resumes, and the agent's
// state is always rebuilt from the feed, never repaired by hand.
//
// Feed is the first implementation of feed.Feed (Follow, with the builder as
// the sink). Run is the same loop writing to Graph and the two callbacks
// below, which is how it ran before the builder and how its tests use it.
type Feed struct {
	Client topologypb.TopologyServiceClient
	Graph  *graph.Graph
	// OnReload is called after a snapshot replaced the graph. Everything the
	// agent derived from the old graph is stale.
	OnReload func(sequence uint64)
	// OnChange is called after a batch of changes that altered the graph.
	OnChange func(graph.Delta)
	// Backoff is how long to wait after a failure (default 2 s).
	Backoff time.Duration
	Log     *slog.Logger

	once  sync.Once
	ready chan struct{}
}

// Ready is closed once the first snapshot has been loaded.
func (f *Feed) Ready() <-chan struct{} {
	f.once.Do(func() { f.ready = make(chan struct{}) })
	return f.ready
}

// Name implements feed.Feed.
func (f *Feed) Name() string { return "platform" }

// Sequenced implements feed.Feed: the platform's topology service numbers its
// snapshots and changes, and the agent keeps those numbers.
func (f *Feed) Sequenced() bool { return true }

// Run follows the topology into Graph until ctx ends, calling OnReload and
// OnChange, and closes Ready after the first snapshot.
func (f *Feed) Run(ctx context.Context) error {
	f.Ready()
	return f.Follow(ctx, &graphSink{f: f})
}

// graphSink is the sink Run uses: the feed's own graph and callbacks.
type graphSink struct{ f *Feed }

func (g *graphSink) Sequence() uint64 { return g.f.Graph.Sequence() }

func (g *graphSink) Snapshot(seq uint64, elements []*topologypb.Element) error {
	if err := g.f.Graph.Load(seq, elements); err != nil {
		return err
	}
	if g.f.OnReload != nil {
		g.f.OnReload(seq)
	}
	select {
	case <-g.f.ready:
	default:
		close(g.f.ready)
	}
	return nil
}

func (g *graphSink) Changes(changes []*topologypb.TopologyChange) error {
	d, err := g.f.Graph.ApplyDelta(changes...)
	if err != nil {
		return err
	}
	if !d.Empty() && g.f.OnChange != nil {
		g.f.OnChange(d)
	}
	return nil
}

// Follow implements feed.Feed: it delivers the platform's topology to sink
// until ctx ends.
func (f *Feed) Follow(ctx context.Context, sink feed.Sink) error {
	log := f.Log
	if log == nil {
		log = slog.Default()
	}
	backoff := f.Backoff
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	needSnapshot := true
	for ctx.Err() == nil {
		if needSnapshot {
			if err := f.snapshot(ctx, sink); err != nil {
				log.Warn("topology snapshot failed", "error", err)
				if !wait(ctx, backoff) {
					break
				}
				continue
			}
			needSnapshot = false
		}
		err := f.watch(ctx, sink)
		if ctx.Err() != nil {
			break
		}
		if status.Code(err) == codes.OutOfRange {
			// The service cannot replay from where this graph is: start over.
			log.Info("topology change log no longer reaches this graph; taking a new snapshot")
			needSnapshot = true
			continue
		}
		log.Warn("topology watch ended", "error", err)
		if !wait(ctx, backoff) {
			break
		}
	}
	return ctx.Err()
}

// wait sleeps for d or until ctx ends, and reports whether to go on.
func wait(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// snapshot hands a full snapshot to sink.
func (f *Feed) snapshot(ctx context.Context, sink feed.Sink) error {
	stream, err := f.Client.GetSnapshot(ctx, &topologypb.GetSnapshotRequest{Layers: feedLayers})
	if err != nil {
		return err
	}
	var (
		seq      uint64
		elements []*topologypb.Element
		first    = true
	)
	for {
		r, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return errors.New("the snapshot ended without a last chunk")
		}
		if err != nil {
			return err
		}
		if first {
			seq, first = r.GetSequence(), false
		} else if r.GetSequence() != seq {
			return fmt.Errorf("the snapshot changed sequence from %d to %d", seq, r.GetSequence())
		}
		elements = append(elements, r.GetElements()...)
		if r.GetLast() {
			break
		}
	}
	return sink.Snapshot(seq, elements)
}

// watch applies changes until the stream ends. A batch the sink rejects ends
// the watch, and the feed resumes from the sink's own sequence.
func (f *Feed) watch(ctx context.Context, sink feed.Sink) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := f.Client.WatchChanges(ctx, &topologypb.WatchChangesRequest{FromSequence: sink.Sequence() + 1, Layers: feedLayers})
	if err != nil {
		return err
	}
	for {
		r, err := stream.Recv()
		if err != nil {
			return err
		}
		if err := sink.Changes(r.GetChanges()); err != nil {
			return err
		}
	}
}
