// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/common/v1alpha1"
	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
	"github.com/segmentrouting/dsdn/internal/topology"
)

// Assignment is one operator-assigned attribute value.
type Assignment struct {
	ElementKey string
	Attribute  string
	Value      *commonpb.AttributeValue
}

// SetValues stores operator attribute values and returns how many assignments
// landed on an element that exists (applied) and how many are held for one
// that does not (pending), plus the changes it made to existing elements.
//
// A value is kept whether or not its element exists, so a value set early
// takes effect when the element arrives (Apply merges it). The change for an
// existing element is an ordinary upsert whose hash covers the merged element.
// A key that names more than one attributable element is applied to each.
func (s *Store) SetValues(ctx context.Context, as []Assignment) (applied, pending uint32, changes []*topologypb.TopologyChange, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx, seq *int64) error {
		perKey := map[string]uint32{}
		var keys []string
		for _, a := range as {
			b, err := marshal.Marshal(a.Value)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO operator_attribute_values (element_key, attribute, value) VALUES ($1, $2, $3)
				ON CONFLICT (element_key, attribute) DO UPDATE SET value = $3`, a.ElementKey, a.Attribute, b); err != nil {
				return fmt.Errorf("store value: %w", err)
			}
			if perKey[a.ElementKey] == 0 {
				keys = append(keys, a.ElementKey)
			}
			perKey[a.ElementKey]++
		}
		for _, key := range keys {
			n, err := s.remerge(ctx, tx, seq, key, &changes)
			if err != nil {
				return err
			}
			if n > 0 {
				applied += perKey[key]
			} else {
				pending += perKey[key]
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, nil, err
	}
	return applied, pending, changes, nil
}

// remerge re-merges the operator values into every stored attributable element
// with this key, writing a change for each whose hash moved. It returns how
// many elements exist for the key.
func (s *Store) remerge(ctx context.Context, tx pgx.Tx, seq *int64, key string, out *[]*topologypb.TopologyChange) (int, error) {
	vals, err := loadValues(ctx, tx, key)
	if err != nil {
		return 0, err
	}
	found := 0
	for _, kind := range attributable {
		var b, oldHash []byte
		err := tx.QueryRow(ctx, `SELECT element, hash FROM topology_elements WHERE kind = $1 AND key = $2`, kind, key).Scan(&b, &oldHash)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, err
		}
		found++
		var elem topologypb.Element
		if err := proto.Unmarshal(b, &elem); err != nil {
			return 0, err
		}
		setAttributes(&elem, vals)
		nb, err := marshal.Marshal(&elem)
		if err != nil {
			return 0, err
		}
		hash := hashOf(nb)
		if string(hash) == string(oldHash) {
			continue
		}
		*seq++
		if _, err := tx.Exec(ctx, `UPDATE topology_elements SET hash = $3, element = $4, updated_seq = $5 WHERE kind = $1 AND key = $2`,
			kind, key, hash, nb, *seq); err != nil {
			return 0, err
		}
		tc, err := s.logChange(ctx, tx, *seq, topologypb.ChangeOp_CHANGE_OP_UPSERT, kind, key, &elem, nb, topology.Change{Source: "operator"})
		if err != nil {
			return 0, err
		}
		*out = append(*out, tc)
	}
	return found, nil
}
