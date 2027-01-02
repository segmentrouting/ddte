// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slfeed_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/slapi/slapitest"
	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
	"github.com/segmentrouting/ddte/pkg/graph"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// fakeClock is the feed's time: it moves only when a test says so, and tells
// the test when the feed asks for a timer, so a test can wait for the feed
// without sleeping.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*timer
	asked  chan time.Duration
}

type timer struct {
	at time.Time
	ch chan time.Time
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 30, 4, 0, 0, 0, time.UTC), asked: make(chan time.Duration, 1<<16)}
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	t := &timer{at: c.now.Add(d), ch: make(chan time.Time, 1)}
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	select {
	case c.asked <- d:
	default:
	}
	return t.ch
}

// Advance moves time forward by d, one second at a time, firing the timers that
// come due, so a timer a fired timer sets in turn is seen to run.
func (c *fakeClock) Advance(d time.Duration) {
	for d > 0 {
		step := min(d, time.Second)
		d -= step
		c.mu.Lock()
		c.now = c.now.Add(step)
		var keep []*timer
		for _, t := range c.timers {
			if !c.now.Before(t.at) {
				t.ch <- c.now
			} else {
				keep = append(keep, t)
			}
		}
		c.timers = keep
		c.mu.Unlock()
		settle()
	}
}

// hasTimer reports whether a timer is set to fire d from now: the test waits
// for the feed's backoff to be set before it moves time.
func (c *fakeClock) hasTimer(d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if t.at.Equal(c.now.Add(d)) {
			return true
		}
	}
	return false
}

// settle lets the feed's goroutines run what the clock just released.
func settle() {
	for range 200 {
		runtime.Gosched()
	}
}

// eventually waits, without sleeping, for cond. It fails the test if the
// feed does not get there.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		runtime.Gosched()
	}
}

// recorder is the sink: it keeps a graph as the agent's builder would, and
// counts the calls.
type recorder struct {
	mu        sync.Mutex
	g         *graph.Graph
	snapshots int
	batches   int
	changes   int
	seq       uint64
}

func newRecorder() *recorder { return &recorder{g: graph.New()} }

func (r *recorder) Sequence() uint64 { r.mu.Lock(); defer r.mu.Unlock(); return r.seq }

func (r *recorder) Snapshot(_ uint64, els []*topologypb.Element) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.snapshots++
	r.seq++
	return r.g.Load(r.seq, els)
}

func (r *recorder) Changes(cs []*topologypb.TopologyChange) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.batches++
	r.changes += len(cs)
	for _, c := range cs {
		r.seq++
		c.Sequence = r.seq
	}
	return r.g.Apply(cs...)
}

func (r *recorder) counts() (nodes, links int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.g.Elements() {
		switch {
		case e.GetNode() != nil:
			nodes++
		case e.GetLink() != nil:
			links++
		}
	}
	return
}

func (r *recorder) calls() (snapshots, batches int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshots, r.batches
}

func capture(t *testing.T) []slapi.Record {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "..", "lab", "datasets", "ddte-7-node-xrd", "slapi", "capture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	recs, err := slapi.ReadCapture(f)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// router is a fake router: a server that sends a capture's first dump to every
// subscription, and keeps the subscription so a test can send live messages.
type router struct {
	name string
	mem  *slapitest.Memory
	recs []slapi.Record
	// dump, if set, filters the messages of the first dump.
	dump func(*sl.SLBgplsTopoNotifMsg) *sl.SLBgplsTopoNotifMsg
	mu   sync.Mutex
	subs []*slapitest.Subscription
}

func startRouter(t *testing.T, name string, recs []slapi.Record) *router {
	t.Helper()
	r := &router{name: name, mem: slapitest.NewMemory(), recs: recs}
	t.Cleanup(r.mem.Stop)
	go r.serve()
	return r
}

func (r *router) serve() {
	for sub := range r.mem.Subscriptions() {
		_ = sub.Ack()
		in := false
		for _, rec := range r.recs {
			if rec.Router != r.name {
				continue
			}
			switch rec.Kind {
			case slapi.KindStart:
				in = true
			case slapi.KindEnd:
				if in {
					_ = sub.Send(rec.Msg)
					goto done
				}
			}
			if in && (rec.Kind == slapi.KindStart || rec.Kind == slapi.KindData) {
				m := rec.Msg
				if r.dump != nil {
					m = r.dump(m)
				}
				_ = sub.Send(m)
			}
		}
	done:
		r.mu.Lock()
		r.subs = append(r.subs, sub)
		r.mu.Unlock()
	}
}

// live sends the router's live records (the Data records after its first End)
// whose time is before until, from the one at index from.
func (r *router) live() []slapi.Record { return slapitest.Live(r.recs, r.name) }

func (r *router) sub(t *testing.T, n int) *slapitest.Subscription {
	t.Helper()
	var s *slapitest.Subscription
	eventually(t, fmt.Sprintf("subscription %d of %s", n, r.name), func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if len(r.subs) >= n {
			s = r.subs[n-1]
			return true
		}
		return false
	})
	return s
}

