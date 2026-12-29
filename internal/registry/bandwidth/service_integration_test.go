// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package bandwidth

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

// The tests need a Postgres given as DDTE_TEST_POSTGRES_DSN. Each test works
// in its own schema, and time comes from a clock the test moves by hand.
const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

var schemaCounter atomic.Int64

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t      *testing.T
	svc    *Service
	st     *store.Store
	clk    *clock
	dsn    string
	schema string
}

func newEnv(t *testing.T) *env { return newEnvOpts(t, Options{}) }

func newEnvOpts(t *testing.T, opts Options) *env {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		t.Fatalf("set %s to run the registry integration tests", dsnEnv)
	}
	schema := fmt.Sprintf("bw_%d_%d", os.Getpid(), schemaCounter.Add(1))
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), dsn)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	})
	e := &env{t: t, dsn: dsn, schema: schema,
		clk: &clock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}}
	e.open(opts)
	return e
}

// open (re)opens the registry's store and service on the env's schema and
// clock, as a restarted registry would.
func (e *env) open(opts Options) {
	e.t.Helper()
	if opts.Tick == nil {
		opts.Tick = func(time.Duration) (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	}
	st, err := store.Open(context.Background(), store.Options{DSN: e.dsn, Schema: e.schema, Now: e.clk.now})
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(st.Close)
	e.st = st
	e.svc = NewWith(st, slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
}

func pol(color uint32, endpoint string) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{
		SrPolicy: &commonpb.SrPolicyKey{Headend: "2001:db8::1", Color: color, Endpoint: endpoint}}}
}

func class(id string) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_PathClass{
		PathClass: &commonpb.PathClassKey{ClassId: id}}}
}

// lbc is lb with a capacity report.
func lbc(key string, bps, capacity uint64) *registrypb.LinkBandwidth {
	l := lb(key, bps)
	l.LinkCapacityBps = &capacity
	return l
}

func as(agent string) context.Context {
	return caller.NewContext(context.Background(), caller.Caller{ID: agent, Agent: true})
}

func (e *env) reserve(owner *commonpb.ReservationOwner, setup, hold uint32, links ...*registrypb.LinkBandwidth) *registrypb.ReserveResponse {
	e.t.Helper()
	r, err := e.svc.Reserve(as("agent-a"), &registrypb.ReserveRequest{Owner: owner, Links: links, SetupPriority: setup, HoldPriority: hold})
	if err != nil {
		e.t.Fatalf("Reserve: %v", err)
	}
	return r
}

func (e *env) mustReserve(owner *commonpb.ReservationOwner, setup, hold uint32, links ...*registrypb.LinkBandwidth) {
	e.t.Helper()
	if r := e.reserve(owner, setup, hold, links...); r.GetReservation() == nil {
		e.t.Fatalf("Reserve was refused: %v", r.GetRefusal())
	}
}

// setCapacity reports a capacity by itself: a Reserve of the smallest amount
// would hold bandwidth, so a throwaway owner reserves and releases.
func (e *env) setCapacity(link string, capacity uint64) {
	e.t.Helper()
	o := class("capacity-setter-" + link)
	e.mustReserve(o, 7, 7, lbc(link, 1, capacity))
	if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: o}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) held(link string) uint64 {
	e.t.Helper()
	var n int64
	err := e.st.Pool().QueryRow(context.Background(),
		`SELECT coalesce(sum(bandwidth_bps), 0) FROM reservation_links WHERE link_key = $1`, link).Scan(&n)
	if err != nil {
		e.t.Fatal(err)
	}
	return uint64(n)
}

func (e *env) holds(o *commonpb.ReservationOwner) bool {
	e.t.Helper()
	r, err := e.svc.Confirm(context.Background(), &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{o}})
	if err != nil {
		e.t.Fatal(err)
	}
	return len(r.GetConfirmed()) == 1
}

func shortfalls(r *registrypb.Refusal) map[string]uint64 {
	m := map[string]uint64{}
	for _, s := range r.GetShortfalls() {
		m[s.GetLinkKey()] = s.GetAvailableBps()
	}
	return m
}

