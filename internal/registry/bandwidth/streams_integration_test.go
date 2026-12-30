// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package bandwidth

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// guard bounds every wait on the registry's goroutines. It is a failure
// guard, not a delay: a passing test never waits for it.
const guard = 20 * time.Second

// run starts the service's emitter and sweep for the test. The sweep's own
// tick never fires, so the tests call Sweep themselves.
func (e *env) run() (stop func()) {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.svc.Run(ctx) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				e.t.Errorf("Run: %v", err)
			}
		case <-time.After(guard):
			e.t.Error("Run did not return after its context ended")
		}
	}
	e.t.Cleanup(stop)
	return stop
}

func (e *env) sync() {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), guard)
	defer cancel()
	if err := e.svc.hub.sync(ctx); err != nil {
		e.t.Fatal(err)
	}
}

// availStream is a WatchAvailable server stream the test reads.
type availStream struct {
	grpc.ServerStream
	ctx   context.Context
	out   chan *registrypb.WatchAvailableResponse
	block chan struct{} // if not nil, Send waits for it to close
}

func (s *availStream) Context() context.Context { return s.ctx }

// SendHeader is the server telling the client the subscription is live.
func (s *availStream) SendHeader(metadata.MD) error { return nil }
func (s *availStream) Send(m *registrypb.WatchAvailableResponse) error {
	if s.block != nil {
		select {
		case <-s.block:
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
	s.out <- m
	return nil
}

// watcherClient is what an agent does with WatchAvailable: a snapshot replaces
// its view, later messages update it.
type watcherClient struct {
	t        *testing.T
	st       *availStream
	cancel   context.CancelFunc
	done     chan error
	view     map[string]linkState
	version  uint64
	messages int
}

func (e *env) watch(block chan struct{}) *watcherClient {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	st := &availStream{ctx: ctx, out: make(chan *registrypb.WatchAvailableResponse, 1<<14), block: block}
	w := &watcherClient{t: e.t, st: st, cancel: cancel, done: make(chan error, 1), view: map[string]linkState{}}
	go func() { w.done <- e.svc.WatchAvailable(&registrypb.WatchAvailableRequest{}, st) }()
	e.t.Cleanup(cancel)
	return w
}

func (w *watcherClient) apply(m *registrypb.WatchAvailableResponse) {
	if m.GetSnapshot() {
		w.view = map[string]linkState{}
	} else if m.GetVersion() <= w.version {
		w.t.Errorf("version %d after %d: not increasing", m.GetVersion(), w.version)
	}
	w.version = m.GetVersion()
	w.messages++
	for _, l := range m.GetLinks() {
		s := linkState{key: l.GetLinkKey(), capacity: l.GetCapacityBps()}
		if len(l.GetAvailableBps()) != 8 {
			w.t.Fatalf("link %s lists %d priorities, want 8", s.key, len(l.GetAvailableBps()))
		}
		copy(s.avail[:], l.GetAvailableBps())
		w.view[s.key] = s
	}
}

// until reads messages until cond holds on the view.
func (w *watcherClient) until(what string, cond func(map[string]linkState) bool) {
	w.t.Helper()
	deadline := time.After(guard)
	for !cond(w.view) {
		select {
		case m := <-w.st.out:
			w.apply(m)
		case err := <-w.done:
			w.t.Fatalf("stream ended (%v) while waiting for %s", err, what)
		case <-deadline:
			w.t.Fatalf("timed out waiting for %s; view %v", what, w.view)
		}
	}
}

// first reads the opening snapshot.
func (w *watcherClient) first() {
	w.t.Helper()
	select {
	case m := <-w.st.out:
		if !m.GetSnapshot() {
			w.t.Fatalf("first message is not a snapshot: %v", m)
		}
		w.apply(m)
	case err := <-w.done:
		w.t.Fatalf("stream ended (%v) before its snapshot", err)
	case <-time.After(guard):
		w.t.Fatal("no snapshot")
	}
}

// pending reports whether any message is waiting to be read.
func (w *watcherClient) pending() bool { return len(w.st.out) > 0 }

func (e *env) dbView() map[string]linkState {
	e.t.Helper()
	ss, err := readStates(context.Background(), e.st.Pool(), nil)
	if err != nil {
		e.t.Fatal(err)
	}
	m := map[string]linkState{}
	for _, s := range ss {
		m[s.key] = s
	}
	return m
}

func sameView(a, b map[string]linkState) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestWatchAvailableSnapshotThenEveryChange(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("a"), 3, 3, lbc("A", 10, 100))
	e.run()
	w := e.watch(nil)
	w.first()
	if got := w.view["A"]; got.capacity != 100 || got.avail[7] != 90 {
		t.Fatalf("snapshot A = %+v", got)
	}
	e.mustReserve(class("b"), 3, 3, lbc("A", 20, 100), lbc("B", 5, 50))
	w.until("A and B after b", func(v map[string]linkState) bool { return v["A"].avail[7] == 70 && v["B"].avail[7] == 45 })
	if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: class("a")}); err != nil {
		t.Fatal(err)
	}
	w.until("A after releasing a", func(v map[string]linkState) bool { return v["A"].avail[7] == 80 })
	if w.version == 0 {
		t.Error("versions did not start")
	}
}

