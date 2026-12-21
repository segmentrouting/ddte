// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package replay publishes a recorded GoBMP dataset onto a message bus, on the
// subjects GoBMP itself uses, so a consumer cannot tell a replay from a live
// feed. It knows nothing about NATS: the bus and the clock are interfaces, so
// tests run without a network and without real time.
package replay

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/segmentrouting/ddte/internal/dataset"
)

// Publisher sends one message to a subject and returns once the bus has
// accepted it. Returning only after acceptance is what keeps a replay from
// outrunning a consumer.
type Publisher interface {
	Publish(ctx context.Context, subject string, data []byte) error
}

// Clock is the replay's only source of time.
type Clock interface {
	Now() time.Time
	// Sleep waits for d or until ctx ends, whichever comes first.
	Sleep(ctx context.Context, d time.Duration) error
}

// Options control a replay.
type Options struct {
	// Dir holds the dataset's gobmp.parsed.<topic>.jsonl files.
	Dir string
	// Rate is the most messages published per second. Zero means as fast as
	// the bus accepts them.
	Rate float64
	// Loops is how many times to publish the whole dataset. Zero means until
	// the context ends.
	Loops int
	// Restamp replaces each message's timestamp with the time it is published.
	// Otherwise timestamps stay as recorded.
	Restamp bool
	// Scenario, if set, is played after the first pass of the dataset.
	Scenario *Scenario
}

// Replayer publishes a dataset.
type Replayer struct {
	pub   Publisher
	clock Clock
	opts  Options
}

// New returns a Replayer.
func New(pub Publisher, clock Clock, opts Options) *Replayer {
	return &Replayer{pub: pub, clock: clock, opts: opts}
}

// Run publishes the dataset, then the scenario, as Options says. It returns
// nil when it has finished, or the context's error if stopped first.
func (r *Replayer) Run(ctx context.Context) error {
	if r.opts.Rate < 0 {
		return fmt.Errorf("rate %v is negative", r.opts.Rate)
	}
	for loop := 0; r.opts.Loops == 0 || loop < r.opts.Loops; loop++ {
		if err := r.publishDataset(ctx); err != nil {
			return err
		}
		if loop == 0 && r.opts.Scenario != nil {
			if err := r.playScenario(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// publishDataset publishes every topic file in the dataset's own topic order,
// and each file in its own order.
func (r *Replayer) publishDataset(ctx context.Context) error {
	for _, t := range dataset.Topics() {
		path := filepath.Join(r.opts.Dir, dataset.FileName(t.Name))
		err := dataset.EachMessage(path, func(line []byte) error {
			return r.publish(ctx, t.Name, line)
		})
		if err != nil {
			return fmt.Errorf("replaying topic %s: %w", t.Name, err)
		}
	}
	return nil
}

// publish applies the options to one message and sends it.
func (r *Replayer) publish(ctx context.Context, topic string, msg []byte) error {
	if r.opts.Restamp {
		var err error
		stamp := r.clock.Now().UTC().Format(time.RFC3339Nano)
		if msg, err = dataset.SetStringField(msg, "timestamp", stamp); err != nil {
			return err
		}
	}
	if err := r.pace(ctx); err != nil {
		return err
	}
	if err := r.pub.Publish(ctx, dataset.Subject(topic), msg); err != nil {
		return fmt.Errorf("publishing to %s: %w", dataset.Subject(topic), err)
	}
	return nil
}

// pace waits so that messages go out no faster than Options.Rate.
func (r *Replayer) pace(ctx context.Context) error {
	if r.opts.Rate == 0 {
		return ctx.Err()
	}
	return r.clock.Sleep(ctx, time.Duration(float64(time.Second)/r.opts.Rate))
}