type eventRow struct {
	ownerKey string
	priority int16
	links    []string
	reason   int16
}

func (e *env) events() []eventRow {
	e.t.Helper()
	rs, err := e.st.Pool().Query(context.Background(),
		`SELECT owner_key, coalesce(preempting_priority, -1), link_keys, reason FROM reservation_events ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rs.Close()
	var out []eventRow
	for rs.Next() {
		var ev eventRow
		if err := rs.Scan(&ev.ownerKey, &ev.priority, &ev.links, &ev.reason); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, ev)
	}
	return out
}

func TestReserveNeedsAReportedCapacity(t *testing.T) {
	e := newEnv(t)
	r := e.reserve(class("c1"), 4, 4, lb("A", 10))
	if got := shortfalls(r.GetRefusal()); len(got) != 1 || got["A"] != 0 {
		t.Fatalf("a link with no capacity ever reported: refusal %v, want a shortfall on A with 0 available", r)
	}
	if e.holds(class("c1")) {
		t.Fatal("a refused Reserve left a reservation")
	}
	snap := e.svc.Metrics().Snapshot()
	if snap.Refusals[ReasonNoCapacity] != 1 || snap.Requests["Reserve"] != 1 || snap.Admissions["Reserve"] != 0 {
		t.Errorf("metrics = %+v", snap)
	}
}

func TestReserveRecordsTheReservationAndTheCapacityReport(t *testing.T) {
	e := newEnv(t)
	r := e.reserve(pol(100, "2001:db8::2"), 4, 3, lbc("A", 40, 100), lbc("B", 40, 50))
	res := r.GetReservation()
	if res == nil {
		t.Fatalf("refused: %v", r.GetRefusal())
	}
	if res.GetRevision() != 1 || res.GetSetupPriority() != 4 || res.GetHoldPriority() != 3 || len(res.GetLinks()) != 2 {
		t.Errorf("reservation = %v", res)
	}
	var by string
	var changes int64
	var c int64
	if err := e.st.Pool().QueryRow(context.Background(),
		`SELECT capacity_bps, capacity_reported_by, capacity_changes FROM links WHERE link_key = 'A'`).Scan(&c, &by, &changes); err != nil {
		t.Fatal(err)
	}
	if c != 100 || by != "agent-a" || changes != 1 {
		t.Errorf("link A = %d by %q after %d changes", c, by, changes)
	}
	var lastBy string
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT last_changed_by FROM reservations`).Scan(&lastBy); err != nil || lastBy != "agent-a" {
		t.Errorf("last_changed_by = %q, %v", lastBy, err)
	}

	// The latest report wins and every change is counted by agent; the same
	// value again is no change.
	if _, err := e.svc.Resize(as("agent-b"), &registrypb.ResizeRequest{Owner: pol(100, "2001:db8::2"),
		Links: []*registrypb.LinkBandwidth{lbc("A", 30, 120), lbc("B", 30, 50)}}); err != nil {
		t.Fatal(err)
	}
	snap := e.svc.Metrics().Snapshot()
	if snap.CapacityChanges["agent-a"] != 2 || snap.CapacityChanges["agent-b"] != 1 {
		t.Errorf("capacity changes = %v", snap.CapacityChanges)
	}
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT capacity_bps, revision FROM links, reservations WHERE link_key = 'A'`).Scan(&c, &changes); err != nil || c != 120 || changes != 2 {
		t.Errorf("capacity %d revision %d, %v; want 120 and 2", c, changes, err)
	}
}

func TestReserveUsesTheFullCapacityAndNoMore(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("c1"), 4, 4, lbc("A", 60, 100))
	if got := shortfalls(e.reserve(class("c2"), 4, 4, lb("A", 41)).GetRefusal()); got["A"] != 40 {
		t.Errorf("available = %v, want 40 on A", got)
	}
	e.mustReserve(class("c2"), 4, 4, lb("A", 40))
	if e.held("A") != 100 {
		t.Errorf("held = %d, want 100", e.held("A"))
	}
}

func TestOwnerSpellingsAreOneOwner(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(pol(100, "2001:db8::2"), 4, 4, lbc("A", 10, 100))
	_, err := e.svc.Reserve(context.Background(), &registrypb.ReserveRequest{
		Owner: &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{SrPolicy: &commonpb.SrPolicyKey{
			Headend: "2001:0DB8:0000:0000:0000:0000:0000:0001", Color: 100, Endpoint: "2001:db8:0:0:0:0:0:2"}}},
		Links: []*registrypb.LinkBandwidth{lb("A", 10)}, SetupPriority: 4, HoldPriority: 4})
	wantCode(t, err, codes.AlreadyExists, commonpb.Reason_REASON_INVALID_REQUEST)
	if e.held("A") != 10 {
		t.Errorf("held = %d after a duplicate, want 10", e.held("A"))
	}
	// A different color is a different owner.
	e.mustReserve(pol(101, "2001:db8::2"), 4, 4, lb("A", 10))
	// Path classes are their ID.
	e.mustReserve(class("gold"), 4, 4, lb("A", 10))
	_, err = e.svc.Reserve(context.Background(), &registrypb.ReserveRequest{Owner: class("gold"),
		Links: []*registrypb.LinkBandwidth{lb("A", 10)}, SetupPriority: 4, HoldPriority: 4})
	wantCode(t, err, codes.AlreadyExists, commonpb.Reason_REASON_INVALID_REQUEST)
}

func TestPreemptionTakesTheWeakestNewestFirstAndIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("old-weak"), 6, 6, lbc("A", 30, 100))
	e.clk.advance(time.Second)
	e.mustReserve(class("new-weak"), 6, 6, lb("A", 30))
	e.clk.advance(time.Second)
	e.mustReserve(class("mid"), 5, 5, lb("A", 30))
	e.mustReserve(class("strong"), 1, 1, lb("A", 10))

	// 100 held of 100. A setup-2 request for 20 needs 20 freed: the weakest
	// hold (6) goes first, and among equals the newest, so new-weak alone.
	if r := e.reserve(class("p"), 2, 2, lb("A", 20)); r.GetReservation() == nil {
		t.Fatalf("refused: %v", r.GetRefusal())
	}
	if e.holds(class("new-weak")) || !e.holds(class("old-weak")) || !e.holds(class("mid")) || !e.holds(class("strong")) {
		t.Error("the victim was not exactly new-weak")
	}
	// 20 more: 10 are free after new-weak's 30 less p's 20, so old-weak goes.
	if r := e.reserve(class("p2"), 2, 2, lb("A", 20)); r.GetReservation() == nil {
		t.Fatalf("refused: %v", r.GetRefusal())
	}
	if e.holds(class("old-weak")) || !e.holds(class("mid")) || !e.holds(class("strong")) || !e.holds(class("p")) {
		t.Error("the second victim was not exactly old-weak")
	}
	if e.held("A") != 30+10+20+20 {
		t.Errorf("held = %d, want 80", e.held("A"))
	}
	evs := e.events()
	if len(evs) != 2 || evs[0].ownerKey != "new-weak" || evs[1].ownerKey != "old-weak" {
		t.Fatalf("events = %+v, want new-weak then old-weak", evs)
	}
	for _, ev := range evs {
		if ev.priority != 2 || ev.reason != int16(commonpb.Reason_REASON_PREEMPTED) || len(ev.links) != 1 || ev.links[0] != "A" {
			t.Errorf("event = %+v", ev)
		}
	}
	if got := e.svc.Metrics().Snapshot().Preemptions; got != 2 {
		t.Errorf("preemptions = %d, want 2", got)
	}
}

func TestEqualPriorityIsNeverPreempted(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("a"), 3, 3, lbc("A", 100, 100))
	r := e.reserve(class("b"), 3, 3, lb("A", 1))
	if got := shortfalls(r.GetRefusal()); got["A"] != 0 {
		t.Fatalf("refusal = %v, want 0 available", r)
	}
	if !e.holds(class("a")) || len(e.events()) != 0 {
		t.Error("an equal-priority reservation was preempted")
	}
}

func TestPreemptionIsAllOrNone(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("weak"), 6, 6, lbc("A", 100, 100))
	e.mustReserve(class("strong"), 1, 1, lbc("B", 100, 100))
	// A could be had by preempting weak; B cannot, as strong is stronger.
	r := e.reserve(class("p"), 3, 3, lb("A", 50), lb("B", 50))
	got := shortfalls(r.GetRefusal())
	if len(got) != 1 || got["B"] != 0 {
		t.Fatalf("shortfalls = %v, want only B", got)
	}
	if !e.holds(class("weak")) || e.held("A") != 100 || len(e.events()) != 0 {
		t.Error("a refused request preempted something")
	}
}

func TestEveryShortLinkIsNamed(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("a"), 1, 1, lbc("A", 90, 100), lbc("B", 80, 100))
	got := shortfalls(e.reserve(class("p"), 2, 2, lb("A", 20), lb("B", 30), lbc("C", 5, 100)).GetRefusal())
	if len(got) != 2 || got["A"] != 10 || got["B"] != 20 {
		t.Errorf("shortfalls = %v, want A:10 and B:20", got)
	}
}

func TestPreemptionReleasesTheVictimOnAllItsLinks(t *testing.T) {
	e := newEnv(t)
	e.mustReserve(class("victim"), 6, 6, lbc("A", 50, 100), lbc("B", 50, 100), lbc("C", 50, 100))
	e.mustReserve(class("p"), 1, 1, lbc("A", 100, 100)) // preempts on A only
	if e.holds(class("victim")) || e.held("B") != 0 || e.held("C") != 0 {
		t.Errorf("the victim keeps bandwidth on B or C: %d, %d", e.held("B"), e.held("C"))
	}
	if evs := e.events(); len(evs) != 1 || len(evs[0].links) != 3 {
		t.Errorf("events = %+v, want one naming all three links", evs)
	}
}

func TestResize(t *testing.T) {
	e := newEnv(t)
	o := class("r")
	e.mustReserve(o, 3, 3, lbc("A", 40, 100))
	e.mustReserve(class("weak"), 5, 5, lb("A", 60))

	// Up, at the reservation's own setup priority, preempting the weak one.
	r, err := e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("A", 100)}})
	if err != nil || r.GetReservation() == nil || r.GetReservation().GetRevision() != 2 {
		t.Fatalf("Resize up = %v, %v", r, err)
	}
	if e.holds(class("weak")) || e.held("A") != 100 {
		t.Errorf("the weak reservation survives or held = %d", e.held("A"))
	}
	// Down always succeeds, even where an equal-priority holder fills the rest.
	r, err = e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("A", 10)}})
	if err != nil || r.GetReservation() == nil || e.held("A") != 10 {
		t.Fatalf("Resize down = %v, %v, held %d", r, err, e.held("A"))
	}
	// Up past a stronger holder is refused and changes nothing.
	e.mustReserve(class("strong"), 1, 1, lb("A", 85))
	r, err = e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("A", 50)}})
	if err != nil || shortfalls(r.GetRefusal())["A"] != 15 || e.held("A") != 95 {
		t.Fatalf("Resize up refused = %v, %v, held %d", r, err, e.held("A"))
	}
	// Resizing what is not held, or onto other links, is an error.
	_, err = e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: class("none"), Links: []*registrypb.LinkBandwidth{lb("A", 1)}})
	wantCode(t, err, codes.NotFound, commonpb.Reason_REASON_INVALID_REQUEST)
	_, err = e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("Z", 1)}})
	wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
}

func TestMoveCountsSharedLinksOnceAndBreaksAfterMaking(t *testing.T) {
	e := newEnv(t)
	o := class("m")
	e.mustReserve(o, 3, 3, lbc("A", 100, 100), lbc("B", 100, 100))
	// A is shared with the old path, so it counts once: 100 stays 100, not 200.
	r, err := e.svc.Move(context.Background(), &registrypb.MoveRequest{Owner: o,
		NewLinks: []*registrypb.LinkBandwidth{lb("A", 100), lbc("C", 100, 100)}})
	if err != nil || r.GetReservation() == nil {
		t.Fatalf("Move = %v, %v", r, err)
	}
	if e.held("A") != 100 || e.held("B") != 0 || e.held("C") != 100 {
		t.Errorf("held A,B,C = %d,%d,%d; want 100,0,100", e.held("A"), e.held("B"), e.held("C"))
	}
	if r.GetReservation().GetRevision() != 2 {
		t.Errorf("revision = %d, want 2", r.GetReservation().GetRevision())
	}
}

func TestMoveRefusedLeavesTheOldReservationUntouched(t *testing.T) {
	e := newEnv(t)
	o := class("m")
	e.mustReserve(o, 3, 3, lbc("A", 50, 100))
	e.mustReserve(class("strong"), 1, 1, lbc("C", 100, 100))
	e.mustReserve(class("weak"), 6, 6, lbc("D", 100, 100))

	// C cannot be had (stronger holder); D could, by preempting weak. All or
	// none: neither happens, and the old path stays.
	r, err := e.svc.Move(context.Background(), &registrypb.MoveRequest{Owner: o,
		NewLinks: []*registrypb.LinkBandwidth{lb("C", 50), lb("D", 50)}})
	if err != nil {
		t.Fatal(err)
	}
	if got := shortfalls(r.GetRefusal()); len(got) != 1 || got["C"] != 0 {
		t.Fatalf("shortfalls = %v, want only C", got)
	}
	if e.held("A") != 50 || !e.holds(o) || !e.holds(class("weak")) || e.held("D") != 100 || len(e.events()) != 0 {
		t.Error("a refused Move changed something")
	}
	var rev int64
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT revision FROM reservations WHERE owner_key = 'm'`).Scan(&rev); err != nil || rev != 1 {
		t.Errorf("revision = %d, %v; want 1", rev, err)
	}
	// Moving what is not held.
	_, err = e.svc.Move(context.Background(), &registrypb.MoveRequest{Owner: class("none"), NewLinks: []*registrypb.LinkBandwidth{lb("A", 1)}})
	wantCode(t, err, codes.NotFound, commonpb.Reason_REASON_INVALID_REQUEST)
}

