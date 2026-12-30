// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

type rig struct {
	t       *testing.T
	clk     *clock
	tr      *Tracker[string, string]
	a, b, p Source
}

// newRig has two Service Layer sources, a and b, and a platform source p. The
// Service Layer kind outranks the platform's.
func newRig(t *testing.T, kinds ...Kind) *rig {
	t.Helper()
	if kinds == nil {
		kinds = []Kind{{Name: "sl"}, {Name: "platform"}}
	}
	clk := &clock{t: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)}
	tr, err := New[string, string](Config[string]{
		Kinds:   kinds,
		Sources: []SourceConfig{{"a", "sl"}, {"b", "sl"}, {"p", "platform"}},
		Equal:   func(x, y string) bool { return x == y },
		Now:     clk.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, clk: clk, tr: tr}
	r.a, _ = tr.Source("a")
	r.b, _ = tr.Source("b")
	r.p, _ = tr.Source("p")
	return r
}

// load gives a source a complete snapshot: Start, the entries, End.
func (r *rig) load(s Source, kv ...string) []Change[string, string] {
	r.tr.Start(s)
	for i := 0; i < len(kv); i += 2 {
		r.tr.Put(s, kv[i], kv[i+1])
	}
	return r.tr.End(s)
}

func render(cs []Change[string, string]) string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%s %s=%s", c.Kind, c.Key, c.Value))
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

func (r *rig) want(kv ...string) {
	r.t.Helper()
	want := map[string]string{}
	for i := 0; i < len(kv); i += 2 {
		want[kv[i]] = kv[i+1]
	}
	got := map[string]string{}
	r.tr.Each(func(k, v string) { got[k] = v })
	if fmt.Sprint(got) != fmt.Sprint(want) {
		r.t.Fatalf("winners = %v, want %v", got, want)
	}
	if r.tr.Len() != len(want) {
		r.t.Fatalf("Len = %d, want %d", r.tr.Len(), len(want))
	}
}

func (r *rig) changes(got []Change[string, string], want string) {
	r.t.Helper()
	if g := render(got); g != want {
		r.t.Fatalf("changes = %q, want %q", g, want)
	}
}

func TestPutAndDeleteApplyAtOnce(t *testing.T) {
	r := newRig(t)
	r.changes(r.tr.Put(r.a, "k", "1"), "added k=1") // outside any dump
	r.changes(r.tr.Put(r.a, "k", "2"), "updated k=2")
	r.changes(r.tr.Put(r.a, "k", "2"), "") // unchanged re-send
	r.tr.Start(r.a)
	r.changes(r.tr.Put(r.a, "j", "1"), "added j=1") // during a dump
	r.changes(r.tr.Delete(r.a, "k"), "removed k=2")
	r.changes(r.tr.Delete(r.a, "k"), "") // not held: a no-op
	r.changes(r.tr.Delete(r.b, "j"), "") // another source's: a no-op
	r.want("j", "1")
}

func TestEndSweepsWhatWasNotResent(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1", "z", "1")
	r.tr.Start(r.a)
	r.changes(r.tr.Put(r.a, "x", "1"), "") // re-sent, unchanged
	r.changes(r.tr.Put(r.a, "y", "2"), "updated y=2")
	r.want("x", "1", "y", "2", "z", "1") // nothing goes before End
	r.changes(r.tr.End(r.a), "removed z=1")
	r.want("x", "1", "y", "2")
	if c := r.tr.Counters(); c.Swept != 1 {
		t.Fatalf("swept = %d", c.Swept)
	}
	r.changes(r.tr.End(r.a), "") // an End with no Start does nothing
	r.want("x", "1", "y", "2")
}

func TestSweepIsPerSource(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.load(r.b, "x", "1", "y", "1")
	r.changes(r.load(r.a, "x", "1"), "") // b still holds y
	r.want("x", "1", "y", "1")
	r.changes(r.load(r.b, "x", "1"), "removed y=1") // now nobody does
	r.want("x", "1")
}

func TestStartWithoutEndRestartsTheMark(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.tr.Start(r.a)
	r.tr.Put(r.a, "x", "1")
	r.tr.Start(r.a) // the first dump never ended: mark everything again
	r.tr.Put(r.a, "y", "1")
	r.changes(r.tr.End(r.a), "removed x=1") // x was re-sent only before the restart
	r.want("y", "1")
}

func TestASourceLostMidDumpIsNotSwept(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.tr.Start(r.a)
	r.tr.Put(r.a, "x", "1")
	r.tr.Lost(r.a)
	r.want("x", "1", "y", "1") // y was not re-sent, and is not swept
	r.clk.advance(DefaultHoldDown - time.Second)
	r.changes(r.tr.Advance(), "")
	r.want("x", "1", "y", "1")
	// It returns inside the hold-down with a complete dump: now y goes.
	r.changes(r.load(r.a, "x", "1"), "removed y=1")
	// A source lost mid-dump, whose hold-down passes, loses everything.
	r.tr.Start(r.a)
	r.tr.Lost(r.a)
	r.clk.advance(DefaultHoldDown)
	r.changes(r.tr.Advance(), "removed x=1")
}

