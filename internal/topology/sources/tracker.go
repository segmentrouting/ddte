// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"errors"
	"fmt"
	"time"
)

// DefaultHoldDown is how long a lost source keeps its elements when its kind
// sets no hold-down of its own.
const DefaultHoldDown = 30 * time.Second

// Kind is a kind of source, such as a Service Layer router or the platform's
// feed. Kinds are listed in priority order in Config.
type Kind struct {
	Name string
	// HoldDown is how long a lost source of this kind keeps its elements.
	// Zero means DefaultHoldDown.
	HoldDown time.Duration
}

// SourceConfig names one source and says what kind it is. Sources are listed
// in configuration order, which breaks ties between sources of one kind.
type SourceConfig struct {
	Name string
	Kind string
}

// Config configures a Tracker.
type Config[V any] struct {
	// Kinds in priority order: where sources of different kinds hold different
	// values for one key, the earliest kind wins.
	Kinds   []Kind
	Sources []SourceConfig
	// Equal says whether two values are the same. The tracker needs it to tell
	// an unchanged re-send from a change, and the owner's values may hold
	// slices, which == cannot compare.
	Equal func(a, b V) bool
	// Now is the clock. Recency between sources and hold-downs use it.
	Now func() time.Time
	// KeepLast holds a lost source's elements, past its hold-down, for as long
	// as no other source is live (up, and past its first End). The elements
	// then go only when some source is live to say what the network is: a
	// feed outage is not evidence that the network is empty. See Frozen.
	KeepLast bool
}

// Source identifies a source to a Tracker. Get one with Tracker.Source.
type Source int

// ChangeKind says what happened to a key's winning value.
type ChangeKind int

// The kinds of change.
const (
	// Added: the key had no value and now has one.
	Added ChangeKind = iota + 1
	// Updated: the key's winning value is now a different one.
	Updated
	// Removed: no source holds the key any more.
	Removed
)

// String names a kind of change.
func (k ChangeKind) String() string {
	switch k {
	case Added:
		return "added"
	case Updated:
		return "updated"
	case Removed:
		return "removed"
	}
	return "unknown"
}

// Change is a change to the winning value of one key. Value is the new value
// for Added and Updated, and the last one for Removed.
type Change[K comparable, V any] struct {
	Kind  ChangeKind
	Key   K
	Value V
}

// State is where a source stands.
type State int

// The states of a source.
const (
	// Up: the source has not been lost since it was last heard from.
	Up State = iota
	// Lost: the session dropped and the hold-down has not passed. The source's
	// elements are still held.
	Lost
	// Expired: the hold-down passed and the source's elements were dropped.
	Expired
)

// String names a state.
func (s State) String() string {
	switch s {
	case Up:
		return "up"
	case Lost:
		return "lost"
	case Expired:
		return "expired"
	}
	return "unknown"
}

// Counters count what a Tracker has done, for the owner to export. They are
// plain values, read with Counters.
type Counters struct {
	// Changes is the number of changes reported.
	Changes uint64
	// Disagreements is the number of times two sources came to hold different
	// values for a key. It counts a disagreement when it starts, not on every
	// update while it lasts.
	Disagreements uint64
	// Swept is the number of entries removed from a source by an End.
	Swept uint64
	// Expiries is the number of lost sources whose hold-down passed.
	Expiries uint64
}

type entry[V any] struct {
	val V
	// at is when the source last changed the value. Re-sending the same value
	// does not change it, so a source that refreshes after a reconnect does
	// not win over a source that changed the value since.
	at    time.Time
	stale bool // marked by Start, not re-sent since
}

type source[K comparable, V any] struct {
	name     string
	kind     int // index into Config.Kinds; lower is higher priority
	holdDown time.Duration
	entries  map[K]entry[V]
	marking  bool // Start seen, End not yet
	state    State
	lostAt   time.Time
	lastEnd  time.Time
	ended    bool
}

// Tracker holds the entries of every source and works out each key's winning
// value. The zero value is not usable; use New.
type Tracker[K comparable, V any] struct {
	equal    func(a, b V) bool
	now      func() time.Time
	sources  []*source[K, V]
	byName   map[string]Source
	winners  map[K]V
	disputed map[K]struct{}
	counters Counters
	keepLast bool
}

