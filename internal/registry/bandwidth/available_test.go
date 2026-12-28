// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import "testing"

func TestAvailable(t *testing.T) {
	held := []Held{{Hold: 2, Bps: 30}, {Hold: 4, Bps: 20}, {Hold: 4, Bps: 10}, {Hold: 7, Bps: 5}}
	for _, tc := range []struct {
		name     string
		capacity uint64
		held     []Held
		setup    uint8
		want     uint64
	}{
		{"nothing held", 100, nil, 0, 100},
		{"nothing held, weakest priority", 100, nil, 7, 100},
		// setup 1: only hold <= 1 counts; nothing is that strong.
		{"stronger than every hold", 100, held, 1, 100},
		// setup 2: the hold-2 reservation is at an equal priority, so it counts.
		{"equal priority counts", 100, held, 2, 70},
		{"between holds", 100, held, 3, 70},
		// setup 4: both hold-4 reservations are equal and count.
		{"equal priority counts, several", 100, held, 4, 40},
		{"weaker than hold 4, not 7", 100, held, 6, 40},
		{"setup 7 counts everything", 100, held, 7, 35},
		{"exactly full", 65, held, 7, 0},
		{"one under full", 64, held, 7, 0},
		{"one over full", 66, held, 7, 1},
		{"held exceeds capacity", 10, held, 7, 0},
		{"zero capacity", 0, nil, 3, 0},
		{"zero capacity with holdings", 0, held, 7, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Available(tc.capacity, tc.held, tc.setup); got != tc.want {
				t.Errorf("Available(%d, held, %d) = %d, want %d", tc.capacity, tc.setup, got, tc.want)
			}
		})
	}
}

func TestAvailableByPriority(t *testing.T) {
	held := []Held{{Hold: 2, Bps: 30}, {Hold: 4, Bps: 30}}
	got := AvailableByPriority(100, held)
	want := [8]uint64{100, 100, 70, 70, 40, 40, 40, 40}
	if got != want {
		t.Errorf("AvailableByPriority = %v, want %v", got, want)
	}
	for p := range got {
		if got[p] != Available(100, held, uint8(p)) {
			t.Errorf("entry %d differs from Available", p)
		}
	}
}