// subAdvancing is sub for a router the feed has to reconnect to: the feed's
// backoff timer may not be set yet when the test first moves the clock, so it
// moves the clock a second at a time until the subscription arrives.
func (r *router) subAdvancing(t *testing.T, clk *fakeClock, n int) *slapitest.Subscription {
	t.Helper()
	eventually(t, fmt.Sprintf("subscription %d of %s", n, r.name), func() bool {
		r.mu.Lock()
		have := len(r.subs)
		r.mu.Unlock()
		if have >= n {
			return true
		}
		clk.Advance(time.Second)
		return false
	})
	return r.sub(t, n)
}

// withoutLink drops a link entry between two routers (in both MTs) from a
// message, as a router whose snapshot lacks the link would.
func withoutLink(from, to byte) func(*sl.SLBgplsTopoNotifMsg) *sl.SLBgplsTopoNotifMsg {
	return func(m *sl.SLBgplsTopoNotifMsg) *sl.SLBgplsTopoNotifMsg {
		d := m.GetData()
		if d == nil {
			return m
		}
		var keep []*sl.SLBgplsTopoEntry
		for _, e := range d.GetEntries() {
			l := e.GetData().GetLink().GetLink()
			a, b := l.GetLocalNodeDescr().GetIsisNodeId().GetSystemId(), l.GetRemoteNodeDescr().GetIsisNodeId().GetSystemId()
			if len(a) == 6 && len(b) == 6 && a[5] == from && b[5] == to {
				continue
			}
			keep = append(keep, e)
		}
		return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Data{Data: &sl.SLBgplsTopoNotif{Entries: keep}}}
	}
}

// testSub reaches a router through its in-memory server, whatever server that is
// when it subscribes, and counts the attempts.
type testSub struct {
	mu       sync.Mutex
	target   *router
	user     string
	password string
	attempts int
}

func (s *testSub) set(r *router) { s.mu.Lock(); s.target = r; s.mu.Unlock() }

func (s *testSub) login(user, password string) {
	s.mu.Lock()
	s.user, s.password = user, password
	s.mu.Unlock()
}

func (s *testSub) tries() int { s.mu.Lock(); defer s.mu.Unlock(); return s.attempts }

func (s *testSub) Subscribe(ctx context.Context) (slapi.Stream, error) {
	s.mu.Lock()
	s.attempts++
	t, user, password := s.target, s.user, s.password
	s.mu.Unlock()
	return slapi.GRPCSubscriber{Addr: "passthrough:///router", Username: user, Password: password, Dial: []grpc.DialOption{t.mem.Dial()}}.Subscribe(ctx)
}

type feedRig struct {
	t     *testing.T
	clock *fakeClock
	feed  *slfeed.Feed
	rec   *recorder
	subs  map[string]*testSub
	done  chan error
	log   *lockedWriter
}

// startFeed runs a feed over the routers, on a fake clock.
func startFeed(t *testing.T, routers map[string]*router, mod func(*slfeed.Config)) *feedRig {
	t.Helper()
	rig := &feedRig{t: t, clock: newClock(), rec: newRecorder(), subs: map[string]*testSub{}, done: make(chan error, 1), log: &lockedWriter{w: &bytes.Buffer{}}}
	var names []string
	for n := range routers {
		names = append(names, n)
	}
	sort.Strings(names)
	cfg := slfeed.Config{Clock: rig.clock, Log: slog.New(slog.NewTextHandler(rig.log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, n := range names {
		cfg.Routers = append(cfg.Routers, slfeed.Router{Name: n, Addr: n + ":57777"})
		rig.subs[n] = &testSub{target: routers[n]}
	}
	cfg.Subscriber = func(r slfeed.Router) slapi.Subscriber { return rig.subs[r.Name] }
	if mod != nil {
		mod(&cfg)
	}
	f, err := slfeed.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rig.feed = f
	ctx, cancel := context.WithCancel(t.Context())
	go func() { rig.done <- f.Follow(ctx, rig.rec) }()
	t.Cleanup(func() {
		cancel()
		if err := <-rig.done; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("Follow returned %v", err)
		}
	})
	return rig
}

type lockedWriter struct {
	mu sync.Mutex
	w  *bytes.Buffer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func (r *feedRig) routerStatus(name string) slfeed.RouterStatus {
	for _, rs := range r.feed.Status().Routers {
		if rs.Name == name {
			return rs
		}
	}
	r.t.Fatalf("no router %s", name)
	return slfeed.RouterStatus{}
}

const baselineNodes, baselineLinks = 7, 40

func (r *feedRig) waitBaseline() {
	r.t.Helper()
	eventually(r.t, "the 7-node topology", func() bool {
		n, l := r.rec.counts()
		return n == baselineNodes && l == baselineLinks
	})
}

func (l *lockedWriter) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.String()
}
