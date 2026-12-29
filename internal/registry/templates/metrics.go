// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package templates

import "sync"

// Metrics counts what the template service does, as plain in-process
// counters whose names are provisional until the OpenTelemetry change
// (roadmap 13).
type Metrics struct {
	mu sync.Mutex
	s  Snapshot
}

// Snapshot is a copy of the counters.
type Snapshot struct {
	TemplatesSet     uint64 // intent templates created
	TemplatesDeleted uint64
	ColorsSet        uint64 // color entries created or replaced
	ColorsDeleted    uint64
	Watchers         int64  // WatchTemplates streams connected now
	MessagesSent     uint64 // WatchTemplates messages
}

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
