// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build integration

package group

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/caller"
	"github.com/segmentrouting/ddte/internal/registry/store"
)

const dsnEnv = "DDTE_TEST_POSTGRES_DSN"

var schemaCounter atomic.Int64

// clock is the test's time, moved by hand.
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
	t    *testing.T
	svc  *Service
	view *View
	clk  *clock
}

func newEnv(t *testing.T, opts Options) *env {
	t.Helper()
	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		t.Fatalf("set %s to run the registry integration tests", dsnEnv)
	}
	schema := fmt.Sprintf("grp_%d_%d", os.Getpid(), schemaCounter.Add(1))
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), dsn)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close(context.Background()) }() // nothing to lose on close
		_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	})
	clk := &clock{t: time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)}
	st, err := store.Open(context.Background(), store.Options{DSN: dsn, Schema: schema, Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return &env{t: t, clk: clk,
		svc:  NewWith(st, slog.New(slog.NewTextHandler(io.Discard, nil)), opts),
		view: NewView(st, opts)}
}

func as(agent string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs(caller.AgentMetadata, agent))
}

func gkey(id string) *registrypb.AssociationKey {
	return &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: id}
}

func (e *env) designate(agent, addr string, k *registrypb.AssociationKey) *registrypb.DesignateResponse {
	e.t.Helper()
	r, err := e.svc.Designate(as(agent), &registrypb.DesignateRequest{Key: k, AgentAddress: addr})
	if err != nil {
		e.t.Fatalf("Designate: %v", err)
	}
	return r
}

func (e *env) renew(agent, addr string, k *registrypb.AssociationKey) bool {
	e.t.Helper()
	r, err := e.svc.Renew(as(agent), &registrypb.RenewRequest{Key: k, AgentAddress: addr})
	if err != nil {
		e.t.Fatalf("Renew: %v", err)
	}
	return r.GetHeld()
}

// holder is GetDesignation's answer, "" for unset.
func (e *env) holder(k *registrypb.AssociationKey) string {
	e.t.Helper()
	r, err := e.svc.GetDesignation(context.Background(), &registrypb.GetDesignationRequest{Key: k})
	if err != nil {
		e.t.Fatal(err)
	}
	if r.DesignatedAgentAddress == nil {
		return ""
	}
	return r.GetDesignatedAgentAddress()
}

func TestConcurrentDesignateAgrees(t *testing.T) {
	e := newEnv(t, Options{})
	const n = 24
	k := gkey("g1")
	var wg sync.WaitGroup
	resps := make([]*registrypb.DesignateResponse, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r, err := e.svc.Designate(as(fmt.Sprintf("agent-%d", i)),
				&registrypb.DesignateRequest{Key: k, AgentAddress: fmt.Sprintf("agent-%d.example.net:9000", i)})
			if err != nil {
				t.Errorf("Designate %d: %v", i, err)
				return
			}
			resps[i] = r
		}(i)
	}
	wg.Wait()
	winners, holder := 0, ""
	for i, r := range resps {
		if r == nil {
			continue
		}
		if holder == "" {
			holder = r.GetDesignatedAgentAddress()
		}
		if r.GetDesignatedAgentAddress() != holder {
			t.Errorf("agent %d was told %q, others %q", i, r.GetDesignatedAgentAddress(), holder)
		}
		if r.GetDesignatedByCaller() {
			winners++
			if r.GetDesignatedAgentAddress() != fmt.Sprintf("agent-%d.example.net:9000", i) {
				t.Errorf("agent %d won but the holder is %q", i, r.GetDesignatedAgentAddress())
			}
		}
		if r.GetRenewInterval().AsDuration() != DefaultLease/3 {
			t.Errorf("renew_interval = %v, want a third of the lease", r.GetRenewInterval().AsDuration())
		}
	}
	if winners != 1 {
		t.Errorf("%d agents saw designated_by_caller, want exactly 1", winners)
	}
	if got := e.svc.Metrics().Snapshot(); got.Granted != 1 || got.Takeovers != 0 {
		t.Errorf("metrics = %+v, want one grant", got)
	}
}

func TestHolderDesignatingAgainExtendsTheLease(t *testing.T) {
	e := newEnv(t, Options{Lease: 30 * time.Second})
	k := gkey("g1")
	if r := e.designate("a", "a.example.net:1", k); !r.GetDesignatedByCaller() {
		t.Fatal("the first asker was not designated")
	}
	e.clk.advance(20 * time.Second)
	if r := e.designate("a", "a.example.net:1", k); !r.GetDesignatedByCaller() || r.GetDesignatedAgentAddress() != "a.example.net:1" {
		t.Fatalf("the holder asking again = %v, want designated_by_caller", r)
	}
	// 40 seconds after the first call: expired without the second call.
	e.clk.advance(20 * time.Second)
	if got := e.holder(k); got != "a.example.net:1" {
		t.Errorf("holder = %q after the lease was extended", got)
	}
	// The designation's start is kept; only the expiry moved.
	l, err := e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{})
	if err != nil || len(l.GetGroups()) != 1 {
		t.Fatalf("view = %v, %v", l, err)
	}
	g := l.GetGroups()[0]
	if !g.GetDesignatedAt().AsTime().Equal(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)) ||
		!g.GetExpiresAt().AsTime().Equal(time.Date(2026, 12, 29, 12, 0, 50, 0, time.UTC)) {
		t.Errorf("designated_at %v, expires_at %v", g.GetDesignatedAt().AsTime(), g.GetExpiresAt().AsTime())
	}
	if got := e.svc.Metrics().Snapshot(); got.Granted != 1 || got.Takeovers != 0 {
		t.Errorf("metrics = %+v; the holder's second call is neither a grant nor a takeover", got)
	}
}

