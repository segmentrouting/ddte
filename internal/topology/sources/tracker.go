// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"slices"
	"time"
)

// ID names one source, for example a BMP router and peer. The empty ID means
// the source is unknown; the Tracker ignores it, so a feed that does not say
// where a record came from behaves as a single source that never goes away.
type ID string

// Options set the two timers. A zero value takes the default.
type Options struct {
	// HoldDown is how long a lost source keeps what it held. Default 30s.
	HoldDown time.Duration
	// SweepWindow is how long a source that came back, or restarted its feed,
	// has to send again what it held before the rest is released. Default 5m.
	SweepWindow time.Duration
}

// Default timers. The hold-down is the one in docs/design/topology.md.
const (
	DefaultHoldDown    = 30 * time.Second
	DefaultSweepWindow = 5 * time.Minute
)

type phase int

const (
	phaseUnknown  phase = iota // seen only through its records
	phaseUp                    // its session was seen to come up
	phaseLost                  // its session was seen to go down; the hold-down runs
	phaseSweeping              // it came back or restarted; the sweep window runs
)

type state[K ~string] struct {
	phase    phase
	deadline time.Time
	// held is every key the source holds; the value is true while the key is
	// marked, that is, not sent again since the sweep began.
	held map[K]bool
}

// Tracker records which sources hold which keys. A key is any string the
// caller uses to name an element. It is not safe for concurrent use.
type Tracker[K ~string] struct {
	opts    Options
	sources map[ID]*state[K]
	holders map[K]map[ID]struct{}
}

// New returns an empty Tracker.
func New[K ~string](opts Options) *Tracker[K] {
	if opts.HoldDown <= 0 {
		opts.HoldDown = DefaultHoldDown
	}
	if opts.SweepWindow <= 0 {
		opts.SweepWindow = DefaultSweepWindow
	}
	return &Tracker[K]{opts: opts, sources: map[ID]*state[K]{}, holders: map[K]map[ID]struct{}{}}
}

func (t *Tracker[K]) state(id ID) *state[K] {
	s := t.sources[id]
	if s == nil {
		s = &state[K]{held: map[K]bool{}}
		t.sources[id] = s
	}
	return s
}

// Hold records that the source holds the key, and that it sent it just now:
// the key is no longer marked. A record from a source that was lost shows it
// is up again.
func (t *Tracker[K]) Hold(id ID, k K) {
	if id == "" {
		return
	}
	s := t.state(id)
	if s.phase == phaseLost {
		s.phase = phaseUp
	}
	s.held[k] = false
	if t.holders[k] == nil {
		t.holders[k] = map[ID]struct{}{}
	}
	t.holders[k][id] = struct{}{}
}

// Release records that the source withdrew the key. It reports whether no
// source holds the key any more, which is when the caller removes the element.
// An unknown source holds nothing, so releasing as it reports only whether
// anyone else holds the key.
func (t *Tracker[K]) Release(id ID, k K) (gone bool) {
	if s := t.sources[id]; s != nil {
		delete(s.held, k)
	}
	if hs := t.holders[k]; hs != nil {
		delete(hs, id)
		if len(hs) == 0 {
			delete(t.holders, k)
		}
	}
	return len(t.holders[k]) == 0
}

// Held reports how many sources hold the key.
func (t *Tracker[K]) Held(k K) int { return len(t.holders[k]) }

// Up records that the source's session came up. A session already up that comes
// up again, or one that was lost, is a restart of the feed: everything the
// source held is marked, and the sweep window starts. A source seen for the
// first time marks nothing, because nothing from before the session exists.
func (t *Tracker[K]) Up(id ID, now time.Time) {
	if id == "" {
		return
	}
	s := t.state(id)
	switch s.phase {
	case phaseUnknown:
		s.phase = phaseUp
	default:
		for k := range s.held {
			s.held[k] = true
		}
		s.phase = phaseSweeping
		s.deadline = now.Add(t.opts.SweepWindow)
		if len(s.held) == 0 {
			s.phase = phaseUp
		}
	}
}

// Down records that the source's session was lost. What it held stays until
// the hold-down ends, unless it comes back first.
func (t *Tracker[K]) Down(id ID, now time.Time) {
	if id == "" {
		return
	}
	s := t.state(id)
	s.phase = phaseLost
	s.deadline = now.Add(t.opts.HoldDown)
}

// Expire applies the timers at now. A lost source whose hold-down has ended
// releases everything it held; a source whose sweep window has ended releases
// what is still marked. It returns the keys that no source holds any more, in
// a stable order.
func (t *Tracker[K]) Expire(now time.Time) []K {
	var gone []K
	for id, s := range t.sources {
		switch {
		case s.phase == phaseLost && !now.Before(s.deadline):
			for k := range s.held {
				if t.release(id, k) {
					gone = append(gone, k)
				}
			}
			delete(t.sources, id)
		case s.phase == phaseSweeping && !now.Before(s.deadline):
			for k, marked := range s.held {
				if marked && t.release(id, k) {
					gone = append(gone, k)
				}
			}
			s.phase = phaseUp
		}
	}
	slices.Sort(gone)
	return gone
}

// release drops the source's hold on the key and reports whether it was the
// last holder.
func (t *Tracker[K]) release(id ID, k K) bool {
	if s := t.sources[id]; s != nil {
		delete(s.held, k)
	}
	hs := t.holders[k]
	delete(hs, id)
	if len(hs) == 0 {
		delete(t.holders, k)
		return true
	}
	return false
}
