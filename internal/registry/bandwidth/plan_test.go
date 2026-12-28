// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

func capOf(n uint64) *uint64 { return &n }

// h builds a holding created minutes after t0.
func h(id int64, hold uint8, bps uint64, minutes int) Holding {
	return Holding{ID: id, Hold: hold, Bps: bps, Created: t0.Add(time.Duration(minutes) * time.Minute)}
}

func TestPlanAdmission(t *testing.T) {
	for _, tc := range []struct {
		name         string
		setup        uint8
		links        []LinkState
		wantVictims  []int64
		wantShort    map[string]Shortfall // by link key
		wantAdmitted bool
	}{
		{
			name: "fits with room to spare", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 50, 0)}, Want: 50}},
			wantAdmitted: true,
		},
		{
			name: "fits exactly", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 60, 0)}, Want: 40}},
			wantAdmitted: true,
		},
		{
			name: "one over, equal priority is not preemptible", setup: 3,
			links:     []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 60, 0)}, Want: 41}},
			wantShort: map[string]Shortfall{"a": {Key: "a", Want: 41, Available: 40, Reason: ReasonCapacity}},
		},
		{
			name: "preempts the weaker one", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 60, 0), h(2, 5, 40, 1)}, Want: 30}},
			wantVictims:  []int64{2},
			wantAdmitted: true,
		},
		{
			name: "weakest hold priority first", setup: 1,
			links: []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{
				h(1, 4, 40, 5), h(2, 6, 40, 0), h(3, 5, 20, 9)}, Want: 40}},
			// 100 held, need to free 40: the hold-6 one (40) is enough.
			wantVictims: []int64{2}, wantAdmitted: true,
		},
		{
			name: "newest first among equal hold priorities", setup: 1,
			links: []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{
				h(1, 5, 50, 0), h(2, 5, 50, 10)}, Want: 50}},
			wantVictims: []int64{2}, wantAdmitted: true,
		},
		{
			name: "equal creation time, higher ID first", setup: 1,
			links: []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{
				h(7, 5, 50, 0), h(8, 5, 50, 0)}, Want: 50}},
			wantVictims: []int64{8}, wantAdmitted: true,
		},
		{
			name: "takes several, weakest first", setup: 1,
			links: []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{
				h(1, 3, 30, 0), h(2, 6, 30, 1), h(3, 5, 30, 2)}, Want: 60}},
			// 90 held, free 50: hold 6 (30), then hold 5 (30).
			wantVictims: []int64{2, 3}, wantAdmitted: true,
		},
		{
			name: "no capacity reported", setup: 0,
			links:     []LinkState{{Key: "a", Capacity: nil, Want: 1}},
			wantShort: map[string]Shortfall{"a": {Key: "a", Want: 1, Reason: ReasonNoCapacity}},
		},
		{
			name: "zero capacity is not unlimited", setup: 0,
			links:     []LinkState{{Key: "a", Capacity: capOf(0), Want: 1}},
			wantShort: map[string]Shortfall{"a": {Key: "a", Want: 1, Reason: ReasonCapacity}},
		},
		{
			name: "oversubscribed link refuses new bandwidth even if weaker holders could go", setup: 0,
			links:     []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 5, 150, 0)}, Want: 10}},
			wantShort: map[string]Shortfall{"a": {Key: "a", Want: 10, Available: 100, Reason: ReasonOversubscribed}},
		},
		{
			name: "oversubscribed link refuses a larger amount", setup: 3,
			links:     []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 90, 0)}, Own: 20, Want: 30}},
			wantShort: map[string]Shortfall{"a": {Key: "a", Want: 30, Available: 10, Reason: ReasonOversubscribed}},
		},
		{
			name: "a smaller amount on an oversubscribed link succeeds", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 90, 0)}, Own: 30, Want: 20}},
			wantAdmitted: true,
		},
		{
			name: "an unchanged amount needs no admission", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: nil, Own: 30, Want: 30}},
			wantAdmitted: true,
		},
		{
			name: "own amount is replaced, not added", setup: 3,
			links:        []LinkState{{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 3, 40, 0)}, Own: 50, Want: 60}},
			wantAdmitted: true,
		},
		{
			// Link a could be satisfied by preempting 1, but link b holds an
			// equal-priority reservation, so the request is refused and 1 stays.
			name: "all or none: preemptible on one link, not on the other", setup: 3,
			links: []LinkState{
				{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 5, 100, 0)}, Want: 50},
				{Key: "b", Capacity: capOf(100), Others: []Holding{h(2, 3, 100, 0)}, Want: 50},
			},
			wantShort: map[string]Shortfall{"b": {Key: "b", Want: 50, Available: 0, Reason: ReasonCapacity}},
		},
		{
			name: "every short link is named", setup: 3,
			links: []LinkState{
				{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 2, 90, 0)}, Want: 50},
				{Key: "b", Capacity: nil, Want: 5},
				{Key: "c", Capacity: capOf(100), Want: 50},
				{Key: "d", Capacity: capOf(10), Others: []Holding{h(2, 3, 5, 0)}, Want: 6},
			},
			wantShort: map[string]Shortfall{
				"a": {Key: "a", Want: 50, Available: 10, Reason: ReasonCapacity},
				"b": {Key: "b", Want: 5, Reason: ReasonNoCapacity},
				"d": {Key: "d", Want: 6, Available: 5, Reason: ReasonCapacity},
			},
		},
		{
			// 1 spans both links. Freeing it for link a also frees link b, so
			// the plan does not also preempt 2.
			name: "a victim chosen for one link is gone on the next", setup: 1,
			links: []LinkState{
				{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 6, 100, 0)}, Want: 100},
				{Key: "b", Capacity: capOf(100), Others: []Holding{h(1, 6, 60, 0), h(2, 5, 40, 1)}, Want: 100},
			},
			wantVictims: []int64{1, 2}, wantAdmitted: true,
		},
		{
			name: "a victim for link a leaves link b with enough room", setup: 1,
			links: []LinkState{
				{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 6, 100, 0)}, Want: 100},
				{Key: "b", Capacity: capOf(100), Others: []Holding{h(1, 6, 60, 0), h(2, 5, 30, 1)}, Want: 70},
			},
			wantVictims: []int64{1}, wantAdmitted: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := PlanAdmission(tc.setup, tc.links)
			if p.Admitted() != tc.wantAdmitted {
				t.Fatalf("admitted = %v, want %v (shortfalls %+v)", p.Admitted(), tc.wantAdmitted, p.Shortfalls)
			}
			if !slices.Equal(p.Victims, tc.wantVictims) {
				t.Errorf("victims = %v, want %v", p.Victims, tc.wantVictims)
			}
			if len(p.Shortfalls) != len(tc.wantShort) {
				t.Fatalf("shortfalls = %+v, want %+v", p.Shortfalls, tc.wantShort)
			}
			for _, s := range p.Shortfalls {
				if want, ok := tc.wantShort[s.Key]; !ok || want != s {
					t.Errorf("shortfall %+v, want %+v", s, want)
				}
			}
			if !p.Admitted() && len(p.Victims) > 0 {
				t.Error("a refused request preempted something")
			}
		})
	}
}

// After the victims are removed, every link of an admitted request fits.
func TestPlanAdmissionLeavesRoom(t *testing.T) {
	links := []LinkState{
		{Key: "a", Capacity: capOf(100), Others: []Holding{h(1, 6, 50, 0), h(2, 4, 30, 1), h(3, 2, 20, 2)}, Want: 60},
		{Key: "b", Capacity: capOf(100), Others: []Holding{h(2, 4, 30, 1), h(4, 7, 70, 3)}, Want: 90},
	}
	p := PlanAdmission(1, links)
	if !p.Admitted() {
		t.Fatalf("refused: %+v", p.Shortfalls)
	}
	gone := map[int64]bool{}
	for _, v := range p.Victims {
		gone[v] = true
	}
	for _, l := range links {
		held := l.Want
		for _, o := range l.Others {
			if !gone[o.ID] {
				held += o.Bps
			}
		}
		if held > *l.Capacity {
			t.Errorf("link %s holds %d of %d after the plan", l.Key, held, *l.Capacity)
		}
	}
}
