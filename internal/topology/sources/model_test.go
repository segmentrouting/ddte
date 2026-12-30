// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sources

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"
)

// model is the simplest statement of the rules: it keeps a plain list per
// source and works every winner out from scratch.
type model struct {
	kinds   []int // per source
	hold    []time.Duration
	held    []map[string]mEntry
	state   []State
	lostAt  []time.Time
	marking []bool
}

type mEntry struct {
	val   string
	at    time.Time
	stale bool
}

func newModel(kinds []int, hold []time.Duration) *model {
	m := &model{kinds: kinds, hold: hold}
	for range kinds {
		m.held = append(m.held, map[string]mEntry{})
		m.state = append(m.state, Up)
		m.lostAt = append(m.lostAt, time.Time{})
		m.marking = append(m.marking, false)
	}
	return m
}

func (m *model) winners() map[string]string {
	out := map[string]string{}
	keys := map[string]bool{}
	for _, h := range m.held {
		for k := range h {
			keys[k] = true
		}
	}
	for k := range keys {
		bestSrc := -1
		for i, h := range m.held {
			e, ok := h[k]
			if !ok {
				continue
			}
			if bestSrc < 0 {
				bestSrc = i
				continue
			}
			b := m.held[bestSrc][k]
			switch {
			case m.kinds[i] < m.kinds[bestSrc]:
				bestSrc = i
			case m.kinds[i] == m.kinds[bestSrc] && e.at.After(b.at):
				bestSrc = i
			}
		}
		out[k] = m.held[bestSrc][k].val
	}
	return out
}

func (m *model) start(s int) {
	m.state[s] = Up
	for k, e := range m.held[s] {
		e.stale = true
		m.held[s][k] = e
	}
	m.marking[s] = true
}

func (m *model) put(s int, k, v string, now time.Time) {
	m.state[s] = Up
	old, had := m.held[s][k]
	if !had || old.val != v {
		m.held[s][k] = mEntry{val: v, at: now}
		return
	}
	m.held[s][k] = mEntry{val: old.val, at: old.at}
}

func (m *model) del(s int, k string) { m.state[s] = Up; delete(m.held[s], k) }

func (m *model) end(s int) {
	m.state[s] = Up
	if !m.marking[s] {
		return
	}
	m.marking[s] = false
	for k, e := range m.held[s] {
		if e.stale {
			delete(m.held[s], k)
		}
	}
}

func (m *model) lost(s int, now time.Time) {
	if m.state[s] != Up {
		return
	}
	m.state[s], m.lostAt[s], m.marking[s] = Lost, now, false
	for k, e := range m.held[s] {
		e.stale = false
		m.held[s][k] = e
	}
}

func (m *model) advance(now time.Time) {
	for s := range m.held {
		if m.state[s] == Lost && now.Sub(m.lostAt[s]) >= m.hold[s] {
			m.state[s] = Expired
			m.held[s] = map[string]mEntry{}
		}
	}
}

func diff(before, after map[string]string) []string {
	var out []string
	for k, v := range after {
		if old, ok := before[k]; !ok {
			out = append(out, fmt.Sprintf("added %s=%s", k, v))
		} else if old != v {
			out = append(out, fmt.Sprintf("updated %s=%s", k, v))
		}
	}
	for k, v := range before {
		if _, ok := after[k]; !ok {
			out = append(out, fmt.Sprintf("removed %s=%s", k, v))
		}
	}
	sort.Strings(out)
	return out
}

// TestAgainstTheReferenceModel runs random operations over three sources of
// two kinds and checks, after every one, the winners and exactly what the
// operation reported.
func TestAgainstTheReferenceModel(t *testing.T) {
	for seed := int64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		clk := &clock{t: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)}
		hold := []time.Duration{10 * time.Second, 10 * time.Second, 25 * time.Second}
		tr, err := New[string, string](Config[string]{
			Kinds:   []Kind{{Name: "sl", HoldDown: 10 * time.Second}, {Name: "platform", HoldDown: 25 * time.Second}},
			Sources: []SourceConfig{{"a", "sl"}, {"b", "sl"}, {"p", "platform"}},
			Equal:   func(x, y string) bool { return x == y },
			Now:     clk.now,
		})
		if err != nil {
			t.Fatal(err)
		}
		m := newModel([]int{0, 0, 1}, hold)
		keys := []string{"k0", "k1", "k2", "k3", "k4"}
		vals := []string{"v0", "v1", "v2"}
		for step := 0; step < 400; step++ {
			before := m.winners()
			s := rng.Intn(3)
			var got []Change[string, string]
			var what string
			switch op := rng.Intn(12); {
			case op < 4:
				k, v := keys[rng.Intn(len(keys))], vals[rng.Intn(len(vals))]
				what = fmt.Sprintf("put %d %s=%s", s, k, v)
				got = tr.Put(Source(s), k, v)
				m.put(s, k, v, clk.now())
			case op < 5:
				k := keys[rng.Intn(len(keys))]
				what = fmt.Sprintf("delete %d %s", s, k)
				got = tr.Delete(Source(s), k)
				m.del(s, k)
			case op < 7:
				what = fmt.Sprintf("start %d", s)
				tr.Start(Source(s))
				m.start(s)
			case op < 9:
				what = fmt.Sprintf("end %d", s)
				got = tr.End(Source(s))
				m.end(s)
			case op < 10:
				what = fmt.Sprintf("lost %d", s)
				tr.Lost(Source(s))
				m.lost(s, clk.now())
			default:
				d := time.Duration(rng.Intn(14)) * time.Second
				what = fmt.Sprintf("advance %v", d)
				clk.advance(d)
				got = tr.Advance()
				m.advance(clk.now())
			}
			after := m.winners()
			want := diff(before, after)
			var have []string
			for _, c := range got {
				have = append(have, fmt.Sprintf("%s %s=%s", c.Kind, c.Key, c.Value))
			}
			sort.Strings(have)
			if fmt.Sprint(have) != fmt.Sprint(want) {
				t.Fatalf("seed %d step %d (%s): reported %v, want %v", seed, step, what, have, want)
			}
			held := map[string]string{}
			tr.Each(func(k, v string) { held[k] = v })
			if fmt.Sprint(held) != fmt.Sprint(after) || tr.Len() != len(after) {
				t.Fatalf("seed %d step %d (%s): winners %v, want %v", seed, step, what, held, after)
			}
			for i := range m.held {
				if tr.State(Source(i)) != m.state[i] || tr.Held(Source(i)) != len(m.held[i]) {
					t.Fatalf("seed %d step %d (%s): source %d is %v holding %d, want %v holding %d", seed, step, what, i, tr.State(Source(i)), tr.Held(Source(i)), m.state[i], len(m.held[i]))
				}
			}
		}
	}
}