func TestLapsedDesignationIsTakenAndTheOldHolderLosesIt(t *testing.T) {
	e := newEnv(t, Options{Lease: 30 * time.Second})
	k := gkey("g1")
	e.designate("a", "a.example.net:1", k)
	e.clk.advance(29*time.Second + 999*time.Millisecond)
	if r := e.designate("b", "b.example.net:1", k); r.GetDesignatedByCaller() || r.GetDesignatedAgentAddress() != "a.example.net:1" {
		t.Fatalf("b took a designation that had not expired: %v", r)
	}
	e.clk.advance(time.Millisecond) // now >= expires_at
	if got := e.holder(k); got != "" {
		t.Errorf("holder = %q at the expiry instant, want unset", got)
	}
	if r := e.designate("b", "b.example.net:1", k); !r.GetDesignatedByCaller() {
		t.Fatalf("b did not take the lapsed designation: %v", r)
	}
	if e.renew("a", "a.example.net:1", k) {
		t.Error("the old holder's Renew reported held after b took over")
	}
	if r := e.designate("a", "a.example.net:1", k); r.GetDesignatedByCaller() || r.GetDesignatedAgentAddress() != "b.example.net:1" {
		t.Errorf("a asking after the takeover = %v, want b's address and not by caller", r)
	}
	if !e.renew("b", "b.example.net:1", k) {
		t.Error("the new holder cannot renew")
	}
	got := e.svc.Metrics().Snapshot()
	if got.Granted != 1 || got.Takeovers != 1 || got.RenewalsHeld != 1 || got.RenewalsLost != 1 {
		t.Errorf("metrics = %+v", got)
	}
}

func TestLapsedButUntakenDesignationIsRenewedByItsHolder(t *testing.T) {
	e := newEnv(t, Options{Lease: 30 * time.Second})
	k := gkey("g1")
	e.designate("a", "a.example.net:1", k)
	e.clk.advance(5 * time.Minute)
	if e.holder(k) != "" {
		t.Fatal("the designation did not expire")
	}
	if !e.renew("a", "a.example.net:1", k) {
		t.Fatal("the holder could not renew a lapsed designation no one had taken")
	}
	if e.holder(k) != "a.example.net:1" {
		t.Error("the renewal did not restore the designation")
	}
}

func TestOnlyTheHolderCanRenew(t *testing.T) {
	e := newEnv(t, Options{})
	k := gkey("g1")
	e.designate("a", "a.example.net:1", k)
	if e.renew("mallory", "a.example.net:1", k) {
		t.Error("another identity renewed by sending the holder's address")
	}
	if e.renew("a", "elsewhere.example.net:1", k) {
		t.Error("the holder's identity renewed with a different address")
	}
	if !e.renew("a", "a.example.net:1", k) {
		t.Error("the holder could not renew")
	}
	// Designating with the holder's address from another identity does not
	// take it either.
	if r := e.designate("mallory", "a.example.net:1", k); r.GetDesignatedByCaller() {
		t.Error("another identity was designated with the holder's address")
	}
}

func TestRenewNeverCreatesADesignation(t *testing.T) {
	e := newEnv(t, Options{})
	k := gkey("nobody")
	if e.renew("a", "a.example.net:1", k) {
		t.Error("Renew held with no designation")
	}
	if e.holder(k) != "" {
		t.Error("Renew created a designation")
	}
}

func TestGetDesignation(t *testing.T) {
	e := newEnv(t, Options{Lease: time.Minute})
	k := gkey("g1")
	if got := e.holder(k); got != "" {
		t.Errorf("none: %q", got)
	}
	e.designate("a", "a.example.net:1", k)
	if got := e.holder(k); got != "a.example.net:1" {
		t.Errorf("held: %q", got)
	}
	e.clk.advance(time.Minute)
	if got := e.holder(k); got != "" {
		t.Errorf("expired: %q", got)
	}
	// Groups of other types and tenants are separate.
	other := &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED, Id: "g1"}
	if r := e.designate("b", "b.example.net:1", other); !r.GetDesignatedByCaller() {
		t.Error("a co-routed group of the same ID was treated as the disjoint one")
	}
}

