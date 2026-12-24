// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package operator

import (
	"context"
	"sort"
	"sync"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// valueKey identifies one operator-assigned value. Values live apart from
// collector-derived topology fields, keyed by element key, so a collector
// re-advertisement never clears them.
type valueKey struct{ element, attribute string }

// Store holds the registry, the intent templates and the operator-assigned values.
// It is safe for concurrent use. Everything is in memory in this version.
type Store struct {
	mu              sync.RWMutex
	attrs           map[string]*operatorpb.AttributeDefinition
	intentTemplates map[string]*registrypb.IntentTemplate
	values          map[valueKey]*commonpb.AttributeValue
}

// NewStore returns an empty Store.
func NewStore() *Store {
	return &Store{
		attrs:           map[string]*operatorpb.AttributeDefinition{},
		intentTemplates: map[string]*registrypb.IntentTemplate{},
		values:          map[valueKey]*commonpb.AttributeValue{},
	}
}

// SetValues implements ValueSink in memory. The Store knows no topology
// elements, so every value is pending.
func (s *Store) SetValues(_ context.Context, as []Assignment) (applied, pending uint32, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range as {
		s.values[valueKey{a.ElementKey, a.Attribute}] = a.Value
	}
	return 0, uint32(len(as)), nil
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
