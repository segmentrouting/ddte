// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Snapshot streams the current elements in the given layers (all layers if
// none are given) in chunks of at most chunkSize, ordered by kind then key.
// Every call to fn carries the same sequence, the one the snapshot is
// consistent with, and the last call has last = true (an empty store gets one
// empty chunk). A consumer applies changes from sequence + 1.
func (s *Store) Snapshot(ctx context.Context, layers []topologypb.Layer, chunkSize int,
	fn func(sequence uint64, elements []*topologypb.Element, last bool) error) error {
	if chunkSize <= 0 {
		return fmt.Errorf("chunk size must be positive")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // read-only; nothing to commit
	var seq int64
	if err := tx.QueryRow(ctx, `SELECT sequence FROM topology_meta`).Scan(&seq); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT element FROM topology_elements WHERE $1::smallint[] = '{}' OR layers && $1::smallint[] ORDER BY kind, key`, layerInts(layers))
	if err != nil {
		return err
	}
	defer rows.Close()
	var chunk []*topologypb.Element
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return err
		}
		e := &topologypb.Element{}
		if err := proto.Unmarshal(b, e); err != nil {
			return err
		}
		chunk = append(chunk, e)
		if len(chunk) == chunkSize {
			if err := fn(uint64(seq), chunk, false); err != nil {
				return err
			}
			chunk = nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return fn(uint64(seq), chunk, true)
}

// Changes returns up to limit changes with sequence >= first, in order,
// restricted to the given layers (all if none). first is inclusive: a
// consumer that holds a snapshot at sequence N asks for first = N + 1.
//
// It also returns next, the sequence to ask for after this batch. With a layer
// filter the returned changes can skip sequences, so a consumer must continue
// from next, not from the last change it saw: when fewer than limit changes
// matched, every sequence up to the latest has been looked at.
//
// It returns ErrTooOld if the retention window has removed first, and ErrAhead
// if first is beyond the next sequence the store will assign.
func (s *Store) Changes(ctx context.Context, first uint64, layers []topologypb.Layer, limit int) (changes []*topologypb.TopologyChange, next uint64, err error) {
	if limit <= 0 {
		return nil, 0, fmt.Errorf("limit must be positive")
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }() // read-only; nothing to commit
	var seq, oldest int64
	if err := tx.QueryRow(ctx, `SELECT sequence, oldest_retained FROM topology_meta`).Scan(&seq, &oldest); err != nil {
		return nil, 0, err
	}
	if first == 0 {
		first = 1
	}
	switch {
	case int64(first) < oldest:
		return nil, 0, ErrTooOld
	case int64(first) > seq+1:
		return nil, 0, ErrAhead
	}
	changes, err = queryChanges(ctx, tx, `sequence >= $1 AND ($2::smallint[] = '{}' OR layers && $2::smallint[])`, limit, int64(first), layerInts(layers))
	if err != nil {
		return nil, 0, err
	}
	if len(changes) == limit {
		return changes, changes[len(changes)-1].Sequence + 1, nil
	}
	return changes, uint64(seq) + 1, nil
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// queryChanges runs a SELECT over the change log. where uses $1.. for args; the
// limit is bound after them.
func queryChanges(ctx context.Context, q querier, where string, limit int, args ...any) ([]*topologypb.TopologyChange, error) {
	rows, err := q.Query(ctx, fmt.Sprintf(`SELECT sequence, op, element, observed_at, source FROM topology_changes WHERE %s ORDER BY sequence LIMIT $%d`,
		where, len(args)+1), append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*topologypb.TopologyChange
	for rows.Next() {
		var (
			seq      int64
			op       int16
			b        []byte
			observed *time.Time
			source   string
		)
		if err := rows.Scan(&seq, &op, &b, &observed, &source); err != nil {
			return nil, err
		}
		e := &topologypb.Element{}
		if err := proto.Unmarshal(b, e); err != nil {
			return nil, err
		}
		tc := &topologypb.TopologyChange{Sequence: uint64(seq), Op: topologypb.ChangeOp(op), Element: e, Source: source}
		if observed != nil {
			tc.ObservedAt = timestamppb.New(*observed)
		}
		out = append(out, tc)
	}
	return out, rows.Err()
}