// New returns a Tracker, or an error if the configuration is not usable.
func New[K comparable, V any](cfg Config[V]) (*Tracker[K, V], error) {
	if cfg.Equal == nil || cfg.Now == nil {
		return nil, errors.New("sources: Equal and Now are required")
	}
	kinds := map[string]int{}
	for i, k := range cfg.Kinds {
		if k.Name == "" {
			return nil, errors.New("sources: a kind has no name")
		}
		if _, dup := kinds[k.Name]; dup {
			return nil, fmt.Errorf("sources: kind %q is listed twice", k.Name)
		}
		if k.HoldDown < 0 {
			return nil, fmt.Errorf("sources: kind %q has a negative hold-down", k.Name)
		}
		kinds[k.Name] = i
	}
	t := &Tracker[K, V]{equal: cfg.Equal, now: cfg.Now, byName: map[string]Source{}, winners: map[K]V{}, disputed: map[K]struct{}{}, keepLast: cfg.KeepLast}
	for i, s := range cfg.Sources {
		ki, ok := kinds[s.Kind]
		if !ok {
			return nil, fmt.Errorf("sources: source %q has unknown kind %q", s.Name, s.Kind)
		}
		if _, dup := t.byName[s.Name]; dup || s.Name == "" {
			return nil, fmt.Errorf("sources: source name %q is empty or listed twice", s.Name)
		}
		hd := cfg.Kinds[ki].HoldDown
		if hd == 0 {
			hd = DefaultHoldDown
		}
		t.sources = append(t.sources, &source[K, V]{name: s.Name, kind: ki, holdDown: hd, entries: map[K]entry[V]{}})
		t.byName[s.Name] = Source(i)
	}
	return t, nil
}

// Source returns the handle of the source with that name.
func (t *Tracker[K, V]) Source(name string) (Source, bool) {
	s, ok := t.byName[name]
	return s, ok
}

// Start begins a source's dump: everything it holds is marked, and what it
// does not send again before End is removed then. A Start while the previous
// one has no End marks everything again. A Start from a lost source is the
// source returning.
func (t *Tracker[K, V]) Start(s Source) {
	src := t.sources[s]
	t.heardFrom(src)
	for k, e := range src.entries {
		e.stale = true
		src.entries[k] = e
	}
	src.marking = true
}

// Put sets the source's value for a key, at once, during a dump or after it.
// It returns what changed in the winning values.
func (t *Tracker[K, V]) Put(s Source, k K, v V) []Change[K, V] {
	src := t.sources[s]
	t.heardFrom(src)
	old, had := src.entries[k]
	e := entry[V]{val: v, at: old.at}
	switch {
	case !had:
		e.at = t.now()
	case !t.equal(old.val, v):
		e.at = t.now()
	default:
		e.val = old.val // unchanged: keep what is held
	}
	src.entries[k] = e
	return t.settle(nil, k)
}

// Delete removes the source's value for a key, at once. Deleting what the
// source does not hold is a no-op.
func (t *Tracker[K, V]) Delete(s Source, k K) []Change[K, V] {
	src := t.sources[s]
	t.heardFrom(src)
	if _, had := src.entries[k]; !had {
		return nil
	}
	delete(src.entries, k)
	return t.settle(nil, k)
}

// End finishes a source's dump and removes what it did not send again since
// its Start. An End with no Start does nothing.
func (t *Tracker[K, V]) End(s Source) []Change[K, V] {
	src := t.sources[s]
	t.heardFrom(src)
	if !src.marking {
		return nil
	}
	src.marking = false
	src.lastEnd, src.ended = t.now(), true
	var gone []K
	for k, e := range src.entries {
		if e.stale {
			gone = append(gone, k)
		}
	}
	for _, k := range gone {
		delete(src.entries, k)
	}
	t.counters.Swept += uint64(len(gone))
	var out []Change[K, V]
	for _, k := range gone {
		out = t.settle(out, k)
	}
	return out
}

// Lost says the source's session dropped. The source keeps its elements until
// its hold-down passes (see Advance). A dump in progress is abandoned without
// a sweep: the source keeps what it held before it began. Lost on a source
// already lost keeps the first time.
func (t *Tracker[K, V]) Lost(s Source) {
	src := t.sources[s]
	if src.state != Up {
		return
	}
	src.state, src.lostAt = Lost, t.now()
	src.marking = false
	for k, e := range src.entries {
		if e.stale {
			e.stale = false
			src.entries[k] = e
		}
	}
}