func TestHoldDown(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1")
	r.tr.Lost(r.a)
	if r.tr.State(r.a) != Lost {
		t.Fatal("not lost")
	}
	r.clk.advance(DefaultHoldDown - time.Nanosecond)
	r.changes(r.tr.Advance(), "")
	r.want("x", "1")
	r.clk.advance(time.Nanosecond)
	r.changes(r.tr.Advance(), "removed x=1")
	if r.tr.State(r.a) != Expired || r.tr.Held(r.a) != 0 {
		t.Fatalf("state %v, held %d", r.tr.State(r.a), r.tr.Held(r.a))
	}
	if c := r.tr.Counters(); c.Expiries != 1 {
		t.Fatalf("expiries = %d", c.Expiries)
	}
	r.changes(r.tr.Advance(), "") // it expires once
	if c := r.tr.Counters(); c.Expiries != 1 {
		t.Fatalf("expiries = %d", c.Expiries)
	}
}

func TestHoldDownPerKindAndFirstLostTimeCounts(t *testing.T) {
	r := newRig(t, Kind{Name: "sl", HoldDown: 5 * time.Second}, Kind{Name: "platform", HoldDown: time.Minute})
	r.load(r.a, "x", "1")
	r.load(r.p, "y", "1")
	r.tr.Lost(r.a)
	r.tr.Lost(r.p)
	r.clk.advance(3 * time.Second)
	r.tr.Lost(r.a) // already lost: the clock keeps running from the first time
	r.clk.advance(2 * time.Second)
	r.changes(r.tr.Advance(), "removed x=1")
	r.want("y", "1")
	r.clk.advance(55 * time.Second)
	r.changes(r.tr.Advance(), "removed y=1")
}

func TestReturnInsideTheHoldDownIsARefresh(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.tr.Lost(r.a)
	r.clk.advance(10 * time.Second)
	r.tr.Start(r.a) // back
	if r.tr.State(r.a) != Up {
		t.Fatal("not up")
	}
	// Nothing flaps while the dump runs, including the entries not yet re-sent.
	r.want("x", "1", "y", "1")
	r.changes(r.tr.Put(r.a, "x", "1"), "")
	r.clk.advance(time.Hour)
	r.changes(r.tr.Advance(), "") // up: nothing expires
	r.changes(r.tr.End(r.a), "removed y=1")
	r.want("x", "1")
	if c := r.tr.Counters(); c.Expiries != 0 {
		t.Fatal("a refresh counted as an expiry")
	}
}

func TestReturnAfterTheHoldDownComesBackEmpty(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1")
	r.tr.Lost(r.a)
	r.clk.advance(time.Minute)
	r.tr.Advance()
	r.changes(r.load(r.a, "x", "1"), "") // x was removed by the expiry; this is no refresh
	r.want("x", "1")
}

func TestTwoSourcesOneStopped(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.load(r.b, "x", "1", "y", "1")
	r.tr.Lost(r.a)
	r.clk.advance(time.Hour)
	r.changes(r.tr.Advance(), "") // a expired, b holds all of it
	r.want("x", "1", "y", "1")
}

func TestARestartedSourceRemovesAnEntryOnlyIfTheOtherLacksItToo(t *testing.T) {
	r := newRig(t)
	r.load(r.a, "x", "1", "y", "1")
	r.load(r.b, "x", "1", "y", "1")
	r.tr.Lost(r.a)
	r.load(r.a, "x", "1") // back inside the hold-down; its snapshot lacks y
	r.want("x", "1", "y", "1")
	r.changes(r.load(r.b, "x", "1"), "removed y=1") // b lacks it too now
	r.want("x", "1")
}

func TestWhenTheWinnerDropsAKeyTheNextHolderWinsIfItDiffers(t *testing.T) {
	r := newRig(t)
	r.tr.Put(r.a, "k", "from-a")
	r.tr.Put(r.p, "k", "from-p")
	r.want("k", "from-a")
	r.changes(r.tr.Delete(r.a, "k"), "updated k=from-p")
	// With identical values, dropping the winner is no change.
	r.tr.Put(r.a, "k", "from-p")
	r.changes(r.tr.Delete(r.a, "k"), "")
	r.want("k", "from-p")
	r.changes(r.tr.Delete(r.p, "k"), "removed k=from-p")
}

