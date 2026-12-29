// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// sweepAgent is the name recorded for changes the registry makes on its own.
const sweepAgent = "registry"

// SweepResult is what one sweep did.
type SweepResult struct {
	// Expired is the reservations released because their end_time passed.
	Expired int
	// Preempted is the reservations preempted because a link's capacity stayed
	// below what was held on it for the hold-down.
	Preempted int
	// Pruned is the reservation_events rows deleted after the retention.
	Pruned int
}

// Run serves the streams and runs the sweep until ctx ends, then ends every
// stream cleanly. It is what makes WatchAvailable and WatchPreemptions work, so
// the registry runs it beside its gRPC server.
func (s *Service) Run(ctx context.Context) error {
	emitterDone := make(chan struct{})
	go func() {
		defer close(emitterDone)
		s.hub.run(ctx)
	}()
	defer func() {
		<-emitterDone
		s.events.close()
	}()

	tick, stop := s.opts.Tick(s.opts.SweepInterval)
	defer stop()
	for {
		// A sweep at start, so a registry that was down releases what expired
		// meanwhile without waiting an interval.
		if _, err := s.Sweep(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("sweep failed; trying again at the next interval", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick:
		}
	}
}

// Sweep does one pass of the registry's housekeeping: it releases every
// reservation whose end_time has passed, preempts on links whose capacity has
// stayed below what is held for the hold-down, and deletes events older than
// the retention. Each part works in bounded batches and is safe to repeat, and
// to run beside the holders' own requests.
func (s *Service) Sweep(ctx context.Context) (SweepResult, error) {
	now := s.now()
	var res SweepResult
	var err error
	if res.Expired, err = s.expire(ctx, now); err != nil {
		return res, fmt.Errorf("expire: %w", err)
	}
	if res.Preempted, err = s.enforceHoldDown(ctx, now); err != nil {
		return res, fmt.Errorf("capacity hold-down: %w", err)
	}
	if res.Pruned, err = s.pruneEvents(ctx, now); err != nil {
		return res, fmt.Errorf("prune events: %w", err)
	}
	for _, f := range s.opts.AlsoSweep {
		if err := f(ctx, now); err != nil {
			return res, fmt.Errorf("housekeeping: %w", err)
		}
	}
	return res, nil
}

// expire releases the reservations whose end_time is at or before now, a batch
// at a time, each through the same locking as Release.
func (s *Service) expire(ctx context.Context, now time.Time) (int, error) {
	total := 0
	for {
		rs, err := s.pool.Query(ctx, `
			SELECT owner_kind, owner_key FROM reservations
			WHERE end_time <= $1 ORDER BY end_time, id LIMIT $2`, now, s.opts.BatchSize)
		if err != nil {
			return total, fmt.Errorf("find expired reservations: %w", err)
		}
		var batch []ownerKey
		for rs.Next() {
			var o ownerKey
			if err := rs.Scan(&o.Kind, &o.Key); err != nil {
				rs.Close()
				return total, err
			}
			batch = append(batch, o)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return total, err
		}
		released := 0
		for _, o := range batch {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			ok, err := s.expireOne(ctx, o, now)
			if err != nil {
				return total, err
			}
			if ok {
				released++
			}
		}
		total += released
		s.metrics.expired(released)
		// A full batch with progress may mean more; a partial one, or one that
		// released nothing (the holders released them first), is the end.
		if len(batch) < s.opts.BatchSize || released == 0 {
			return total, nil
		}
	}
}

// expireOne releases one owner's reservation if it has expired, in the same
// transaction that writes the event, and tells the watchers after the commit.
// It reports false if there was nothing to do: the holder released it first.
func (s *Service) expireOne(ctx context.Context, o ownerKey, now time.Time) (bool, error) {
	cur, err := ownerLinks(ctx, s.pool, o)
	if err != nil {
		return false, err
	}
	oc := outcome{method: "Sweep", agent: sweepAgent}
	released := false
	err = s.apply(ctx, &oc, nil, cur, func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
		oc.events, released = nil, false
		res, err := readReservation(ctx, tx, o)
		if err != nil || res == nil {
			return nil, err // gone: the holder released it
		}
		if res.end == nil || res.end.After(now) {
			return nil, nil
		}
		if exp := missing(res.links, rows); len(exp) > 0 {
			return exp, nil
		}
		ev := event{owner: o, links: sortedLinkKeys(res.links), reason: commonpb.Reason_REASON_LEASE_EXPIRED}
		if err := ev.record(ctx, tx, sweepAgent, now); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM reservations WHERE id = $1`, res.id); err != nil {
			return nil, fmt.Errorf("release the expired reservation: %w", err)
		}
		oc.events = append(oc.events, ev)
		released = true
		return nil, nil
	})
	if err != nil {
		return false, err
	}
	if released {
		s.log.Info("reservation expired", "owner", o.String())
	}
	return released, nil
}

// sortedLinkKeys returns the keys of a reservation's links in key order.
func sortedLinkKeys(links map[string]uint64) []string {
	set := make(map[string]bool, len(links))
	for k := range links {
		set[k] = true
	}
	return sortedKeys(set)
}

// enforceHoldDown looks at every link whose capacity is below what is held, or
// that has a shortfall running, and returns how many reservations it preempted.
func (s *Service) enforceHoldDown(ctx context.Context, now time.Time) (int, error) {
	rs, err := s.pool.Query(ctx, `
		SELECT l.link_key FROM links l
		WHERE l.capacity_bps IS NOT NULL
		  AND (l.oversubscribed_since IS NOT NULL
		       OR (SELECT coalesce(sum(rl.bandwidth_bps), 0) FROM reservation_links rl WHERE rl.link_key = l.link_key) > l.capacity_bps)
		ORDER BY l.link_key`)
	if err != nil {
		return 0, fmt.Errorf("find links below their holdings: %w", err)
	}
	var keys []string
	for rs.Next() {
		var k string
		if err := rs.Scan(&k); err != nil {
			rs.Close()
			return 0, err
		}
		keys = append(keys, k)
	}
	rs.Close()
	if err := rs.Err(); err != nil {
		return 0, err
	}
	total := 0
	for _, k := range keys {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, err := s.shedLink(ctx, k, now)
		if err != nil {
			return total, err
		}
		total += n
	}
	s.metrics.preempted(total)
	return total, nil
}

// shedLink applies the capacity hold-down to one link, under its lock. A link
// that fits again has its shortfall cleared; one newly short has it started;
// one that has been short for the hold-down has reservations preempted until
// it fits.
func (s *Service) shedLink(ctx context.Context, key string, now time.Time) (int, error) {
	oc := outcome{method: "Sweep", agent: sweepAgent}
	preempted := 0
	err := s.apply(ctx, &oc, nil, []string{key}, func(tx pgx.Tx, rows map[string]*linkRow) ([]string, error) {
		oc.events, preempted = nil, 0
		row := rows[key]
		if row == nil || row.capacity == nil {
			return nil, nil
		}
		held, err := loadHoldings(ctx, tx, []string{key})
		if err != nil {
			return nil, err
		}
		holds := make([]Holding, len(held[key]))
		var total uint64
		for i, h := range held[key] {
			holds[i] = h.Holding
			total += h.Bps
		}
		switch {
		case total <= *row.capacity:
			if row.since != nil {
				return nil, setShortfall(ctx, tx, key, false, now)
			}
			return nil, nil
		case row.since == nil:
			return nil, setShortfall(ctx, tx, key, true, now)
		case now.Sub(*row.since) < s.opts.CapacityHoldDown:
			return nil, nil
		}
		plan := PlanShedding(*row.capacity, holds)
		victims, err := loadVictims(ctx, tx, plan)
		if err != nil {
			return nil, err
		}
		// Record the events in the order the plan chose: weakest first.
		rank := make(map[int64]int, len(plan))
		for i, id := range plan {
			rank[id] = i
		}
		sort.Slice(victims, func(i, j int) bool { return rank[victims[i].id] < rank[victims[j].id] })
		var expand []string
		for _, v := range victims {
			expand = append(expand, missingKeys(v.links, rows)...)
		}
		if len(expand) > 0 {
			return expand, nil
		}
		if err := s.preempt(ctx, tx, victims, nil, sweepAgent, now, &oc); err != nil {
			return nil, err
		}
		preempted = len(victims)
		return nil, setShortfall(ctx, tx, key, false, now)
	})
	if err != nil {
		return 0, err
	}
	if preempted > 0 {
		s.log.Info("capacity stayed below what was held; preempted", "reservations", preempted, "hold_down", s.opts.CapacityHoldDown.String())
	}
	return preempted, nil
}

// pruneEvents deletes reservation_events rows older than the retention, a batch
// at a time.
func (s *Service) pruneEvents(ctx context.Context, now time.Time) (int, error) {
	cutoff := now.Add(-s.opts.EventRetention)
	total := 0
	for {
		tag, err := s.pool.Exec(ctx, `
			DELETE FROM reservation_events WHERE id IN (
				SELECT id FROM reservation_events WHERE created_at < $1 ORDER BY id LIMIT $2)`,
			cutoff, s.opts.BatchSize)
		if err != nil {
			return total, fmt.Errorf("delete old events: %w", err)
		}
		n := int(tag.RowsAffected())
		total += n
		s.metrics.pruned(n)
		if n < s.opts.BatchSize {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}