func TestInvalidRequestsAreRefused(t *testing.T) {
	e := newEnv(t, Options{})
	bad := []*registrypb.DesignateRequest{
		{AgentAddress: "a:1"},
		{Key: &registrypb.AssociationKey{Tenant: "t", Id: "g"}, AgentAddress: "a:1"},
		{Key: gkey("g"), AgentAddress: ""},
		{Key: gkey("g"), AgentAddress: "no-port"},
	}
	for i, req := range bad {
		if _, err := e.svc.Designate(context.Background(), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("Designate %d: %v, want InvalidArgument", i, err)
		}
		if _, err := e.svc.Renew(context.Background(), &registrypb.RenewRequest{Key: req.GetKey(), AgentAddress: req.GetAgentAddress()}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("Renew %d: %v, want InvalidArgument", i, err)
		}
	}
	if _, err := e.svc.GetDesignation(context.Background(), &registrypb.GetDesignationRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("GetDesignation with no key: %v", err)
	}
	if _, err := e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{PageToken: "!"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a bad page token: %v", err)
	}
}

func TestSweepPrunesOldDesignationsInBatches(t *testing.T) {
	e := newEnv(t, Options{Lease: 30 * time.Second, Retention: time.Hour, BatchSize: 2})
	for i := 0; i < 5; i++ {
		e.designate("a", "a.example.net:1", gkey(fmt.Sprintf("old%d", i)))
	}
	e.clk.advance(30 * time.Minute)
	e.designate("a", "a.example.net:1", gkey("recent"))
	e.clk.advance(30 * time.Minute) // an hour since the old five were designated; they expired 59m30s ago
	if err := e.svc.Sweep(context.Background(), e.clk.now()); err != nil {
		t.Fatal(err)
	}
	if n := countGroups(t, e); n != 6 {
		t.Fatalf("%d groups after a sweep inside the retention, want 6", n)
	}
	e.clk.advance(31 * time.Second) // the old five expired more than an hour ago
	if err := e.svc.Sweep(context.Background(), e.clk.now()); err != nil {
		t.Fatal(err)
	}
	if n := countGroups(t, e); n != 1 {
		t.Fatalf("%d groups after the sweep, want only the recent one", n)
	}
	if got := e.svc.Metrics().Snapshot().Pruned; got != 5 {
		t.Errorf("pruned = %d, want 5", got)
	}
	if err := e.svc.Sweep(context.Background(), e.clk.now()); err != nil {
		t.Errorf("a second sweep: %v", err)
	}
}

func countGroups(t *testing.T, e *env) int {
	t.Helper()
	r, err := e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{PageSize: MaxPageSize})
	if err != nil {
		t.Fatal(err)
	}
	return len(r.GetGroups())
}

func TestViewListsGroupsWithTheirTimes(t *testing.T) {
	e := newEnv(t, Options{Lease: 30 * time.Second})
	start := e.clk.now()
	e.designate("a", "a.example.net:1", gkey("g1"))
	e.clk.advance(10 * time.Second)
	e.designate("b", "b.example.net:1", gkey("g2"))
	e.designate("c", "c.example.net:1", &registrypb.AssociationKey{Tenant: "globex", Type: commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED, Id: "g1"})
	e.clk.advance(25 * time.Second) // g1 expired, the others not

	r, err := e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{})
	if err != nil || len(r.GetGroups()) != 3 {
		t.Fatalf("view = %v, %v; want three groups", r, err)
	}
	g1 := r.GetGroups()[0]
	if g1.GetKey().GetId() != "g1" || g1.GetKey().GetTenant() != "acme" || g1.GetDesignatedAgentAddress() != "a.example.net:1" ||
		!g1.GetDesignatedAt().AsTime().Equal(start) || !g1.GetExpiresAt().AsTime().Equal(start.Add(30*time.Second)) {
		t.Errorf("g1 = %v", g1)
	}
	if !g1.GetExpiresAt().AsTime().Before(e.clk.now()) {
		t.Error("an expired designation is not visibly expired")
	}
	if g2 := r.GetGroups()[1]; !g2.GetExpiresAt().AsTime().Equal(start.Add(40 * time.Second)) {
		t.Errorf("g2 expires at %v", g2.GetExpiresAt().AsTime())
	}

	// A tenant filter, and paging in key order.
	r, err = e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{Tenant: ptr("globex")})
	if err != nil || len(r.GetGroups()) != 1 || r.GetGroups()[0].GetKey().GetTenant() != "globex" {
		t.Errorf("tenant filter = %v, %v", r, err)
	}
	var ids []string
	tok := ""
	for pages := 0; pages < 5; pages++ {
		p, err := e.view.ListAssociationGroups(context.Background(), &registrypb.ListAssociationGroupsRequest{PageSize: 2, PageToken: tok})
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range p.GetGroups() {
			ids = append(ids, g.GetKey().GetTenant()+"/"+g.GetKey().GetId())
		}
		if tok = p.GetNextPageToken(); tok == "" {
			break
		}
	}
	if fmt.Sprint(ids) != "[acme/g1 acme/g2 globex/g1]" {
		t.Errorf("paged listing = %v", ids)
	}
}

func ptr(s string) *string { return &s }
