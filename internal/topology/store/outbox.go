// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Unpublished returns up to limit changes the bus publisher has not confirmed,
// oldest first. The change log is the outbox: the publisher sends these, then
// calls MarkPublished, and after a restart it resumes from the same place, so
// a change is published at least once and in order.
func (s *Store) Unpublished(ctx context.Context, limit int) ([]*topologypb.TopologyChange, error) {
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	return queryChanges(ctx, s.pool, `sequence > (SELECT published FROM topology_meta)`, limit)
}

// MarkPublished records that every change up to and including seq reached the
// bus. It never moves backwards and refuses a sequence the store has not
// assigned.
func (s *Store) MarkPublished(ctx context.Context, seq uint64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE topology_meta SET published = GREATEST(published, $1) WHERE sequence >= $1`, int64(seq))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAhead
	}
	return nil
}

// Prune removes change-log entries recorded before cutoff, but never one the
// publisher has not confirmed. It returns how many it removed. A consumer that
// then asks for a removed sequence gets ErrTooOld.
func (s *Store) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var removed int64
	err := s.inTx(ctx, func(tx pgx.Tx, _ *int64) error {
		tag, err := tx.Exec(ctx, `DELETE FROM topology_changes WHERE recorded_at < $1 AND sequence <= (SELECT published FROM topology_meta)`, cutoff)
		if err != nil {
			return err
		}
		removed = tag.RowsAffected()
		_, err = tx.Exec(ctx, `UPDATE topology_meta SET oldest_retained = COALESCE((SELECT min(sequence) FROM topology_changes), sequence + 1)`)
		return err
	})
	return removed, err
}