func TestRolledBackTransactionNotifiesNothing(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("a"), 3, 3, lbc("A", 10, 100))
	e.run()
	w := e.watch(nil)
	w.first()
	e.sync()

	boom := errors.New("boom")
	var oc outcome
	err := e.svc.apply(context.Background(), &oc, []string{"A"}, []string{"A"}, func(tx pgx.Tx, _ map[string]*linkRow) ([]string, error) {
		// Change the link for real, then fail: the change rolls back with it.
		if _, err := tx.Exec(context.Background(), `UPDATE links SET capacity_bps = 5 WHERE link_key = 'A'`); err != nil {
			return nil, err
		}
		oc.events = []event{{owner: ownerKey{Kind: "path_class", Key: "x"}, reason: commonpb.Reason_REASON_PREEMPTED}}
		return nil, boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("apply = %v, want the body's error", err)
	}
	e.sync()
	if w.pending() {
		t.Error("a rolled-back transaction sent a message")
	}
	if got := e.dbView()["A"]; got.capacity != 100 {
		t.Errorf("the rolled-back change persisted: %+v", got)
	}
	if got := e.svc.Metrics().Snapshot().EventsStreamed; got != 0 {
		t.Errorf("events streamed = %d for a rolled-back transaction", got)
	}
}

func TestWatchAvailableConvergesUnderConcurrentChanges(t *testing.T) {
	e := newEnv(t)
	links := []string{"L1", "L2", "L3", "L4", "L5", "L6"}
	for _, l := range links {
		e.setCapacity(l, 1000)
	}
	e.run()
	early := e.watch(nil)
	early.first()

	const workers, rounds = 6, 60
	var wg sync.WaitGroup
	var late *watcherClient
	var lateOnce sync.Once
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(w) + 1))
			owner := class(fmt.Sprintf("w%d", w))
			pick := func() []*registrypb.LinkBandwidth {
				var ls []*registrypb.LinkBandwidth
				for _, i := range rng.Perm(len(links))[:1+rng.Intn(3)] {
					ls = append(ls, lb(links[i], uint64(1+rng.Intn(150))))
				}
				return ls
			}
			held := false
			var mine []string // the links the worker's reservation is on
			keys := func(ls []*registrypb.LinkBandwidth) []string {
				var k []string
				for _, l := range ls {
					k = append(k, l.GetLinkKey())
				}
				return k
			}
			for r := 0; r < rounds; r++ {
				ctx := as(fmt.Sprintf("agent-%d", w))
				var err error
				switch op := rng.Intn(4); {
				case !held || op == 0:
					var resp *registrypb.ReserveResponse
					ls, prio := pick(), uint32(rng.Intn(8))
					resp, err = e.svc.Reserve(ctx, &registrypb.ReserveRequest{Owner: owner, Links: ls,
						SetupPriority: prio, HoldPriority: prio})
					if err == nil && resp.GetReservation() != nil {
						held, mine = true, keys(ls)
					} else if status.Code(err) == codes.AlreadyExists {
						err = nil
					}
				case op == 1:
					var ls []*registrypb.LinkBandwidth
					for _, k := range mine {
						ls = append(ls, lb(k, uint64(1+rng.Intn(150))))
					}
					_, err = e.svc.Resize(ctx, &registrypb.ResizeRequest{Owner: owner, Links: ls})
					if status.Code(err) == codes.NotFound {
						err = nil // preempted by another worker meanwhile
						held = false
					}
				case op == 2:
					ls := pick()
					var resp *registrypb.MoveResponse
					resp, err = e.svc.Move(ctx, &registrypb.MoveRequest{Owner: owner, NewLinks: ls})
					if status.Code(err) == codes.NotFound {
						err, held = nil, false
					} else if err == nil && resp.GetReservation() != nil {
						mine = keys(ls)
					}
				default:
					_, err = e.svc.Release(ctx, &registrypb.ReleaseRequest{Owner: owner})
					held = false
					if status.Code(err) == codes.NotFound {
						err = nil
					}
				}
				if err != nil {
					t.Errorf("worker %d round %d: %v", w, r, err)
					return
				}
				if w == 0 && r == rounds/2 {
					lateOnce.Do(func() { late = e.watch(nil) })
				}
			}
		}(w)
	}
	wg.Wait()
	e.sync()
	if late == nil {
		t.Fatal("the late watcher never started")
	}
	want := e.dbView()
	early.until("the early watcher to converge", func(v map[string]linkState) bool { return sameView(v, want) })
	late.first()
	late.until("the late watcher to converge", func(v map[string]linkState) bool { return sameView(v, want) })
}

