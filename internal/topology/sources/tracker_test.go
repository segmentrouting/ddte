// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"slices"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func at(d time.Duration) time.Time { return t0.Add(d) }

func expireKeys(tr *Tracker[string], now time.Time) []string {
	got := tr.Expire(now)
	if got == nil {
		return []string{}
	}
	return got
}

func TestElementLastsWhileOneSourceHoldsIt(t *testing.T) {
	tr := New[string](Options{})
	tr.Hold("a", "link1")
	tr.Hold("b", "link1")
	if gone := tr.Release("a", "link1"); gone {
		t.Fatal("link1 still held by b but reported gone")
	}
	if gone := tr.Release("b", "link1"); !gone {
		t.Fatal("link1 held by no one but not reported gone")
	}
	if tr.Held("link1") != 0 {
		t.Fatal("link1 still held")
	}
}

func TestUnknownSourceIsIgnored(t *testing.T) {
	tr := New[string](Options{})
	tr.Hold("", "x")
	if tr.Held("x") != 0 {
		t.Fatal("the empty source holds nothing")
	}
	if !tr.Release("", "x") {
		t.Fatal("a key nobody holds is gone")
	}
	tr.Up("", t0)
	tr.Down("", t0)
}

func TestLostSourceKeepsItsKeysForTheHoldDown(t *testing.T) {
	tr := New[string](Options{HoldDown: 30 * time.Second})
	tr.Hold("a", "n1")
	tr.Hold("a", "n2")
	tr.Hold("b", "n2")
	tr.Down("a", t0)

	if got := expireKeys(tr, at(29*time.Second)); len(got) != 0 {
		t.Fatalf("before the hold-down ends, %v went", got)
	}
	// After it, n1 (held only by a) goes; n2 stays, b holds it.
	if got := expireKeys(tr, at(30*time.Second)); !slices.Equal(got, []string{"n1"}) {
		t.Fatalf("at the hold-down, %v went, want [n1]", got)
	}
	if tr.Held("n2") != 1 {
		t.Fatalf("n2 held by %d, want 1", tr.Held("n2"))
	}
}

func TestSourceThatReturnsInTheHoldDownIsSwept(t *testing.T) {
	tr := New[string](Options{HoldDown: 30 * time.Second, SweepWindow: 5 * time.Minute})
	tr.Up("a", t0)
	for _, k := range []string{"n1", "n2", "n3"} {
		tr.Hold("a", k)
	}
	tr.Down("a", at(time.Minute))
	tr.Up("a", at(time.Minute+10*time.Second)) // back inside the hold-down

	// It sends n1 and n2 again, not n3.
	tr.Hold("a", "n1")
	tr.Hold("a", "n2")

	if got := expireKeys(tr, at(time.Minute+time.Minute)); len(got) != 0 {
		t.Fatalf("the hold-down must not end for a source that returned; %v went", got)
	}
	if got := expireKeys(tr, at(time.Minute+10*time.Second+5*time.Minute)); !slices.Equal(got, []string{"n3"}) {
		t.Fatalf("after the sweep window %v went, want [n3]", got)
	}
	if tr.Held("n1") != 1 || tr.Held("n2") != 1 {
		t.Fatal("what the source sent again must stay")
	}
}

func TestFeedRestartWithoutADownMarksAndSweeps(t *testing.T) {
	// A BMP session restart shows as a second peer-up with no peer-down.
	tr := New[string](Options{SweepWindow: time.Minute})
	tr.Up("a", t0)
	tr.Hold("a", "n1")
	tr.Hold("a", "n2")
	tr.Up("a", at(time.Hour))
	tr.Hold("a", "n1")
	if got := expireKeys(tr, at(time.Hour+time.Minute)); !slices.Equal(got, []string{"n2"}) {
		t.Fatalf("%v went, want [n2]", got)
	}
}

func TestFirstUpMarksNothing(t *testing.T) {
	// Records can arrive before the session's peer-up when a feed is replayed
	// out of order; the first Up must not sweep them.
	tr := New[string](Options{SweepWindow: time.Minute})
	tr.Hold("a", "n1")
	tr.Up("a", t0)
	if got := expireKeys(tr, at(time.Hour)); len(got) != 0 {
		t.Fatalf("%v went", got)
	}
}

func TestSweepDoesNotRemoveWhatAnotherSourceHolds(t *testing.T) {
	tr := New[string](Options{SweepWindow: time.Minute})
	tr.Up("a", t0)
	tr.Up("b", t0)
	tr.Hold("a", "n1")
	tr.Hold("b", "n1")
	tr.Up("a", at(time.Second)) // a restarts and never sends n1 again
	if got := expireKeys(tr, at(2*time.Minute)); len(got) != 0 {
		t.Fatalf("%v went while b holds it", got)
	}
	if tr.Held("n1") != 1 {
		t.Fatalf("n1 held by %d, want b only", tr.Held("n1"))
	}
}

func TestRecordFromALostSourceMeansItIsUp(t *testing.T) {
	tr := New[string](Options{HoldDown: 30 * time.Second})
	tr.Hold("a", "n1")
	tr.Down("a", t0)
	tr.Hold("a", "n2") // sent while the hold-down runs
	if got := expireKeys(tr, at(time.Hour)); len(got) != 0 {
		t.Fatalf("%v went for a source that is sending", got)
	}
}

func TestSecondSweepRestartsTheWindow(t *testing.T) {
	tr := New[string](Options{SweepWindow: time.Minute})
	tr.Up("a", t0)
	tr.Hold("a", "n1")
	tr.Up("a", at(10*time.Second))
	tr.Up("a", at(50*time.Second)) // restarts again before the first window ends
	if got := expireKeys(tr, at(70*time.Second)); len(got) != 0 {
		t.Fatalf("%v went before the restarted window ended", got)
	}
	if got := expireKeys(tr, at(110*time.Second)); !slices.Equal(got, []string{"n1"}) {
		t.Fatalf("%v went, want [n1]", got)
	}
}

func TestExpireOrderIsStable(t *testing.T) {
	tr := New[string](Options{HoldDown: time.Second})
	for _, k := range []string{"c", "a", "b"} {
		tr.Hold("s", k)
	}
	tr.Down("s", t0)
	if got := expireKeys(tr, at(time.Second)); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("got %v", got)
	}
}
