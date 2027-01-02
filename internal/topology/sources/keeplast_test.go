// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"testing"
	"time"
)

func newKeepLast(t *testing.T) *rig {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)}
	tr, err := New[string, string](Config[string]{
		Kinds:   []Kind{{Name: "sl"}},
		Sources: []SourceConfig{{"a", "sl"}, {"b", "sl"}},
		Equal:   func(x, y string) bool { return x == y },
		Now:     clk.now, KeepLast: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clk: clk, tr: tr}
	r.a, _ = tr.Source("a")
	r.b, _ = tr.Source("b")
	return r
}

// A source's elements go after its hold-down only while another is live.
func TestKeepLastRemovesALostSourceWhileAnotherIsLive(t *testing.T) {
	r := newKeepLast(t)
	r.load(r.a, "x", "1", "onlya", "1")
	r.load(r.b, "x", "1")
	r.tr.Lost(r.a)
	r.clk.advance(DefaultHoldDown)
	if got := render(r.tr.Advance()); got != "removed onlya=1" {
		t.Errorf("changes %q", got)
	}
	if _, frozen := r.tr.Frozen(); frozen {
		t.Error("frozen while b is live")
	}
	if r.tr.State(r.a) != Expired {
		t.Errorf("a is %v", r.tr.State(r.a))
	}
}

// The last live source's elements stay, and the tracker says it is frozen,
// since when; nothing changes however long it lasts.
func TestKeepLastHoldsTheLastSourcesElements(t *testing.T) {
	r := newKeepLast(t)
	r.load(r.a, "x", "1", "onlya", "1")
	r.load(r.b, "x", "1", "onlyb", "1")
	r.tr.Lost(r.a)
	r.clk.advance(DefaultHoldDown)
	r.tr.Advance() // a expires: b is live
	r.tr.Lost(r.b)
	if _, frozen := r.tr.Frozen(); frozen {
		t.Error("frozen before b's hold-down passed")
	}
	if got := render(r.tr.Advance()); got != "" {
		t.Errorf("changes inside the hold-down: %q", got)
	}
	r.clk.advance(DefaultHoldDown)
	lostAt := r.clk.t.Add(-DefaultHoldDown)
	if got := render(r.tr.Advance()); got != "" {
		t.Errorf("the last source's elements were removed: %q", got)
	}
	since, frozen := r.tr.Frozen()
	if !frozen || !since.Equal(lostAt.Add(DefaultHoldDown)) {
		t.Errorf("frozen %v since %v", frozen, since)
	}
	r.clk.advance(24 * time.Hour)
	if got := render(r.tr.Advance()); got != "" {
		t.Errorf("changes after a day: %q", got)
	}
	if r.tr.State(r.b) != Lost || r.tr.Counters().Expiries != 1 {
		t.Errorf("b is %v after %d expiries", r.tr.State(r.b), r.tr.Counters().Expiries)
	}
	r.want("x", "1", "onlyb", "1")
}

// The source that returns ends the freeze, and sweeps what it no longer holds
// at its End; until then the graph is the frozen one.
func TestKeepLastEndsAtTheReturningSourcesEnd(t *testing.T) {
	r := newKeepLast(t)
	r.load(r.a, "x", "1", "gone", "1")
	r.tr.Lost(r.a)
	r.clk.advance(DefaultHoldDown)
	r.tr.Advance()
	if _, frozen := r.tr.Frozen(); !frozen {
		t.Fatal("not frozen")
	}
	r.tr.Start(r.a)
	r.tr.Put(r.a, "x", "1")
	if _, frozen := r.tr.Frozen(); frozen {
		t.Error("still frozen with a source back")
	}
	r.want("x", "1", "gone", "1") // nothing is removed before the End
	if got := render(r.tr.End(r.a)); got != "removed gone=1" {
		t.Errorf("the sweep %q", got)
	}
	r.want("x", "1")
}

// Without KeepLast a lost source's elements go at the hold-down, as before.
func TestWithoutKeepLastTheLastSourceIsRemoved(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1")
	r.tr.Lost(r.a)
	r.clk.advance(DefaultHoldDown)
	if got := render(r.tr.Advance()); got != "removed x=1" {
		t.Errorf("changes %q", got)
	}
	if _, frozen := r.tr.Frozen(); frozen {
		t.Error("frozen without KeepLast")
	}
}