func TestSlowWatcherIsDroppedWithoutDelayingCommits(t *testing.T) {
	e := newEnvOpts(t, Options{WatcherMaxLinks: 2})
	e.run()
	block := make(chan struct{})
	slow := e.watch(block)
	fast := e.watch(nil)
	fast.first()

	// Every Reserve touches a different link, so the slow watcher's pending
	// set outgrows its bound while its Send is stuck. The commits finish.
	for i := 0; i < 6; i++ {
		l := fmt.Sprintf("S%d", i)
		e.mustReserve(class(fmt.Sprintf("c%d", i)), 3, 3, lbc(l, 1, 100))
		fast.until(l, func(v map[string]linkState) bool { return v[l].avail[7] == 99 })
	}
	e.sync()
	// Its handler is parked in Send; let it go and it sees the drop.
	close(block)
	select {
	case err := <-slow.done:
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("slow watcher ended with %v, want ResourceExhausted", err)
		}
	case <-time.After(guard):
		t.Fatal("the slow watcher was not dropped")
	}
	if got := e.svc.Metrics().Snapshot().WatchersDropped; got != 1 {
		t.Errorf("watchers dropped = %d, want 1", got)
	}
	// The fast watcher saw all of it.
	want := e.dbView()
	fast.until("the fast watcher to converge", func(v map[string]linkState) bool { return sameView(v, want) })

	// Reconnecting gives a fresh snapshot of everything.
	again := e.watch(nil)
	again.first()
	if !sameView(again.view, want) {
		t.Errorf("reconnect snapshot = %v, want %v", again.view, want)
	}
}

// eventStream is a WatchPreemptions server stream the test reads.
type eventStream struct {
	grpc.ServerStream
	ctx context.Context
	out chan *registrypb.WatchPreemptionsResponse
}

func (s *eventStream) Context() context.Context { return s.ctx }

// SendHeader is the server telling the client the subscription is live.
func (s *eventStream) SendHeader(metadata.MD) error { return nil }
func (s *eventStream) Send(m *registrypb.WatchPreemptionsResponse) error {
	s.out <- m
	return nil
}

type eventClient struct {
	st   *eventStream
	done chan error
}

