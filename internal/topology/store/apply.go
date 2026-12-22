// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

// Apply writes a batch of adapter changes in one transaction and returns the
// changes that actually changed something, each with its sequence.
//
//   - An upsert whose merged content hashes the same as the stored element is
//     a no-op: no row write, no sequence.
//   - A delete of an element that is not stored is a no-op. Otherwise it
//     removes the row, writes a tombstone and advances the sequence.
//   - Operator attribute values are merged into the element before hashing,
//     so a collector re-advertisement never clears them.
func (s *Store) Apply(ctx context.Context, changes []topology.Change) ([]*topologypb.TopologyChange, error) {
	var out []*topologypb.TopologyChange
	err := s.inTx(ctx, func(tx pgx.Tx, seq *int64) error {
		for _, c := range changes {
			kind, key, err := kindAndKey(c.Element)
			if err != nil {
				return fmt.Errorf("change: %w", err)
			}
			if key == "" {
				return fmt.Errorf("change: %s element has an empty key", kind)
			}
			var tc *topologypb.TopologyChange
			switch c.Op {
			case topologypb.ChangeOp_CHANGE_OP_UPSERT:
				tc, err = s.upsert(ctx, tx, seq, c, kind, key)
			case topologypb.ChangeOp_CHANGE_OP_DELETE:
				tc, err = s.remove(ctx, tx, seq, c, kind, key)
			default:
				err = fmt.Errorf("change for %s %q has no operation", kind, key)
			}
			if err != nil {
				return err
			}
			if tc != nil {
				out = append(out, tc)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// inTx runs f in a transaction holding the counter row lock and saves the
// sequence f leaves behind.
func (s *Store) inTx(ctx context.Context, f func(tx pgx.Tx, seq *int64) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }() // a no-op after Commit
	var seq int64
	if err := tx.QueryRow(ctx, `SELECT sequence FROM topology_meta FOR UPDATE`).Scan(&seq); err != nil {
		return fmt.Errorf("lock sequence: %w", err)
	}
	start := seq
	if err := f(tx, &seq); err != nil {
		return err
	}
	if seq != start {
		if _, err := tx.Exec(ctx, `UPDATE topology_meta SET sequence = $1`, seq); err != nil {
			return fmt.Errorf("save sequence: %w", err)
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) upsert(ctx context.Context, tx pgx.Tx, seq *int64, c topology.Change, kind, key string) (*topologypb.TopologyChange, error) {
	elem := proto.Clone(c.Element).(*topologypb.Element)
	if err := s.mergeOperatorValues(ctx, tx, kind, key, elem); err != nil {
		return nil, err
	}
	b, err := marshal.Marshal(elem)
	if err != nil {
		return nil, err
	}
	hash := hashOf(b)
	var oldHash []byte
	err = tx.QueryRow(ctx, `SELECT hash FROM topology_elements WHERE kind = $1 AND key = $2`, kind, key).Scan(&oldHash)
	switch {
	case err == nil && bytes.Equal(oldHash, hash):
		return nil, nil
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}
	*seq++
	layers := layerInts(elem.GetLayers())
	if _, err := tx.Exec(ctx, `INSERT INTO topology_elements (kind, key, layers, hash, element, updated_seq)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (kind, key) DO UPDATE SET layers = $3, hash = $4, element = $5, updated_seq = $6`,
		kind, key, layers, hash, b, *seq); err != nil {
		return nil, fmt.Errorf("write %s %q: %w", kind, key, err)
	}
	return s.logChange(ctx, tx, *seq, topologypb.ChangeOp_CHANGE_OP_UPSERT, kind, key, elem, b, c)
}

func (s *Store) remove(ctx context.Context, tx pgx.Tx, seq *int64, c topology.Change, kind, key string) (*topologypb.TopologyChange, error) {
	var b []byte
	err := tx.QueryRow(ctx, `DELETE FROM topology_elements WHERE kind = $1 AND key = $2 RETURNING element`, kind, key).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("delete %s %q: %w", kind, key, err)
	}
	var elem topologypb.Element
	if err := proto.Unmarshal(b, &elem); err != nil {
		return nil, err
	}
	*seq++
	return s.logChange(ctx, tx, *seq, topologypb.ChangeOp_CHANGE_OP_DELETE, kind, key, &elem, b, c)
}

func (s *Store) logChange(ctx context.Context, tx pgx.Tx, seq int64, op topologypb.ChangeOp, kind, key string,
	elem *topologypb.Element, b []byte, c topology.Change) (*topologypb.TopologyChange, error) {
	var observed any
	tc := &topologypb.TopologyChange{Sequence: uint64(seq), Op: op, Element: elem, Source: c.Source}
	if !c.ObservedAt.IsZero() {
		observed = c.ObservedAt
		tc.ObservedAt = timestamppb.New(c.ObservedAt)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO topology_changes (sequence, op, kind, key, layers, element, observed_at, recorded_at, source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		seq, int16(op), kind, key, layerInts(elem.GetLayers()), b, observed, s.now(), c.Source); err != nil {
		return nil, fmt.Errorf("log change %d: %w", seq, err)
	}
	return tc, nil
}

// mergeOperatorValues sets the element's attributes map from the stored
// operator values. The map belongs to the operator: adapters never set it.
func (s *Store) mergeOperatorValues(ctx context.Context, tx pgx.Tx, kind, key string, elem *topologypb.Element) error {
	if !isAttributable(kind) {
		return nil
	}
	vals, err := loadValues(ctx, tx, key)
	if err != nil {
		return err
	}
	setAttributes(elem, vals)
	return nil
}

func isAttributable(kind string) bool {
	for _, k := range attributable {
		if k == kind {
			return true
		}
	}
	return false
}

func setAttributes(e *topologypb.Element, vals map[string]*commonpb.AttributeValue) {
	if len(vals) == 0 {
		vals = nil
	}
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Node:
		k.Node.Attributes = vals
	case *topologypb.Element_BgpNode:
		k.BgpNode.Attributes = vals
	case *topologypb.Element_Prefix:
		k.Prefix.Attributes = vals
	case *topologypb.Element_Link:
		k.Link.Attributes = vals
	case *topologypb.Element_BgpPeeringLink:
		k.BgpPeeringLink.Attributes = vals
	}
}

func loadValues(ctx context.Context, tx pgx.Tx, key string) (map[string]*commonpb.AttributeValue, error) {
	rows, err := tx.Query(ctx, `SELECT attribute, value FROM operator_attribute_values WHERE element_key = $1`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*commonpb.AttributeValue{}
	for rows.Next() {
		var name string
		var b []byte
		if err := rows.Scan(&name, &b); err != nil {
			return nil, err
		}
		v := &commonpb.AttributeValue{}
		if err := proto.Unmarshal(b, v); err != nil {
			return nil, fmt.Errorf("attribute %q on %q: %w", name, key, err)
		}
		out[name] = v
	}
	return out, rows.Err()
}
