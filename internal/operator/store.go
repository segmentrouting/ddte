// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package operator

import (
	"sort"
	"sync"

	commonpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/common/v1alpha1"
	operatorpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/operator/v1alpha1"
)

// valueKey identifies one operator-assigned value. Values live apart from
// collector-derived topology fields, keyed by element key, so a collector
// re-advertisement never clears them.
type valueKey struct{ element, attribute string }

// Store holds the registry, the profiles and the operator-assigned values.
// It is safe for concurrent use. Everything is in memory in this version.
type Store struct {
	mu       sync.RWMutex
	attrs    map[string]*operatorpb.AttributeDefinition
	profiles map[string]*operatorpb.ConstraintProfile
	values   map[valueKey]*commonpb.AttributeValue
}

// NewStore returns an empty Store.
func NewStore() *Store {
	return &Store{
		attrs:    map[string]*operatorpb.AttributeDefinition{},
		profiles: map[string]*operatorpb.ConstraintProfile{},
		values:   map[valueKey]*commonpb.AttributeValue{},
	}
}

// Value returns the operator-assigned value of an attribute on an element.
func (s *Store) Value(element, attribute string) (*commonpb.AttributeValue, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	v, ok := s.values[valueKey{element, attribute}]
	return v, ok
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