func (e *env) watchEvents() *eventClient {
	e.t.Helper()
	before := e.svc.events.count()
	ctx, cancel := context.WithCancel(context.Background())
	st := &eventStream{ctx: ctx, out: make(chan *registrypb.WatchPreemptionsResponse, 1024)}
	c := &eventClient{st: st, done: make(chan error, 1)}
	go func() { c.done <- e.svc.WatchPreemptions(&registrypb.WatchPreemptionsRequest{}, st) }()
	e.t.Cleanup(cancel)
	// Subscription happens inside the handler goroutine; wait for it, so an
	// event is never created before the subscription starts.
	deadline := time.After(guard)
	for e.svc.events.count() <= before {
		select {
		case err := <-c.done:
			e.t.Fatalf("WatchPreemptions ended early: %v", err)
		case <-deadline:
			e.t.Fatal("the event watcher never subscribed")
		default:
		}
	}
	return c
}

func (c *eventClient) next(t *testing.T) *registrypb.WatchPreemptionsResponse {
	t.Helper()
	select {
	case m := <-c.st.out:
		return m
	case err := <-c.done:
		t.Fatalf("stream ended (%v) while waiting for an event", err)
	case <-time.After(guard):
		t.Fatal("no event")
	}
	return nil
}

func TestPreemptionAndExpiryReachWatchPreemptions(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.mustReserve(class("old"), 6, 6, lbc("A", 80, 100), lbc("B", 10, 100))
	end := timestamppb.New(e.clk.now().Add(time.Minute))
	if r, err := e.svc.Reserve(as("agent-a"), &registrypb.ReserveRequest{Owner: pol(1, "2001:db8::9"),
		Links: []*registrypb.LinkBandwidth{lbc("C", 5, 100)}, SetupPriority: 5, HoldPriority: 5, EndTime: end}); err != nil || r.GetReservation() == nil {
		t.Fatalf("Reserve with an end time: %v %v", r, err)
	}
	one, two := e.watchEvents(), e.watchEvents()

	// A stronger reservation preempts "old" on A.
	e.mustReserve(class("strong"), 2, 2, lb("A", 50))
	for _, c := range []*eventClient{one, two} {
		m := c.next(t)
		if m.GetReason() != commonpb.Reason_REASON_PREEMPTED || m.PreemptingPriority == nil || m.GetPreemptingPriority() != 2 ||
			m.GetOwner().GetPathClass().GetClassId() != "old" || len(m.GetLinkKeys()) != 2 {
			t.Errorf("preemption event = %v", m)
		}
	}
	if !e.holds(class("strong")) || e.holds(class("old")) {
		t.Error("preemption did not apply")
	}

	// Then the lease on the policy passes.
	e.clk.advance(time.Minute)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Expired != 1 {
		t.Fatalf("Sweep = %+v, %v; want one expired", res, err)
	}
	for _, c := range []*eventClient{one, two} {
		m := c.next(t)
		if m.GetReason() != commonpb.Reason_REASON_LEASE_EXPIRED || m.PreemptingPriority != nil ||
			m.GetOwner().GetSrPolicy().GetColor() != 1 || len(m.GetLinkKeys()) != 1 || m.GetLinkKeys()[0] != "C" {
			t.Errorf("expiry event = %v", m)
		}
	}
	if e.holds(pol(1, "2001:db8::9")) || e.held("C") != 0 {
		t.Error("the expired reservation still holds bandwidth")
	}
	if got := e.svc.Metrics().Snapshot(); got.ReservationsExpired != 1 || got.EventsStreamed != 4 {
		t.Errorf("metrics = %+v, want 1 expired and 4 events streamed", got)
	}

	// A subscriber that joins later gets only what happens after it joined.
	late := e.watchEvents()
	select {
	case m := <-late.st.out:
		t.Errorf("a late subscriber received an old event: %v", m)
	default:
	}
}

