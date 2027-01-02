// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// errSuperseded is what a feed's sink returns after the builder has moved on
// to another feed: the old feed is being stopped and must not write.
var errSuperseded = errors.New("this topology feed is no longer the active one")

// TopologyBuilder owns the agent's graph. It runs one feed at a time, from an
// ordered list, and is the feed's sink: it loads snapshots, applies changes,
// numbers them when the feed has no numbers of its own, and tells the agent
// (OnReload, OnChange) what happened. It also owns the topology epoch, which
// it renews at start and whenever the active feed changes, and readiness: the
// agent is ready once the first feed has delivered a snapshot.
type TopologyBuilder struct {
	// Graph is the graph the builder fills.
	Graph *graph.Graph
	// Epoch is renewed when the active feed changes; the service stamps it on
	// every result and poll answer.
	Epoch *Epoch
	// Feeds are the sources in priority order. The first is active at start. An
	// agent with none starts, and stays not ready.
	Feeds []feed.Feed
	// OnReload is called after a snapshot replaced the graph, with the
	// sequence the graph now has: everything derived from the old one is stale.
	OnReload func(sequence uint64)
	// OnChange is called after a batch of changes that altered the graph.
	OnChange func(graph.Delta)
	Log      *slog.Logger

	once    sync.Once
	ready   chan struct{}
	gen     atomic.Uint64 // the active feed's generation; 0 before a feed starts
	apply   sync.Mutex    // one snapshot or batch at a time
	mu      sync.Mutex
	active  int // index into Feeds, -1 for none
	switchC chan int
}

func (b *TopologyBuilder) init() {
	b.once.Do(func() {
		b.ready = make(chan struct{})
		b.switchC = make(chan int, 1)
		b.active = -1
		if b.Epoch == nil {
			b.Epoch = NewEpoch()
		}
		if len(b.Feeds) > 0 {
			b.active = 0
		}
		if b.Log == nil {
			b.Log = slog.Default()
		}
	})
}

// Ready is closed once a feed has delivered its first snapshot. It stays
// closed when the active feed changes: the agent goes on answering from the
// graph it has until the new feed's snapshot replaces it, and that replacement
// rechecks every path.
func (b *TopologyBuilder) Ready() <-chan struct{} {
	b.init()
	return b.ready
}

// Active is the name of the feed in use, or "" when there is none.
func (b *TopologyBuilder) Active() string {
	b.init()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.active < 0 {
		return ""
	}
	return b.Feeds[b.active].Name()
}

// Frozen says why the topology is held and not followed, or "" when it is
// followed: the active feed has no live source, so the agent keeps the graph it
// has, unchanged, and refuses new path computations (see feed.Freezer).
func (b *TopologyBuilder) Frozen() string {
	b.init()
	b.mu.Lock()
	var f feed.Feed
	if b.active >= 0 {
		f = b.Feeds[b.active]
	}
	b.mu.Unlock()
	if fz, ok := f.(feed.Freezer); ok {
		if since, frozen := fz.Frozen(); frozen {
			return "no topology source; frozen since " + since.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

// Waiting says what the builder is waiting for, or "" when it is ready: the
// topology, and from which feed. A frozen topology is not ready either, and
// says why.
func (b *TopologyBuilder) Waiting() string {
	b.init()
	select {
	case <-b.ready:
		if fz := b.Frozen(); fz != "" {
			return "topology (feed: " + b.Active() + ": " + fz + ")"
		}
		return ""
	default:
	}
	if name := b.Active(); name != "" {
		b.mu.Lock()
		f := b.Feeds[b.active]
		b.mu.Unlock()
		if d, ok := f.(feed.Detailer); ok {
			if detail := d.Detail(); detail != "" {
				return "topology (feed: " + name + ": " + detail + ")"
			}
		}
		return "topology (feed: " + name + ")"
	}
	return "topology (no topology feed is configured)"
}

// Activate switches to the feed called name: the epoch is renewed at once,
// since the new feed's sequence numbers mean something else, and the old feed
// is stopped. The new feed's first snapshot replaces the graph and rechecks
// every path. Activating the active feed does nothing.
func (b *TopologyBuilder) Activate(name string) error {
	b.init()
	for i, f := range b.Feeds {
		if f.Name() != name {
			continue
		}
		b.mu.Lock()
		same := b.active == i
		b.mu.Unlock()
		if same {
			return nil
		}
		select {
		case b.switchC <- i:
		default:
			// A switch is already waiting: the newest request wins.
			select {
			case <-b.switchC:
			default:
			}
			b.switchC <- i
		}
		return nil
	}
	return fmt.Errorf("no topology feed called %q", name)
}

// Run follows the active feed until ctx ends. A feed that returns an error
// ends Run with it: a feed recovers from what it can.
func (b *TopologyBuilder) Run(ctx context.Context) error {
	b.init()
	if len(b.Feeds) == 0 {
		b.Log.Warn("no topology feed is configured: the agent is not ready and stays so")
		<-ctx.Done()
		return ctx.Err()
	}
	for {
		b.mu.Lock()
		i := b.active
		b.mu.Unlock()
		f := b.Feeds[i]
		gen := b.gen.Add(1)
		b.Log.Info("following a topology feed", "feed", f.Name())
		fctx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- f.Follow(fctx, &binding{b: b, gen: gen, sequenced: f.Sequenced()}) }()
		select {
		case err := <-done:
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("topology feed %s: %w", f.Name(), err)
		case next := <-b.switchC:
			cancel()
			b.reap(done)
			b.gen.Add(1) // anything the old feed still holds is now refused
			b.mu.Lock()
			b.active = next
			b.mu.Unlock()
			b.Epoch.Renew()
			b.Log.Info("the active topology feed changed", "feed", b.Feeds[next].Name())
		case <-ctx.Done():
			cancel()
			b.reap(done)
			return ctx.Err()
		}
	}
}

// binding is the sink one feed gets. Its generation says which run of the
// builder it belongs to.
type binding struct {
	b         *TopologyBuilder
	gen       uint64
	sequenced bool
}

func (s *binding) Sequence() uint64 { return s.b.Graph.Sequence() }

func (s *binding) Snapshot(seq uint64, elements []*topologypb.Element) error {
	b := s.b
	b.apply.Lock()
	defer b.apply.Unlock()
	if b.gen.Load() != s.gen {
		return errSuperseded
	}
	if !s.sequenced {
		// A feed with no sequence gets the agent's own, continuing from the
		// graph's so it never goes backwards.
		seq = b.Graph.Sequence() + 1
	}
	if err := b.Graph.Load(seq, elements); err != nil {
		return err
	}
	if b.OnReload != nil {
		b.OnReload(seq)
	}
	select {
	case <-b.ready:
	default:
		close(b.ready)
	}
	return nil
}

func (s *binding) Changes(changes []*topologypb.TopologyChange) error {
	b := s.b
	b.apply.Lock()
	defer b.apply.Unlock()
	if b.gen.Load() != s.gen {
		return errSuperseded
	}
	if !s.sequenced {
		next := b.Graph.Sequence()
		for _, c := range changes {
			next++
			c.Sequence = next
		}
	}
	d, err := b.Graph.ApplyDelta(changes...)
	if err != nil {
		return err
	}
	if !d.Empty() && b.OnChange != nil {
		b.OnChange(d)
	}
	return nil
}

// reap waits for a stopped feed's Follow to return. It was cancelled, so what
// it returns is only worth a debug line.
func (b *TopologyBuilder) reap(done <-chan error) {
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		b.Log.Debug("a stopped topology feed returned", "error", err)
	}
}
