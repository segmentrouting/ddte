// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package ingest reads a topology feed, runs it through an adapter and writes
// the result to the graph store.
//
// The adapter's state lives in memory, so every start reads the feed from its
// first message. The replay is applied as one batch, and only the net change
// reaches the store, which finds every element already there and writes
// nothing. A restart therefore rebuilds the same state without publishing a
// state that existed only part-way through the replay.
//
// This relies on the feed keeping the messages that define the current
// topology. A stream that discards old messages would rebuild a smaller
// topology than the store holds. Sources that go away are handled by the
// adapter's timers (Expirer), which the ingestor runs after every fetch.
package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
)

// FeedMessage is one message from the feed.
type FeedMessage struct {
	Subject string
	Data    []byte
	// Pending is how many messages are still waiting behind this one. Zero
	// means the reader has caught up with the feed.
	Pending uint64
}

// Feed delivers messages in order, from the first one.
type Feed interface {
	// Fetch returns up to limit messages, waiting at most wait for the first. It
	// returns no messages if none arrived in time.
	Fetch(ctx context.Context, limit int, wait time.Duration) ([]FeedMessage, error)
}

// Sink receives the adapter's changes. A failed write is fatal to the
// ingestor, because the adapter has already moved on.
type Sink interface {
	Apply(ctx context.Context, changes []topology.Change) ([]*topologypb.TopologyChange, error)
}

// Expirer is an adapter that tracks its sources over time, as the GoBMP
// adapter does. The ingestor calls Expire regularly so a source that was lost,
// or restarted its feed, is swept even while no messages arrive.
type Expirer interface {
	Expire(now time.Time) []topology.Change
}

// Options tune the ingestor. Zero values take the defaults.
type Options struct {
	// Now is the clock for Expire. It defaults to time.Now.
	Now func() time.Time
	// BatchSize is the most messages applied as one unit once caught up.
	BatchSize int
	// Wait is how long a fetch waits for messages.
	Wait time.Duration
}

// Ingestor connects a feed, an adapter and a sink.
type Ingestor struct {
	feed    Feed
	adapter topology.Adapter
	sink    Sink
	opts    Options
	log     *slog.Logger
	ready   chan struct{}
}

// New returns an Ingestor.
func New(feed Feed, adapter topology.Adapter, sink Sink, log *slog.Logger, opts Options) *Ingestor {
	if opts.BatchSize <= 0 {
		opts.BatchSize = 500
	}
	if opts.Wait <= 0 {
		opts.Wait = 500 * time.Millisecond
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Ingestor{feed: feed, adapter: adapter, sink: sink, opts: opts, log: log, ready: make(chan struct{})}
}

// Ready is closed once the replay of the feed's existing messages has been
// applied and written.
func (i *Ingestor) Ready() <-chan struct{} { return i.ready }

// Run reads the feed until ctx ends or something fails. A message the adapter
// rejects is logged and skipped: one bad message must not stop the topology.
// A failure to write to the store stops the ingestor, and the process should
// restart it, which rebuilds from the feed.
func (i *Ingestor) Run(ctx context.Context) error {
	if err := i.catchUp(ctx); err != nil {
		return err
	}
	close(i.ready)
	i.log.Info("topology feed caught up")
	for {
		msgs, err := i.fetch(ctx, i.opts.BatchSize)
		if err != nil {
			return err
		}
		if len(msgs) > 0 {
			changes, err := i.adapter.ApplyBatch(msgs.topology())
			if err != nil {
				i.log.Warn("topology message rejected", "error", err)
			}
			if err := i.write(ctx, changes); err != nil {
				return err
			}
		}
		if ex, ok := i.adapter.(Expirer); ok {
			if err := i.write(ctx, ex.Expire(i.opts.Now())); err != nil {
				return err
			}
		}
	}
}

// catchUp applies everything already in the feed as one batch.
func (i *Ingestor) catchUp(ctx context.Context) error {
	i.adapter.Begin()
	var total int
	for {
		msgs, err := i.fetch(ctx, i.opts.BatchSize)
		if err != nil {
			return err
		}
		for _, m := range msgs.topology() {
			if _, err := i.adapter.Apply(m); err != nil {
				i.log.Warn("topology message rejected", "topic", m.Topic, "error", err)
			}
		}
		total += len(msgs)
		// An empty fetch means nothing is waiting; otherwise the last message
		// says whether more is.
		if len(msgs) == 0 || msgs[len(msgs)-1].pending == 0 {
			break
		}
	}
	if err := i.write(ctx, i.adapter.End()); err != nil {
		return err
	}
	i.log.Info("topology replay applied", "messages", total)
	return nil
}

func (i *Ingestor) write(ctx context.Context, changes []topology.Change) error {
	if len(changes) == 0 {
		return nil
	}
	if _, err := i.sink.Apply(ctx, changes); err != nil {
		return fmt.Errorf("write topology changes: %w", err)
	}
	return nil
}

type message struct {
	topology.Message
	pending uint64
}

type messages []message

func (m messages) topology() []topology.Message {
	out := make([]topology.Message, len(m))
	for i, x := range m {
		out[i] = x.Message
	}
	return out
}

// fetch reads a batch and drops messages on subjects that are not GoBMP topics.
func (i *Ingestor) fetch(ctx context.Context, limit int) (messages, error) {
	raw, err := i.feed.Fetch(ctx, limit, i.opts.Wait)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("read topology feed: %w", err)
	}
	out := make(messages, 0, len(raw))
	for _, r := range raw {
		topic, ok := strings.CutPrefix(r.Subject, dataset.SubjectPrefix)
		if !ok {
			// Count it as read, so catch-up still sees the pending count.
			out = append(out, message{Message: topology.Message{Topic: ""}, pending: r.Pending})
			continue
		}
		out = append(out, message{Message: topology.Message{Topic: topic, Payload: r.Data}, pending: r.Pending})
	}
	return out, nil
}

// ErrNoStream is returned when the feed's stream does not exist.
var ErrNoStream = errors.New("topology feed stream not found")