func TestExpiryRestoresAvailability(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.setCapacity("A", 100)
	w := e.watch(nil)
	w.first()
	end := timestamppb.New(e.clk.now().Add(time.Minute))
	if r, err := e.svc.Reserve(as("a"), &registrypb.ReserveRequest{Owner: class("x"), Links: []*registrypb.LinkBandwidth{lb("A", 40)},
		SetupPriority: 3, HoldPriority: 3, EndTime: end}); err != nil || r.GetReservation() == nil {
		t.Fatalf("%v %v", r, err)
	}
	w.until("40 held", func(v map[string]linkState) bool { return v["A"].avail[7] == 60 })
	e.clk.advance(time.Minute)
	if _, err := e.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.until("100 available again", func(v map[string]linkState) bool { return v["A"].avail[7] == 100 })
}

func TestSweepReleasesOnlyExpiredAndInBatches(t *testing.T) {
	e := newEnvOpts(t, Options{BatchSize: 2})
	e.setCapacity("A", 1000)
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(e.clk.now().Add(d)) }
	for i, d := range []time.Duration{time.Minute, time.Minute, time.Minute, time.Minute, time.Minute, 2 * time.Minute} {
		r, err := e.svc.Reserve(as("a"), &registrypb.ReserveRequest{Owner: class(fmt.Sprintf("r%d", i)),
			Links: []*registrypb.LinkBandwidth{lb("A", 10)}, SetupPriority: 3, HoldPriority: 3, EndTime: at(d)})
		if err != nil || r.GetReservation() == nil {
			t.Fatalf("%v %v", r, err)
		}
	}
	e.mustReserve(class("forever"), 3, 3, lb("A", 10)) // no end time

	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Expired != 0 {
		t.Fatalf("Sweep before any end time = %+v, %v", res, err)
	}
	// Exactly at the end time counts as expired.
	e.clk.advance(time.Minute)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Expired != 5 {
		t.Fatalf("Sweep = %+v, %v; want 5 expired across three batches", res, err)
	}
	if !e.holds(class("r5")) || !e.holds(class("forever")) || e.held("A") != 20 {
		t.Errorf("a reservation that had not expired was released; held = %d", e.held("A"))
	}
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Expired != 0 {
		t.Errorf("a second Sweep = %+v, %v; want nothing to do", res, err)
	}
}

func TestSweepPrunesOldEvents(t *testing.T) {
	e := newEnvOpts(t, Options{EventRetention: time.Hour, BatchSize: 2})
	for i := 0; i < 3; i++ {
		l := fmt.Sprintf("L%d", i)
		e.mustReserve(class(fmt.Sprintf("w%d", i)), 6, 6, lbc(l, 100, 100))
		e.mustReserve(class(fmt.Sprintf("s%d", i)), 2, 2, lb(l, 100))
	}
	if n := len(e.events()); n != 3 {
		t.Fatalf("events = %d, want 3", n)
	}
	e.clk.advance(time.Hour - time.Second)
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Pruned != 0 {
		t.Fatalf("Sweep inside the retention = %+v, %v", res, err)
	}
	e.clk.advance(2 * time.Second)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Pruned != 3 || len(e.events()) != 0 {
		t.Fatalf("Sweep past the retention = %+v, %v; events left %d", res, err, len(e.events()))
	}
	if got := e.svc.Metrics().Snapshot().EventsPruned; got != 3 {
		t.Errorf("events pruned = %d, want 3", got)
	}
}

func TestSweepDoesNotRaceRelease(t *testing.T) {
	e := newEnv(t)
	e.run()
	e.setCapacity("A", 1000)
	const n = 20
	for i := 0; i < n; i++ {
		end := timestamppb.New(e.clk.now().Add(time.Minute))
		r, err := e.svc.Reserve(as("a"), &registrypb.ReserveRequest{Owner: class(fmt.Sprintf("r%d", i)),
			Links: []*registrypb.LinkBandwidth{lb("A", 10)}, SetupPriority: 3, HoldPriority: 3, EndTime: end})
		if err != nil || r.GetReservation() == nil {
			t.Fatalf("%v %v", r, err)
		}
	}
	e.clk.advance(time.Minute)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			// A holder's own release may lose to the sweep: NotFound is fine.
			if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: class(fmt.Sprintf("r%d", i))}); err != nil && status.Code(err) != codes.NotFound {
				t.Errorf("Release: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 3; i++ {
			if _, err := e.svc.Sweep(context.Background()); err != nil {
				t.Errorf("Sweep: %v", err)
			}
		}
	}()
	wg.Wait()
	if e.held("A") != 0 {
		t.Errorf("held = %d, want everything released", e.held("A"))
	}
	if got := len(e.events()); got != int(e.svc.Metrics().Snapshot().ReservationsExpired) {
		t.Errorf("%d events for %d expiries", got, e.svc.Metrics().Snapshot().ReservationsExpired)
	}
}