// Advance expires the hold-down of every lost source whose time has passed,
// by the clock, dropping its elements. The owner calls it when it likes; a
// hold-down that has passed is honoured at the next call.
func (t *Tracker[K, V]) Advance() []Change[K, V] {
	now := t.now()
	// Drop every expired source's entries first and settle each key once, so
	// two sources expiring together do not report a key twice.
	seen := map[K]struct{}{}
	var keys []K
	// With KeepLast, a source that expires needs another one to be live, or
	// nothing would be left to say what the network is.
	live := !t.keepLast || t.anyLive()
	for _, src := range t.sources {
		if src.state != Lost || now.Sub(src.lostAt) < src.holdDown || !live {
			continue
		}
		src.state = Expired
		t.counters.Expiries++
		for k := range src.entries {
			if _, dup := seen[k]; !dup {
				seen[k] = struct{}{}
				keys = append(keys, k)
			}
		}
		src.entries = map[K]entry[V]{}
	}
	var out []Change[K, V]
	for _, k := range keys {
		out = t.settle(out, k)
	}
	return out
}

// anyLive reports whether some source is up and has finished a dump, and is
// not in the middle of another.
func (t *Tracker[K, V]) anyLive() bool {
	for _, src := range t.sources {
		if src.state == Up && src.ended && !src.marking {
			return true
		}
	}
	return false
}

// Frozen reports, for a Tracker with KeepLast, whether its elements are being
// held past a hold-down because no source is live: some source is lost with
// its hold-down passed, and none is up with a finished dump. since is when
// that began, the moment the last such hold-down passed. A source that returns
// ends it; what it does not send again goes at its End.
func (t *Tracker[K, V]) Frozen() (since time.Time, frozen bool) {
	if !t.keepLast || t.anyLive() {
		return time.Time{}, false
	}
	now := t.now()
	for _, src := range t.sources {
		if src.state != Lost {
			continue
		}
		if at := src.lostAt.Add(src.holdDown); !now.Before(at) {
			frozen = true
			if at.After(since) {
				since = at
			}
		}
	}
	return since, frozen
}

// heardFrom marks a source that was lost as up again: it is talking. Its
// hold-down stops running; if it expired, it comes back empty.
func (t *Tracker[K, V]) heardFrom(src *source[K, V]) { src.state = Up }

// settle works out a key's winning value again and appends a change to out if
// it differs from the one held.
func (t *Tracker[K, V]) settle(out []Change[K, V], k K) []Change[K, V] {
	var best, first entry[V]
	bestKind, n := 0, 0
	disagree := false
	for _, src := range t.sources {
		e, ok := src.entries[k]
		if !ok {
			continue
		}
		if n == 0 {
			best, first, bestKind = e, e, src.kind
		} else {
			if !disagree && !t.equal(first.val, e.val) {
				disagree = true
			}
			// Strictly better only: on a tie the earlier source stays.
			if src.kind < bestKind || (src.kind == bestKind && e.at.After(best.at)) {
				best, bestKind = e, src.kind
			}
		}
		n++
	}
	_, was := t.disputed[k]
	switch {
	case disagree && !was:
		t.disputed[k] = struct{}{}
		t.counters.Disagreements++
	case !disagree && was:
		delete(t.disputed, k)
	}
	old, had := t.winners[k]
	switch {
	case n == 0 && had:
		delete(t.winners, k)
		t.counters.Changes++
		return append(out, Change[K, V]{Kind: Removed, Key: k, Value: old})
	case n == 0:
		return out
	case !had:
		t.winners[k] = best.val
		t.counters.Changes++
		return append(out, Change[K, V]{Kind: Added, Key: k, Value: best.val})
	case !t.equal(old, best.val):
		t.winners[k] = best.val
		t.counters.Changes++
		return append(out, Change[K, V]{Kind: Updated, Key: k, Value: best.val})
	}
	return out
}

// Get returns the winning value for a key.
func (t *Tracker[K, V]) Get(k K) (V, bool) {
	v, ok := t.winners[k]
	return v, ok
}

// Len is the number of keys that have a value.
func (t *Tracker[K, V]) Len() int { return len(t.winners) }

// Each calls f for every key and its winning value, in no particular order.
func (t *Tracker[K, V]) Each(f func(K, V)) {
	for k, v := range t.winners {
		f(k, v)
	}
}

// State is where a source stands.
func (t *Tracker[K, V]) State(s Source) State { return t.sources[s].state }

// Held is the number of entries a source holds.
func (t *Tracker[K, V]) Held(s Source) int { return len(t.sources[s].entries) }

// LastEnd is when the source last finished a dump, and false if it never has.
// The owner exports the time since it.
func (t *Tracker[K, V]) LastEnd(s Source) (time.Time, bool) {
	src := t.sources[s]
	return src.lastEnd, src.ended
}

// Counters returns what the tracker has counted so far.
func (t *Tracker[K, V]) Counters() Counters { return t.counters }