func TestPriorityRecencyAndTies(t *testing.T) {
	cases := []struct {
		name  string
		steps func(r *rig)
		want  string
	}{
		{"the higher kind wins, whatever the order", func(r *rig) {
			r.tr.Put(r.a, "k", "sl")
			r.clk.advance(time.Second)
			r.tr.Put(r.p, "k", "platform") // newer, lower priority
		}, "sl"},
		{"the higher kind wins when it comes later", func(r *rig) {
			r.tr.Put(r.p, "k", "platform")
			r.clk.advance(time.Second)
			r.tr.Put(r.a, "k", "sl")
		}, "sl"},
		{"within a kind the most recent change wins", func(r *rig) {
			r.tr.Put(r.a, "k", "a")
			r.clk.advance(time.Second)
			r.tr.Put(r.b, "k", "b")
		}, "b"},
		{"and the earlier one again once it changes the value", func(r *rig) {
			r.tr.Put(r.b, "k", "b")
			r.clk.advance(time.Second)
			r.tr.Put(r.a, "k", "a")
		}, "a"},
		{"at the same instant the earlier source in the configuration wins", func(r *rig) {
			r.tr.Put(r.b, "k", "b")
			r.tr.Put(r.a, "k", "a")
		}, "a"},
		{"re-sending an unchanged value is not a newer update", func(r *rig) {
			r.tr.Put(r.a, "k", "a")
			r.clk.advance(time.Second)
			r.tr.Put(r.b, "k", "b")
			r.clk.advance(time.Second)
			r.load(r.a, "k", "a") // a refreshes after a reconnect
		}, "b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			tc.steps(r)
			if v, _ := r.tr.Get("k"); v != tc.want {
				t.Fatalf("winner = %q, want %q", v, tc.want)
			}
		})
	}
}

func TestDisagreementsAreCountedWhenTheyStart(t *testing.T) {
	r := newRig(t)
	r.tr.Put(r.a, "k", "1")
	r.tr.Put(r.b, "k", "1") // identical: no disagreement, no change
	if c := r.tr.Counters(); c.Disagreements != 0 || c.Changes != 1 {
		t.Fatalf("counters %+v", c)
	}
	r.tr.Put(r.b, "k", "2")
	r.tr.Put(r.b, "k", "3") // still disagreeing: not counted again
	r.tr.Put(r.a, "k", "4")
	if c := r.tr.Counters(); c.Disagreements != 1 {
		t.Fatalf("disagreements = %d", c.Disagreements)
	}
	r.tr.Put(r.b, "k", "4") // agree again
	r.tr.Put(r.b, "k", "5") // a new disagreement
	if c := r.tr.Counters(); c.Disagreements != 2 {
		t.Fatalf("disagreements = %d", c.Disagreements)
	}
	r.tr.Delete(r.b, "k") // one holder left: no disagreement
	r.tr.Put(r.p, "k", "6")
	if c := r.tr.Counters(); c.Disagreements != 3 {
		t.Fatalf("disagreements = %d", c.Disagreements)
	}
}

func TestIdenticalValuesFromTwoSourcesAreOneChange(t *testing.T) {
	r := newRig(t)
	r.changes(r.tr.Put(r.a, "k", "1"), "added k=1")
	r.changes(r.tr.Put(r.b, "k", "1"), "")
	r.changes(r.tr.Put(r.p, "k", "1"), "")
}

func TestLastEnd(t *testing.T) {
	r := newRig(t)
	if _, ok := r.tr.LastEnd(r.a); ok {
		t.Fatal("an End before any")
	}
	r.clk.advance(time.Second)
	r.load(r.a)
	if at, ok := r.tr.LastEnd(r.a); !ok || !at.Equal(r.clk.t) {
		t.Fatalf("last End %v %v", at, ok)
	}
}

func TestConfigErrors(t *testing.T) {
	eq := func(a, b string) bool { return a == b }
	now := func() time.Time { return time.Time{} }
	good := Config[string]{Kinds: []Kind{{Name: "k"}}, Sources: []SourceConfig{{"s", "k"}}, Equal: eq, Now: now}
	if _, err := New[string, string](good); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Config[string]){
		"no equal":       func(c *Config[string]) { c.Equal = nil },
		"no clock":       func(c *Config[string]) { c.Now = nil },
		"unknown kind":   func(c *Config[string]) { c.Sources = []SourceConfig{{"s", "x"}} },
		"duplicate kind": func(c *Config[string]) { c.Kinds = []Kind{{Name: "k"}, {Name: "k"}} },
		"duplicate name": func(c *Config[string]) { c.Sources = []SourceConfig{{"s", "k"}, {"s", "k"}} },
		"negative hold":  func(c *Config[string]) { c.Kinds = []Kind{{Name: "k", HoldDown: -1}} },
	} {
		c := good
		mut(&c)
		if _, err := New[string, string](c); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestSourcesExpiringTogetherReportEachKeyOnce(t *testing.T) {
	r := newRig(t)
	r.tr.Put(r.a, "k", "a")
	r.clk.advance(time.Second)
	r.tr.Put(r.b, "k", "b") // b wins, a is behind it
	r.tr.Lost(r.a)
	r.tr.Lost(r.b)
	r.clk.advance(DefaultHoldDown)
	r.changes(r.tr.Advance(), "removed k=b")
}
