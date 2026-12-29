// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package group

import "sync"

// Metrics counts what the group registry does, as plain in-process counters
// whose names are provisional until the OpenTelemetry change (roadmap 13).
type Metrics struct {
	mu sync.Mutex
	s  Snapshot
}

// Snapshot is a copy of the counters.
type Snapshot struct {
	// Granted counts designations made where there was none.
	Granted uint64
	// Takeovers counts designations taken from an agent whose lease had lapsed.
	Takeovers uint64
	// RenewalsHeld counts renewals the holder got.
	RenewalsHeld uint64
	// RenewalsLost counts renewals refused because the designation is held by
	// another agent or does not exist.
	RenewalsLost uint64
	// Pruned counts expired designations deleted by the sweep.
	Pruned uint64
}

// NewMetrics returns zeroed counters.
func NewMetrics() *Metrics { return &Metrics{} }

// Snapshot returns a copy of the counters.
func (m *Metrics) Snapshot() Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.s
}

func (m *Metrics) add(f func(*Snapshot)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(&m.s)
}
