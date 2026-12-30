// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package slfeed is the TE agent's topology feed from IOS XR's Service Layer
// (roadmap item 1a, package 4): one subscription per router, each router its
// own source in the decoder and the tracker behind it, so that losing a router
// changes nothing while another still reports what it reported. It implements
// feed.Feed. The Service Layer types stay in here, in internal/topology/sldecode
// and in internal/slapi.
package slfeed

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
	"github.com/segmentrouting/ddte/internal/topology"
	"github.com/segmentrouting/ddte/internal/topology/sldecode"
	"github.com/segmentrouting/ddte/internal/topology/sources"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Name is the feed's name in readiness, logs and metrics.
const Name = "service-layer"

// The defaults.
const (
	DefaultResubscribe = 15 * time.Minute
	DefaultHoldDown    = sources.DefaultHoldDown
	DefaultTick        = time.Second
	minBackoff         = time.Second
	maxBackoff         = time.Minute
)

// Router is one router to subscribe to.
type Router struct {
	// Name labels the router in the topology's sources and in logs.
	Name string
	// Addr is its Service Layer gRPC address.
	Addr string
	// Domain, if set, replaces the domain ID the router's entries carry.
	Domain *uint32
	// Username and Password are the router login, sent as call metadata. They
	// are never logged: Router prints without them.
	Username, Password string
	// TLS secures the connection; nil is plaintext, which the settings allow
	// for labs only.
	TLS *tls.Config
	// Dial adds gRPC dial options; tests use it to reach an in-memory server.
	Dial []grpc.DialOption
}

// String is the router without its login, so no log line or error that prints
// a Router can leak one.
func (r Router) String() string { return r.Name + "=" + r.Addr }

// GoString is String, for %#v.
func (r Router) GoString() string { return r.String() }

// LogValue is the router without its login, for slog.
func (r Router) LogValue() slog.Value {
	return slog.GroupValue(slog.String("name", r.Name), slog.String("addr", r.Addr))
}

