// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"reflect"
	"testing"
	"time"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

func TestPlanShedding(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	h := func(id int64, hold uint8, bps uint64, age int) Holding {
		return Holding{ID: id, Hold: hold, Bps: bps, Created: t0.Add(time.Duration(age) * time.Second)}
	}
	tests := []struct {
		name     string
		capacity uint64
		holds    []Holding
		want     []int64
	}{
		{"fits already", 100, []Holding{h(1, 3, 60, 0), h(2, 5, 40, 1)}, nil},
		{"nothing held", 0, nil, nil},
		{"weakest first", 70, []Holding{h(1, 1, 40, 0), h(2, 6, 40, 1), h(3, 4, 20, 2)}, []int64{2}},
		{"newest first among equals", 60, []Holding{h(1, 5, 40, 0), h(2, 5, 40, 5), h(3, 5, 40, 3)}, []int64{2, 3}},
		{"higher id breaks a tie in time", 40, []Holding{h(1, 5, 40, 0), h(2, 5, 40, 0)}, []int64{2}},
		{"stops as soon as it fits", 90, []Holding{h(1, 2, 50, 0), h(2, 7, 30, 1), h(3, 7, 30, 2)}, []int64{3}},
		{"takes the strongest if it must", 0, []Holding{h(1, 0, 50, 0)}, []int64{1}},
		{"several, weakest priority before newer", 30, []Holding{h(1, 6, 30, 0), h(2, 3, 30, 9), h(3, 3, 30, 8)}, []int64{1, 2}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := PlanShedding(tc.capacity, tc.holds)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("PlanShedding(%d) = %v, want %v", tc.capacity, got, tc.want)
			}
		})
	}
}

func link(key string, avail uint64) *registrypb.LinkAvailability {
	return &registrypb.LinkAvailability{LinkKey: key, CapacityBps: 100, AvailableBps: []uint64{avail}}
}

func newTestWatcher(limit int) *watcher {
	return &watcher{max: limit, wake: make(chan struct{}, 1), pending: map[string]*registrypb.LinkAvailability{}}
}

func TestWatcherSendsTheSnapshotFirstThenTheLatestValueOfEachChangedLink(t *testing.T) {
	w := newTestWatcher(10)
	w.initial = &registrypb.WatchAvailableResponse{Version: 1, Snapshot: true, Links: []*registrypb.LinkAvailability{link("a", 100)}}
	if msg, dropped := w.take(); dropped || !msg.GetSnapshot() || msg.GetVersion() != 1 {
		t.Fatalf("first message = %v, dropped %v; want the snapshot", msg, dropped)
	}
	if msg, _ := w.take(); msg != nil {
		t.Fatalf("a message with nothing changed: %v", msg)
	}
	// Three changes before the stream reads: a is changed twice, b once.
	w.offer(2, []*registrypb.LinkAvailability{link("a", 90)})
	w.offer(3, []*registrypb.LinkAvailability{link("b", 80), link("a", 70)})
	msg, dropped := w.take()
	if dropped || msg.GetSnapshot() || msg.GetVersion() != 3 || len(msg.GetLinks()) != 2 {
		t.Fatalf("message = %v, dropped %v; want one message, version 3, two links", msg, dropped)
	}
	if a := msg.GetLinks()[0]; a.GetLinkKey() != "a" || a.GetAvailableBps()[0] != 70 {
		t.Errorf("link a = %v, want its latest value 70", a)
	}
	if b := msg.GetLinks()[1]; b.GetLinkKey() != "b" {
		t.Errorf("links out of key order: %v", msg.GetLinks())
	}
}

func TestWatcherCoalescesBeforeItDropsAnyone(t *testing.T) {
	w := newTestWatcher(2)
	// The same two links change many times: the buffer holds two entries, never more.
	for v := uint64(1); v <= 100; v++ {
		if !w.offer(v, []*registrypb.LinkAvailability{link("a", v), link("b", v)}) {
			t.Fatalf("dropped at version %d although only two distinct links changed", v)
		}
	}
	msg, _ := w.take()
	if len(msg.GetLinks()) != 2 || msg.GetLinks()[0].GetAvailableBps()[0] != 100 {
		t.Fatalf("message = %v, want two links at their latest value", msg)
	}
}

func TestWatcherIsDroppedWhenTooManyDistinctLinksWait(t *testing.T) {
	w := newTestWatcher(2)
	if !w.offer(1, []*registrypb.LinkAvailability{link("a", 1), link("b", 1)}) {
		t.Fatal("dropped at the bound")
	}
	if w.offer(2, []*registrypb.LinkAvailability{link("c", 1)}) {
		t.Fatal("not dropped with three distinct links waiting and a bound of two")
	}
	if msg, dropped := w.take(); msg != nil || !dropped {
		t.Errorf("take after the drop = %v, %v; want nothing and dropped", msg, dropped)
	}
	// A dropped watcher is counted once: later offers report no new drop and
	// store nothing.
	if !w.offer(3, []*registrypb.LinkAvailability{link("a", 2)}) {
		t.Error("a dropped watcher was reported dropped again")
	}
	if len(w.pending) != 0 {
		t.Error("a dropped watcher accepted a change")
	}
	select {
	case <-w.wake:
	default:
		t.Error("the stream was not woken to notice the drop")
	}
}

func TestEventSubDropsInsteadOfGrowing(t *testing.T) {
	b := newEventBus(3)
	sub, err := b.subscribe()
	if err != nil {
		t.Fatal(err)
	}
	ev := func(k string) event {
		return event{owner: ownerKey{Kind: "path_class", Key: k}, links: []string{"l"}}
	}
	if d := b.publish([]event{ev("a"), ev("b"), ev("c")}); d != 0 {
		t.Fatalf("dropped %d subscribers at the bound", d)
	}
	if d := b.publish([]event{ev("d")}); d != 1 {
		t.Fatalf("dropped %d subscribers past the bound, want 1", d)
	}
	if msgs, dropped := sub.take(); len(msgs) != 0 || !dropped {
		t.Errorf("take = %d messages, dropped %v; want none and dropped", len(msgs), dropped)
	}
	// A new subscriber after the drop gets only what comes next.
	sub2, _ := b.subscribe()
	b.publish([]event{ev("e")})
	if msgs, dropped := sub2.take(); dropped || len(msgs) != 1 {
		t.Errorf("new subscriber got %d messages, dropped %v; want 1", len(msgs), dropped)
	}
	b.close()
	if _, err := b.subscribe(); err == nil {
		t.Error("subscribed to a closed bus")
	}
}
