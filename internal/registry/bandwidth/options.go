// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"time"
)

// Defaults for Options.
const (
	// DefaultSweepInterval is how often the sweep runs.
	DefaultSweepInterval = 10 * time.Second
	// DefaultEventRetention is how long reservation_events rows are kept.
	DefaultEventRetention = 24 * time.Hour
	// DefaultCapacityHoldDown is how long a link's capacity must stay below
	// what is held on it before the sweep preempts to make it fit.
	DefaultCapacityHoldDown = 5 * time.Minute
	// DefaultBatchSize bounds the reservations expired and the events deleted
	// in one step of the sweep.
	DefaultBatchSize = 100
	// DefaultWatcherMaxLinks is how many distinct changed links may wait for a
	// WatchAvailable stream before it is dropped.
	DefaultWatcherMaxLinks = 4096
	// DefaultEventBuffer is how many events may wait for a WatchPreemptions
	// stream before it is dropped.
	DefaultEventBuffer = 1024
)

// Options configures the streams and the sweep. A zero field takes its
// default.
type Options struct {
	// SweepInterval is the time between sweeps.
	SweepInterval time.Duration
	// EventRetention is how long a reservation_events row is kept; the sweep
	// deletes older rows in batches.
	EventRetention time.Duration
	// CapacityHoldDown is how long a link's capacity must stay below the
	// bandwidth held on it before the sweep preempts, weakest first, until it
	// fits. A report back at or above what is held cancels it.
	CapacityHoldDown time.Duration
	// BatchSize bounds one step of the sweep: reservations expired, or events
	// deleted, in one go.
	BatchSize int
	// WatcherMaxLinks is how many distinct changed links may be waiting for
	// one WatchAvailable stream. A stream further behind is dropped; its
	// reader reconnects for a fresh snapshot.
	WatcherMaxLinks int
	// EventBuffer is how many events may wait for one WatchPreemptions stream
	// before it is dropped.
	EventBuffer int
	// AlsoSweep lists housekeeping other registry services want done on the
	// sweep's timer, such as deleting old group designations. Each runs after
	// the bandwidth steps, with the sweep's time; a failure is reported by
	// Sweep, and the others still run on the next sweep.
	AlsoSweep []func(ctx context.Context, now time.Time) error
	// Tick returns the channel the sweep waits on and a function that stops
	// it. Nil means a time.Ticker. Tests supply their own, so the sweep runs
	// without a wall clock.
	Tick func(d time.Duration) (<-chan time.Time, func())
}

func (o Options) withDefaults() Options {
	if o.SweepInterval <= 0 {
		o.SweepInterval = DefaultSweepInterval
	}
	if o.EventRetention <= 0 {
		o.EventRetention = DefaultEventRetention
	}
	if o.CapacityHoldDown <= 0 {
		o.CapacityHoldDown = DefaultCapacityHoldDown
	}
	if o.BatchSize <= 0 {
		o.BatchSize = DefaultBatchSize
	}
	if o.WatcherMaxLinks <= 0 {
		o.WatcherMaxLinks = DefaultWatcherMaxLinks
	}
	if o.EventBuffer <= 0 {
		o.EventBuffer = DefaultEventBuffer
	}
	if o.Tick == nil {
		o.Tick = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	return o
}