// Clock is the time the feed runs on. Tests inject one that moves when told.
type Clock interface {
	Now() time.Time
	// After returns a channel that receives once d has passed.
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Config is the feed's configuration.
type Config struct {
	Routers []Router
	// Resubscribe is how often each router's subscription is closed and opened
	// again, whose Start and End mark and sweep what the router no longer holds,
	// under the hold-down. It is how an open but silent stream is told from a
	// quiet network. Default 15 minutes.
	Resubscribe time.Duration
	// HoldDown is how long a lost router's elements stay. Default 30 s.
	HoldDown time.Duration
	// Tick is how often the hold-downs are checked. Default 1 s.
	Tick time.Duration
	// KeepaliveTime and KeepaliveTimeout are the gRPC keepalive (see slapi).
	KeepaliveTime, KeepaliveTimeout time.Duration
	Clock                           Clock
	Log                             *slog.Logger
	// Subscriber, if set, makes the subscriber for a router; tests use it.
	Subscriber func(Router) slapi.Subscriber
}

// Feed is the Service Layer feed.
type Feed struct {
	cfg Config
	clk Clock
	log *slog.Logger

	mu      sync.Mutex
	routers map[string]*routerState
	order   []string
	ready   bool
	stats   decoderStats
	// frozen is true while the topology is held with no live router, since
	// frozenSince.
	frozen      bool
	frozenSince time.Time
}

type decoderStats struct {
	counters sources.Counters
	skipped  map[string]uint64
}

// New returns a Feed. It validates the routers; nothing connects until Follow.
func New(cfg Config) (*Feed, error) {
	if len(cfg.Routers) == 0 {
		return nil, errors.New("slfeed: no routers")
	}
	if cfg.Resubscribe <= 0 {
		cfg.Resubscribe = DefaultResubscribe
	}
	if cfg.HoldDown <= 0 {
		cfg.HoldDown = DefaultHoldDown
	}
	if cfg.Tick <= 0 {
		cfg.Tick = DefaultTick
	}
	f := &Feed{cfg: cfg, clk: cfg.Clock, log: cfg.Log, routers: map[string]*routerState{}}
	if f.clk == nil {
		f.clk = realClock{}
	}
	if f.log == nil {
		f.log = slog.Default()
	}
	for _, r := range cfg.Routers {
		if r.Name == "" || r.Addr == "" {
			return nil, fmt.Errorf("slfeed: router %q needs a name and an address", r.Name)
		}
		if f.routers[r.Name] != nil {
			return nil, fmt.Errorf("slfeed: router %q is listed twice", r.Name)
		}
		f.routers[r.Name] = &routerState{conn: StateConnecting}
		f.order = append(f.order, r.Name)
	}
	return f, nil
}

// Name implements feed.Feed.
func (f *Feed) Name() string { return Name }

// Sequenced implements feed.Feed: the Service Layer has no sequence numbers,
// so the agent assigns its own.
func (f *Feed) Sequenced() bool { return false }

// Conn is where a router's connection stands.
type Conn string

// The states of a router's connection.
const (
	StateConnecting Conn = "connecting"
	// StateSyncing: subscribed, and the dump has not ended yet.
	StateSyncing Conn = "syncing"
	// StateUp: subscribed, and a dump has ended.
	StateUp Conn = "up"
	// StateDown: the connection failed and is being retried.
	StateDown Conn = "disconnected"
	// StateAuthFailed: the router refused the login; it is being retried.
	StateAuthFailed Conn = "authentication failed"
)

type routerState struct {
	conn     Conn
	sessions uint64
	messages uint64
	entries  uint64
	sweeps   uint64
	lastEnd  time.Time
	haveEnd  bool
	held     sources.State
}

// RouterStatus is a router's counters and state, for readiness, the metrics and
// the graph dump.
type RouterStatus struct {
	Name string
	// State is the connection's state, and Held the source's in the topology:
	// up, lost (its elements are held for the hold-down) or expired (they are
	// gone).
	State Conn
	Held  string
	// Sessions counts the subscriptions opened, Messages the messages applied
	// and Entries the entries in them.
	Sessions, Messages, Entries uint64
	// SweepRemovals counts the elements removed by this router's End markers.
	SweepRemovals uint64
	// SinceEnd is the time since the router's last End, valid if HaveEnd.
	SinceEnd time.Duration
	HaveEnd  bool
}

// Status is the feed's state.
type Status struct {
	// Ready is true once a router has ended its first dump.
	Ready   bool
	Routers []RouterStatus
	// Changes, Disagreements, Swept and Expiries are the topology's counters,
	// for all routers together: a disagreement is between two of them.
	Changes, Disagreements, Swept, Expiries uint64
	// Skipped counts entries left out, by topic and reason.
	Skipped map[string]uint64
	// Frozen is true while no router is live and a router's hold-down has
	// passed: the topology is held as it was, nothing removed. FrozenSeconds
	// is how long it has been, and 0 when it is not.
	Frozen        bool
	FrozenSeconds float64
}

// Status returns a copy of the feed's counters.
func (f *Feed) Status() Status {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clk.Now()
	st := Status{Ready: f.ready, Changes: f.stats.counters.Changes, Disagreements: f.stats.counters.Disagreements,
		Swept: f.stats.counters.Swept, Expiries: f.stats.counters.Expiries, Skipped: map[string]uint64{}}
	for k, v := range f.stats.skipped {
		st.Skipped[k] = v
	}
	if f.frozen {
		st.Frozen, st.FrozenSeconds = true, now.Sub(f.frozenSince).Seconds()
	}
	for _, n := range f.order {
		r := f.routers[n]
		rs := RouterStatus{Name: n, State: r.conn, Held: r.held.String(), Sessions: r.sessions, Messages: r.messages,
			Entries: r.entries, SweepRemovals: r.sweeps, HaveEnd: r.haveEnd}
		if r.haveEnd {
			rs.SinceEnd = now.Sub(r.lastEnd)
		}
		st.Routers = append(st.Routers, rs)
	}
	return st
}

// Frozen implements feed.Freezer: whether every router has been lost past its
// hold-down, so the topology is held as it was, and since when.
func (f *Feed) Frozen() (since time.Time, frozen bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.frozenSince, f.frozen
}

// Detail implements feed.Detailer: what each router is doing, for the readiness
// message.
func (f *Feed) Detail() string {
	st := f.Status()
	parts := make([]string, 0, len(st.Routers))
	for _, r := range st.Routers {
		parts = append(parts, fmt.Sprintf("%s %s", r.Name, r.State))
	}
	return joinComma(parts)
}

func joinComma(s []string) string {
	out := ""
	for i, p := range s {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}

// --- events ---------------------------------------------------------------------

type kind int

const (
	evConnected kind = iota
	evMessage
	evRefresh
	evDisconnected
	evAuthFailed
)

type event struct {
	router string
	kind   kind
	msg    *sl.SLBgplsTopoNotifMsg
	err    error
}

// Follow implements feed.Feed. It starts one worker per router, which opens
// and keeps a subscription and reports what happens, and applies their events
// in one goroutine, which owns the decoder and calls the sink.
func (f *Feed) Follow(ctx context.Context, sink feed.Sink) error {
	var rcs []sldecode.RouterConfig
	for _, r := range f.cfg.Routers {
		rcs = append(rcs, sldecode.RouterConfig{Name: r.Name, Domain: r.Domain})
	}
	dec, err := sldecode.New(sldecode.Config{Routers: rcs, HoldDown: f.cfg.HoldDown, Now: f.clk.Now, Log: f.log, KeepLast: true})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan event, 4096)
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, r := range f.cfg.Routers {
		w := &worker{f: f, r: r, events: events}
		wg.Add(1)
		go func() { defer wg.Done(); w.run(ctx) }()
	}

	var (
		pending []event
		tick    = f.clk.After(f.cfg.Tick)
		ready   bool
	)
	deliver := func(changes []topology.Change) error {
		if !ready || len(changes) == 0 {
			return nil
		}
		return sink.Changes(toChanges(changes))
	}
	for {
		var ev event
		switch {
		case len(pending) > 0:
			ev, pending = pending[0], pending[1:]
		default:
			select {
			case ev = <-events:
			case <-tick:
				tick = f.clk.After(f.cfg.Tick)
				if err := deliver(dec.Advance(f.clk.Now())); err != nil {
					return err
				}
				f.refresh(dec)
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		switch ev.kind {
		case evMessage:
			// Everything this router has already sent is one batch.
			msgs := []*sl.SLBgplsTopoNotifMsg{ev.msg}
		drain:
			for {
				select {
				case next := <-events:
					if next.kind == evMessage && next.router == ev.router {
						msgs = append(msgs, next.msg)
						continue
					}
					pending = append(pending, next)
					break drain
				default:
					break drain
				}
			}
			changes, ended := f.apply(dec, ev.router, msgs)
			if ended && !ready {
				ready = true
				f.mu.Lock()
				f.ready = true
				f.mu.Unlock()
				f.log.Info("the first dump ended: the topology is ready", "router", ev.router)
				if err := sink.Snapshot(0, dec.Elements()); err != nil {
					return err
				}
			} else if err := deliver(changes); err != nil {
				return err
			}
		case evConnected:
			f.update(ev.router, func(r *routerState) { r.conn = StateSyncing; r.sessions++ })
			f.log.Info("connected to a router", "router", f.router(ev.router))
		case evRefresh:
			// A resubscription is not a loss: the elements stay, and the new
			// dump's End sweeps what the router no longer holds.
			f.update(ev.router, func(r *routerState) { r.conn = StateConnecting })
		case evDisconnected, evAuthFailed:
			if err := dec.Lost(ev.router); err != nil {
				return err
			}
			state := StateDown
			if ev.kind == evAuthFailed {
				state = StateAuthFailed
			}
			f.update(ev.router, func(r *routerState) { r.conn = state })
			f.log.Warn("a router's subscription failed", "router", f.router(ev.router), "state", string(state), "error", describe(ev.err))
		}
		f.refresh(dec)
	}
}

func (f *Feed) router(name string) Router {
	for _, r := range f.cfg.Routers {
		if r.Name == name {
			return r
		}
	}
	return Router{Name: name}
}

// describe says why a subscription failed, without anything the error might
// carry from the login.
func describe(err error) string {
	if err == nil {
		return ""
	}
	if st, ok := status.FromError(err); ok {
		return st.Code().String() + ": " + st.Message()
	}
	return err.Error()
}

// apply applies a router's messages as one batch and reports the net changes
// and whether the batch contained an End.
func (f *Feed) apply(dec *sldecode.Decoder, router string, msgs []*sl.SLBgplsTopoNotifMsg) (changes []topology.Change, ended bool) {
	now := f.clk.Now()
	var entries uint64
	for _, m := range msgs {
		if m.GetEnd() != nil {
			ended = true
		}
		entries += uint64(len(m.GetData().GetEntries()))
	}
	changes, err := dec.Apply(router, now, msgs...)
	if err != nil {
		f.log.Warn("a message from a router could not be applied", "router", f.router(router), "error", err)
	}
	removed := uint64(0)
	if ended {
		for _, c := range changes {
			if c.Op == topologypb.ChangeOp_CHANGE_OP_DELETE {
				removed++
			}
		}
	}
	first := false
	f.update(router, func(r *routerState) {
		r.messages += uint64(len(msgs))
		r.entries += entries
		r.sweeps += removed
		if ended {
			first = !r.haveEnd
			r.conn, r.haveEnd, r.lastEnd = StateUp, true, now
		}
	})
	if first {
		f.log.Info("a router's first dump ended", "router", f.router(router))
	}
	return changes, ended
}

func (f *Feed) update(router string, fn func(*routerState)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.routers[router])
}

// refresh copies the decoder's counters and the routers' source states into
// what Status reports.
func (f *Feed) refresh(dec *sldecode.Decoder) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stats.counters = dec.TrackerCounters()
	f.stats.skipped = dec.Counts()
	for n, r := range f.routers {
		st, err := dec.State(n)
		if err != nil || st == r.held {
			continue
		}
		// A change in what the topology holds from a router is reported once,
		// when it happens: the loss, the end of the hold-down that removes the
		// router's elements, and the return.
		switch st {
		case sources.Lost:
			f.log.Warn("a router is lost; its elements stay until the hold-down passes", "router", f.router(n), "hold-down", f.cfg.HoldDown)
		case sources.Expired:
			f.log.Warn("the hold-down passed; the router's elements are removed from the topology", "router", f.router(n))
		case sources.Up:
			f.log.Info("a router is back", "router", f.router(n))
		}
		r.held = st
	}
	since, frozen := dec.Frozen()
	switch {
	case frozen && !f.frozen:
		f.log.Warn("no topology source is live: the topology is frozen as it is, with nothing removed and no path recomputed, until a router returns",
			"since", since.UTC().Format(time.RFC3339))
	case !frozen && f.frozen:
		f.log.Info("a topology source is live again: the topology is followed again")
	}
	f.frozen, f.frozenSince = frozen, since
}

// toChanges turns the decoder's net changes into the topology service's
// change messages, with no sequence: the builder assigns the agent's own.
func toChanges(in []topology.Change) []*topologypb.TopologyChange {
	out := make([]*topologypb.TopologyChange, 0, len(in))
	for _, c := range in {
		tc := &topologypb.TopologyChange{Op: c.Op, Element: c.Element, Source: Name}
		if !c.ObservedAt.IsZero() {
			tc.ObservedAt = timestamppb.New(c.ObservedAt)
		}
		out = append(out, tc)
	}
	return out
}

// SortedRouterNames lists the routers of cfg, sorted.
func SortedRouterNames(rs []Router) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Name)
	}
	sort.Strings(out)
	return out
}