func TestShutdownEndsStreamsCleanly(t *testing.T) {
	e := newEnv(t)
	stop := e.run()
	w := e.watch(nil)
	w.first()
	ev := e.watchEvents()

	stop()
	for name, done := range map[string]chan error{"WatchAvailable": w.done, "WatchPreemptions": ev.done} {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("%s ended with %v, want a clean end", name, err)
			}
		case <-time.After(guard):
			t.Errorf("%s did not end at shutdown", name)
		}
	}
	// A stream opened after shutdown is told to go elsewhere.
	late := e.watch(nil)
	select {
	case err := <-late.done:
		if status.Code(err) != codes.Unavailable {
			t.Errorf("a stream after shutdown ended with %v, want Unavailable", err)
		}
	case <-time.After(guard):
		t.Error("a stream after shutdown did not end")
	}
}

// cut reports a capacity for a link, as an agent's reservation would, and
// releases what it reserved if the report left room for it.
func (e *env) cut(link string, capacity uint64) {
	e.t.Helper()
	o := class(fmt.Sprintf("cut-%s-%d", link, capacity))
	if r := e.reserve(o, 7, 7, lbc(link, 1, capacity)); r.GetReservation() != nil {
		if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: o}); err != nil {
			e.t.Fatal(err)
		}
	}
}