func TestMovePreemptsAtTheSetupPriority(t *testing.T) {
	e := newEnv(t)
	o := class("m")
	e.mustReserve(o, 2, 2, lbc("A", 50, 100))
	e.mustReserve(class("weak"), 6, 6, lbc("D", 100, 100))
	r, err := e.svc.Move(context.Background(), &registrypb.MoveRequest{Owner: o, NewLinks: []*registrypb.LinkBandwidth{lb("D", 60)}})
	if err != nil || r.GetReservation() == nil {
		t.Fatalf("Move = %v, %v", r, err)
	}
	if e.holds(class("weak")) || e.held("A") != 0 || e.held("D") != 60 {
		t.Errorf("held A,D = %d,%d", e.held("A"), e.held("D"))
	}
}

func TestCapacityFallingBelowHeldPreemptsNothingAndRefusesMore(t *testing.T) {
	e := newEnv(t)
	o := class("o")
	e.mustReserve(o, 3, 3, lbc("A", 80, 100))
	e.mustReserve(class("weak"), 6, 6, lb("A", 20))

	// A report of 50 leaves 100 held. Nothing is preempted.
	r := e.reserve(class("new"), 1, 1, lbc("A", 1, 50))
	if got := shortfalls(r.GetRefusal()); len(got) != 1 {
		t.Fatalf("a new reservation on an oversubscribed link: %v", r)
	}
	if !e.holds(o) || !e.holds(class("weak")) || e.held("A") != 100 || len(e.events()) != 0 {
		t.Error("the capacity fall preempted something")
	}
	if got := e.svc.Metrics().Snapshot(); got.OversubscribedLinks != 1 || got.Refusals[ReasonOversubscribed] != 1 {
		t.Errorf("metrics = %+v", got)
	}
	// A larger reservation is refused; a smaller one succeeds.
	r2, err := e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("A", 81)}})
	if err != nil || r2.GetRefusal() == nil {
		t.Fatalf("Resize up on an oversubscribed link = %v, %v", r2, err)
	}
	r2, err = e.svc.Resize(context.Background(), &registrypb.ResizeRequest{Owner: o, Links: []*registrypb.LinkBandwidth{lb("A", 40)}})
	if err != nil || r2.GetReservation() == nil {
		t.Fatalf("Resize down on an oversubscribed link = %v, %v", r2, err)
	}
	// 60 held of 50: still over, so still refused for new ones until it fits.
	if r := e.reserve(class("new2"), 1, 1, lb("A", 1)); r.GetRefusal() == nil {
		t.Error("a new reservation fit on a link still over capacity")
	}
	if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: class("weak")}); err != nil {
		t.Fatal(err)
	}
	e.mustReserve(class("new3"), 1, 1, lb("A", 10)) // 40 held of 50
}