func (e *env) since(link string) *time.Time {
	e.t.Helper()
	var t *time.Time
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT oversubscribed_since FROM links WHERE link_key = $1`, link).Scan(&t); err != nil {
		e.t.Fatal(err)
	}
	return t
}

// holdDownSetup holds 30 each for old-weak, new-weak (also on B) and strong on A.
func holdDownSetup(e *env) {
	e.mustReserve(class("old-weak"), 6, 6, lbc("A", 30, 100))
	e.clk.advance(time.Second)
	e.mustReserve(class("new-weak"), 6, 6, lb("A", 30), lbc("B", 30, 100))
	e.mustReserve(class("strong"), 2, 2, lb("A", 30))
}

func TestHoldDownShortDipPreemptsNothing(t *testing.T) {
	e := newEnv(t)
	holdDownSetup(e)
	e.cut("A", 65)
	if e.since("A") == nil {
		t.Fatal("the shortfall was not recorded")
	}
	e.clk.advance(2 * time.Minute)
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Fatalf("Sweep during the hold-down = %+v, %v", res, err)
	}
	// Capacity recovers: the timer is cancelled, and a later dip starts over.
	e.cut("A", 100)
	if e.since("A") != nil {
		t.Error("recovery did not cancel the hold-down")
	}
	e.clk.advance(10 * time.Minute)
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Fatalf("Sweep after recovery = %+v, %v", res, err)
	}
	e.cut("A", 65)
	e.clk.advance(4 * time.Minute)
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Fatalf("Sweep 4 minutes into a new dip = %+v, %v; the old timer was not cleared", res, err)
	}
	if len(e.events()) != 0 {
		t.Error("an event was written though nothing was preempted")
	}
}

func TestHoldDownPreemptsWeakestUntilItFits(t *testing.T) {
	e := newEnv(t)
	e.run()
	holdDownSetup(e)
	w := e.watch(nil)
	w.first()
	ev := e.watchEvents()
	e.cut("A", 65) // held 90: 25 over
	if r := e.reserve(class("more"), 2, 2, lb("A", 1)); r.GetReservation() != nil {
		t.Fatal("a new reservation was granted on an oversubscribed link")
	}

	e.clk.advance(5*time.Minute - time.Second)
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Fatalf("Sweep one second early = %+v, %v", res, err)
	}
	e.clk.advance(time.Second)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Preempted != 1 {
		t.Fatalf("Sweep at the hold-down = %+v, %v; want one preempted", res, err)
	}
	// Weakest hold first, newest first among equals: new-weak, and then 60 fits.
	if e.holds(class("new-weak")) || !e.holds(class("old-weak")) || !e.holds(class("strong")) {
		t.Error("the victim was not exactly new-weak")
	}
	if e.held("A") != 60 || e.held("B") != 0 {
		t.Errorf("held A=%d B=%d, want 60 and 0 (the victim leaves all its links)", e.held("A"), e.held("B"))
	}
	m := ev.next(t)
	if m.GetReason() != commonpb.Reason_REASON_PREEMPTED || m.PreemptingPriority != nil ||
		m.GetOwner().GetPathClass().GetClassId() != "new-weak" || len(m.GetLinkKeys()) != 2 {
		t.Errorf("event = %v", m)
	}
	rows := e.events()
	if len(rows) != 1 || rows[0].priority != -1 || rows[0].reason != int16(commonpb.Reason_REASON_PREEMPTED) {
		t.Errorf("event rows = %+v, want one preemption with no preempting priority", rows)
	}
	w.until("B restored and A reduced", func(v map[string]linkState) bool { return v["B"].avail[7] == 100 && v["A"].avail[7] == 5 })
	if e.since("A") != nil {
		t.Error("the hold-down is still recorded after the link fits")
	}
	if got := e.svc.Metrics().Snapshot().Preemptions; got != 1 {
		t.Errorf("preemptions = %d, want 1", got)
	}
	// Nothing more to do, and nothing repeats.
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Errorf("a second Sweep = %+v, %v", res, err)
	}
}

func TestHoldDownPersistentCutPreemptsSeveral(t *testing.T) {
	e := newEnv(t)
	holdDownSetup(e)
	e.cut("A", 40) // held 90, so new-weak and old-weak go, strong stays
	e.clk.advance(5 * time.Minute)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Preempted != 2 {
		t.Fatalf("Sweep = %+v, %v; want two preempted", res, err)
	}
	if !e.holds(class("strong")) || e.holds(class("old-weak")) || e.holds(class("new-weak")) || e.held("A") != 30 {
		t.Errorf("held = %d; the wrong reservations were preempted", e.held("A"))
	}
	rows := e.events()
	if len(rows) != 2 || rows[0].ownerKey != "new-weak" || rows[1].ownerKey != "old-weak" {
		t.Errorf("events = %+v, want new-weak then old-weak", rows)
	}
}

func TestHoldDownSurvivesARestart(t *testing.T) {
	e := newEnv(t)
	holdDownSetup(e)
	e.cut("A", 65)
	e.clk.advance(4 * time.Minute)
	e.open(Options{}) // the registry restarts: nothing in memory carries over
	if res, err := e.svc.Sweep(context.Background()); err != nil || res.Preempted != 0 {
		t.Fatalf("Sweep after the restart, before the hold-down = %+v, %v", res, err)
	}
	e.clk.advance(time.Minute)
	res, err := e.svc.Sweep(context.Background())
	if err != nil || res.Preempted != 1 {
		t.Fatalf("Sweep after the restart, at the hold-down = %+v, %v; the timer was reset", res, err)
	}
}

func TestSweepRunsTheOtherServicesHousekeeping(t *testing.T) {
	var got []time.Time
	fail := errors.New("housekeeping failed")
	var failNext bool
	e := newEnvOpts(t, Options{AlsoSweep: []func(context.Context, time.Time) error{
		func(_ context.Context, now time.Time) error {
			got = append(got, now)
			if failNext {
				return fail
			}
			return nil
		}}})
	if _, err := e.svc.Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Equal(e.clk.now()) {
		t.Fatalf("housekeeping ran at %v, want once at the sweep's time", got)
	}
	failNext = true
	if _, err := e.svc.Sweep(context.Background()); !errors.Is(err, fail) {
		t.Errorf("Sweep = %v, want the housekeeping error", err)
	}
}