func TestReleaseIsIdempotentAndConfirmChangesNothing(t *testing.T) {
	e := newEnv(t)
	a, b := class("a"), pol(7, "")
	e.mustReserve(a, 3, 3, lbc("A", 10, 100))
	conf := func() *registrypb.ConfirmResponse {
		r, err := e.svc.Confirm(context.Background(), &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{a, b, a}})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := conf(); len(r.GetConfirmed()) != 1 || len(r.GetMissing()) != 1 {
		t.Fatalf("Confirm = %v, want one confirmed and one missing", r)
	}
	if e.held("A") != 10 {
		t.Error("Confirm changed the registry")
	}
	for i := 0; i < 2; i++ {
		if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: a, Reason: commonpb.Reason_REASON_TOPOLOGY_CHANGED}); err != nil {
			t.Fatalf("Release %d: %v", i, err)
		}
	}
	if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: b}); err != nil {
		t.Fatalf("Release of an unknown owner: %v", err)
	}
	if r := conf(); len(r.GetConfirmed()) != 0 || len(r.GetMissing()) != 2 || e.held("A") != 0 {
		t.Errorf("after Release: %v, held %d", r, e.held("A"))
	}
}

func TestTimes(t *testing.T) {
	e := newEnv(t)
	now := e.clk.now()
	req := func(start, end *time.Time) *registrypb.ReserveRequest {
		r := &registrypb.ReserveRequest{Owner: class("t"), Links: []*registrypb.LinkBandwidth{lbc("A", 1, 10)}, SetupPriority: 3, HoldPriority: 3}
		if start != nil {
			r.StartTime = timestamppb.New(*start)
		}
		if end != nil {
			r.EndTime = timestamppb.New(*end)
		}
		return r
	}
	past, future := now.Add(-time.Second), now.Add(time.Hour)
	_, err := e.svc.Reserve(context.Background(), req(&future, nil))
	wantCode(t, err, codes.Unimplemented, commonpb.Reason_REASON_UNIMPLEMENTED)
	_, err = e.svc.Reserve(context.Background(), req(nil, &past))
	wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
	_, err = e.svc.Reserve(context.Background(), req(nil, &now))
	wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
	if e.holds(class("t")) {
		t.Fatal("a rejected request left a reservation")
	}
	r, err := e.svc.Reserve(context.Background(), req(nil, &future))
	if err != nil || r.GetReservation() == nil {
		t.Fatalf("Reserve with an end time = %v, %v", r, err)
	}
	if got := r.GetReservation().GetEndTime().AsTime(); !got.Equal(future) {
		t.Errorf("end time = %v, want %v", got, future)
	}
	var stored time.Time
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT end_time FROM reservations`).Scan(&stored); err != nil || !stored.Equal(future) {
		t.Errorf("stored end time = %v, %v", stored, err)
	}
}

func TestInvalidRequestsReserveNothing(t *testing.T) {
	e := newEnv(t)
	for name, req := range map[string]*registrypb.ReserveRequest{
		"hold weaker than setup": {Owner: class("x"), Links: []*registrypb.LinkBandwidth{lbc("A", 1, 10)}, SetupPriority: 2, HoldPriority: 5},
		"priority 8":             {Owner: class("x"), Links: []*registrypb.LinkBandwidth{lbc("A", 1, 10)}, SetupPriority: 8, HoldPriority: 8},
		"no links":               {Owner: class("x"), SetupPriority: 3, HoldPriority: 3},
		"zero amount":            {Owner: class("x"), Links: []*registrypb.LinkBandwidth{lbc("A", 0, 10)}, SetupPriority: 3, HoldPriority: 3},
		"over the bound":         {Owner: class("x"), Links: []*registrypb.LinkBandwidth{lbc("A", MaxBandwidthBps+1, 10)}, SetupPriority: 3, HoldPriority: 3},
		"no owner":               {Links: []*registrypb.LinkBandwidth{lbc("A", 1, 10)}, SetupPriority: 3, HoldPriority: 3},
	} {
		_, err := e.svc.Reserve(context.Background(), req)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		wantCode(t, err, codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST)
	}
	var n int
	if err := e.st.Pool().QueryRow(context.Background(), `SELECT count(*) FROM links`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rejected requests created %d link rows, %v", n, err)
	}
}

// TestConcurrentRequestsNeverOversubscribe has many requests contend for few
// links while checkers read the held sums: at no instant may a link hold more
// than its capacity, in total or at any priority. A reservation held at p only
// counts against requests that cannot preempt it, so the total bounds them all.
func TestConcurrentRequestsNeverOversubscribe(t *testing.T) {
	e := newEnv(t)
	const (
		workers  = 16
		rounds   = 40
		capacity = 100
	)
	links := []string{"L0", "L1", "L2", "L3"}
	for _, l := range links {
		e.setCapacity(l, capacity)
	}

	var done atomic.Bool
	var violations atomic.Int64
	var checkers sync.WaitGroup
	for i := 0; i < 2; i++ {
		checkers.Add(1)
		go func() {
			defer checkers.Done()
			for !done.Load() {
				rs, err := e.st.Pool().Query(context.Background(), `
					SELECT l.link_key, l.capacity_bps, coalesce(sum(rl.bandwidth_bps), 0)
					FROM links l LEFT JOIN reservation_links rl USING (link_key)
					GROUP BY l.link_key, l.capacity_bps`)
				if err != nil {
					t.Errorf("checker: %v", err)
					return
				}
				for rs.Next() {
					var k string
					var c, h int64
					if err := rs.Scan(&k, &c, &h); err != nil {
						t.Errorf("checker: %v", err)
					} else if h > c {
						violations.Add(1)
						t.Errorf("link %s holds %d of %d", k, h, c)
					}
				}
				rs.Close()
			}
		}()
	}

	var wg sync.WaitGroup
	var granted, refused atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			rng := rand.New(rand.NewSource(int64(w) + 1))
			owner := class(fmt.Sprintf("w%d", w))
			for r := 0; r < rounds; r++ {
				// A worker keeps its reservation between rounds, which is what
				// makes the links contend; it gives it up at the start of the
				// next. A preempted owner finds nothing, which Release allows.
				if _, err := e.svc.Release(context.Background(), &registrypb.ReleaseRequest{Owner: owner}); err != nil {
					t.Errorf("Release: %v", err)
					return
				}
				n := 1 + rng.Intn(3)
				perm := rng.Perm(len(links))[:n]
				var ls []*registrypb.LinkBandwidth
				for _, p := range perm {
					ls = append(ls, lb(links[p], uint64(10+rng.Intn(60))))
				}
				prio := uint32(rng.Intn(8))
				resp, err := e.svc.Reserve(context.Background(), &registrypb.ReserveRequest{Owner: owner, Links: ls, SetupPriority: prio, HoldPriority: prio})
				if err != nil {
					t.Errorf("Reserve: %v", err)
					return
				}
				if resp.GetReservation() != nil {
					granted.Add(1)
				} else {
					refused.Add(1)
				}
			}
		}(w)
	}
	wg.Wait()
	done.Store(true)
	checkers.Wait()

	if violations.Load() > 0 {
		t.Fatalf("%d violations", violations.Load())
	}
	if granted.Load() == 0 || refused.Load() == 0 {
		t.Errorf("granted %d refused %d: the test did not contend", granted.Load(), refused.Load())
	}
	// Every preemption was logged for the stream.
	if got, want := uint64(len(e.events())), e.svc.Metrics().Snapshot().Preemptions; got != want {
		t.Errorf("%d events for %d preemptions", got, want)
	}
}
