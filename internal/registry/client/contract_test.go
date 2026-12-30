// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package client_test

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/registry/client"
	"github.com/segmentrouting/ddte/internal/registry/client/fake"
)

// subject is a registry with two agents attached, which is what the contract
// is run against: the fake in TestContractFake and the real registry over
// Postgres in TestContractRegistry (integration build tag). A behavior is a
// row of the table below; both runs pass the same table, so the fake cannot
// drift from the server in what an agent can see.
type subject struct {
	a, b client.Registry
}

func TestContractFake(t *testing.T) {
	runContract(t, func(*testing.T) subject {
		r := fake.New(client.Options{})
		return subject{a: r.As("agent-a"), b: r.As("agent-b")}
	})
}

const (
	gb   = uint64(1_000_000_000)
	wait = 10 * time.Second
)

func srOwner(color uint32) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{
		SrPolicy: &commonpb.SrPolicyKey{Headend: "192.0.2.1", Color: color, Endpoint: "192.0.2.9"}}}
}

// bw names a link with an amount and, for the first request that mentions it,
// its reservable capacity.
func bw(key string, bps, capacity uint64) *registrypb.LinkBandwidth {
	l := &registrypb.LinkBandwidth{LinkKey: key, BandwidthBps: bps}
	if capacity != 0 {
		l.LinkCapacityBps = &capacity
	}
	return l
}

func reserve(t *testing.T, r client.Registry, owner *commonpb.ReservationOwner, prio uint32, links ...*registrypb.LinkBandwidth) *registrypb.ReserveResponse {
	t.Helper()
	resp, err := r.Reserve(t.Context(), &registrypb.ReserveRequest{Owner: owner, Links: links, SetupPriority: prio, HoldPriority: prio})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	return resp
}

func mustGrant(t *testing.T, resp *registrypb.ReserveResponse) *registrypb.Reservation {
	t.Helper()
	if resp.GetReservation() == nil {
		t.Fatalf("refused, want granted: %v", resp.GetRefusal())
	}
	return resp.GetReservation()
}

func shortfalls(t *testing.T, resp interface{ GetRefusal() *registrypb.Refusal }) map[string]*registrypb.LinkShortfall {
	t.Helper()
	r := resp.GetRefusal()
	if r == nil {
		t.Fatal("granted, want refused")
	}
	out := map[string]*registrypb.LinkShortfall{}
	for _, s := range r.GetShortfalls() {
		out[s.GetLinkKey()] = s
	}
	return out
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("code %v (%v), want %v", got, err, want)
	}
}

func amounts(r *registrypb.Reservation) map[string]uint64 {
	out := map[string]uint64{}
	for _, l := range r.GetLinks() {
		out[l.GetLinkKey()] = l.GetBandwidthBps()
	}
	return out
}

// watchPreemptions starts the stream, waits until it is live, and returns the
// notices it delivers.
func watchPreemptions(t *testing.T, r client.Registry) <-chan *registrypb.WatchPreemptionsResponse {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	notices := make(chan *registrypb.WatchPreemptionsResponse, 16)
	live := make(chan struct{}, 1)
	go func() {
		_ = r.WatchPreemptions(ctx, func(m *registrypb.WatchPreemptionsResponse) { notices <- m }, func(error) {
			select {
			case live <- struct{}{}:
			default:
			}
		})
	}()
	select {
	case <-live:
	case <-time.After(wait):
		t.Fatal("the preemption stream never went live")
	}
	return notices
}

func runContract(t *testing.T, newSubject func(*testing.T) subject) {
	tests := []struct {
		name string
		run  func(t *testing.T, s subject)
	}{
		{"a reservation that fits is granted on every link", func(t *testing.T, s subject) {
			got := mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", 4*gb, 10*gb), bw("l2", 4*gb, 10*gb)))
			if a := amounts(got); len(a) != 2 || a["l1"] != 4*gb || a["l2"] != 4*gb || got.GetRevision() != 1 {
				t.Fatalf("reservation %v", got)
			}
		}},
		{"a refusal names the links and what they have, and holds nothing", func(t *testing.T, s subject) {
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l2", 7*gb, 10*gb)))
			resp := reserve(t, s.b, srOwner(2), 4, bw("l1", 4*gb, 10*gb), bw("l2", 4*gb, 10*gb))
			short := shortfalls(t, resp)
			if len(short) != 1 || short["l2"].GetRequestedBps() != 4*gb || short["l2"].GetAvailableBps() != 3*gb {
				t.Fatalf("shortfalls %v, want only l2 (wants 4, has 3)", short)
			}
			// Nothing was held on l1: a request for all of it fits.
			mustGrant(t, reserve(t, s.b, srOwner(3), 4, bw("l1", 10*gb, 10*gb)))
		}},
		{"a link whose capacity nobody reported refuses", func(t *testing.T, s subject) {
			short := shortfalls(t, reserve(t, s.a, srOwner(1), 4, bw("never-reported", gb, 0)))
			if short["never-reported"] == nil {
				t.Fatalf("shortfalls %v", short)
			}
		}},
		{"an owner holds one reservation", func(t *testing.T, s subject) {
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", gb, 10*gb)))
			_, err := s.a.Reserve(t.Context(), &registrypb.ReserveRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", gb, 0)}, SetupPriority: 4, HoldPriority: 4})
			wantCode(t, err, codes.AlreadyExists)
		}},
		{"bad requests are refused as invalid", func(t *testing.T, s subject) {
			ctx := t.Context()
			_, err := s.a.Reserve(ctx, &registrypb.ReserveRequest{Owner: srOwner(1), SetupPriority: 4, HoldPriority: 4})
			wantCode(t, err, codes.InvalidArgument) // no links
			_, err = s.a.Reserve(ctx, &registrypb.ReserveRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", gb, gb)}, SetupPriority: 2, HoldPriority: 5})
			wantCode(t, err, codes.InvalidArgument) // hold weaker than setup
			_, err = s.a.Reserve(ctx, &registrypb.ReserveRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", gb, gb)}, SetupPriority: 8, HoldPriority: 8})
			wantCode(t, err, codes.InvalidArgument) // priority out of range
		}},
		{"a stronger request preempts a weaker one and its holder is told", func(t *testing.T, s subject) {
			notices := watchPreemptions(t, s.a)
			mustGrant(t, reserve(t, s.a, srOwner(1), 6, bw("l1", 8*gb, 10*gb)))
			mustGrant(t, reserve(t, s.b, srOwner(2), 1, bw("l1", 5*gb, 0)))
			select {
			case n := <-notices:
				if n.GetPreemptingPriority() != 1 || n.GetReason() != commonpb.Reason_REASON_PREEMPTED || len(n.GetLinkKeys()) != 1 || n.GetLinkKeys()[0] != "l1" {
					t.Fatalf("notice %v", n)
				}
				if n.GetOwner().GetSrPolicy().GetColor() != 1 {
					t.Fatalf("notice names owner %v, want the preempted one", n.GetOwner())
				}
			case <-time.After(wait):
				t.Fatal("the holder was not told")
			}
			resp, err := s.a.Confirm(t.Context(), &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{srOwner(1), srOwner(2)}})
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.GetMissing()) != 1 || resp.GetMissing()[0].GetSrPolicy().GetColor() != 1 || len(resp.GetConfirmed()) != 1 {
				t.Fatalf("confirm: confirmed %v, missing %v", resp.GetConfirmed(), resp.GetMissing())
			}
		}},
		{"an equal or weaker request does not preempt", func(t *testing.T, s subject) {
			mustGrant(t, reserve(t, s.a, srOwner(1), 3, bw("l1", 8*gb, 10*gb)))
			if short := shortfalls(t, reserve(t, s.b, srOwner(2), 3, bw("l1", 5*gb, 0))); short["l1"].GetAvailableBps() != 2*gb {
				t.Fatalf("shortfalls %v", short)
			}
			shortfalls(t, reserve(t, s.b, srOwner(2), 5, bw("l1", 5*gb, 0)))
		}},
		{"preemption takes the weakest first, and the newest among equals", func(t *testing.T, s subject) {
			mustGrant(t, reserve(t, s.a, srOwner(1), 5, bw("l1", 3*gb, 9*gb)))
			mustGrant(t, reserve(t, s.a, srOwner(2), 6, bw("l1", 3*gb, 0)))
			mustGrant(t, reserve(t, s.a, srOwner(3), 6, bw("l1", 3*gb, 0)))
			mustGrant(t, reserve(t, s.b, srOwner(4), 0, bw("l1", 3*gb, 0)))
			resp, err := s.a.Confirm(t.Context(), &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{srOwner(1), srOwner(2), srOwner(3)}})
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.GetMissing()) != 1 || resp.GetMissing()[0].GetSrPolicy().GetColor() != 3 {
				t.Fatalf("missing %v, want only the newest of the weakest (color 3)", resp.GetMissing())
			}
		}},
		{"a resize is atomic: smaller always, larger only if it fits", func(t *testing.T, s subject) {
			ctx := t.Context()
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", 4*gb, 10*gb), bw("l2", 4*gb, 6*gb)))
			resp, err := s.a.Resize(ctx, &registrypb.ResizeRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", 2*gb, 0), bw("l2", 2*gb, 0)}})
			if err != nil || resp.GetReservation() == nil || resp.GetReservation().GetRevision() != 2 {
				t.Fatalf("shrink: %v, %v", resp, err)
			}
			// l1 would fit 9 but l2 has only 6: all or none.
			big, err := s.a.Resize(ctx, &registrypb.ResizeRequest{Owner: srOwner(1), Links: []*registrypb.LinkBandwidth{bw("l1", 9*gb, 0), bw("l2", 9*gb, 0)}})
			if err != nil {
				t.Fatal(err)
			}
			if short := shortfalls(t, big); len(short) != 1 || short["l2"] == nil {
				t.Fatalf("shortfalls %v, want l2 only", short)
			}
			// l1 was not changed: the other agent can still take the rest of it.
			mustGrant(t, reserve(t, s.b, srOwner(2), 4, bw("l1", 8*gb, 0)))
			_, err = s.a.Resize(ctx, &registrypb.ResizeRequest{Owner: srOwner(9), Links: []*registrypb.LinkBandwidth{bw("l1", gb, 0)}})
			wantCode(t, err, codes.NotFound)
		}},
		{"a move charges a shared link once and a refused move leaves the old path", func(t *testing.T, s subject) {
			ctx := t.Context()
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", 6*gb, 10*gb), bw("l2", 6*gb, 10*gb)))
			// The new path shares l2: 6 + 6 on l2 would not fit if charged twice.
			resp, err := s.a.Move(ctx, &registrypb.MoveRequest{Owner: srOwner(1), NewLinks: []*registrypb.LinkBandwidth{bw("l2", 6*gb, 0), bw("l3", 6*gb, 10*gb)}})
			if err != nil || resp.GetReservation() == nil {
				t.Fatalf("move: %v, %v", resp, err)
			}
			if a := amounts(resp.GetReservation()); len(a) != 2 || a["l2"] != 6*gb || a["l3"] != 6*gb {
				t.Fatalf("after the move: %v", a)
			}
			// l1 is free again.
			mustGrant(t, reserve(t, s.b, srOwner(2), 4, bw("l1", 10*gb, 0)))
			// A move onto a full link is refused and the reservation stays.
			refused, err := s.a.Move(ctx, &registrypb.MoveRequest{Owner: srOwner(1), NewLinks: []*registrypb.LinkBandwidth{bw("l1", 6*gb, 0)}})
			if err != nil {
				t.Fatal(err)
			}
			shortfalls(t, refused)
			kept, err := s.a.Confirm(ctx, &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{srOwner(1)}})
			if err != nil || len(kept.GetConfirmed()) != 1 {
				t.Fatalf("the reservation was lost: %v, %v", kept, err)
			}
			if short := shortfalls(t, reserve(t, s.b, srOwner(3), 4, bw("l3", 6*gb, 0))); short["l3"].GetAvailableBps() != 4*gb {
				t.Fatalf("l3 should still hold 6: %v", short)
			}
		}},
		{"a release frees the bandwidth and is idempotent", func(t *testing.T, s subject) {
			ctx := t.Context()
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", 10*gb, 10*gb)))
			for i := 0; i < 2; i++ {
				if _, err := s.a.Release(ctx, &registrypb.ReleaseRequest{Owner: srOwner(1)}); err != nil {
					t.Fatalf("release %d: %v", i, err)
				}
			}
			mustGrant(t, reserve(t, s.b, srOwner(2), 4, bw("l1", 10*gb, 0)))
		}},
		{"availability starts with a snapshot and then follows changes", func(t *testing.T, s subject) {
			mustGrant(t, reserve(t, s.a, srOwner(1), 4, bw("l1", 4*gb, 10*gb)))
			updates := make(chan *registrypb.WatchAvailableResponse, 16)
			ctx, cancel := context.WithCancel(t.Context())
			t.Cleanup(cancel)
			go func() {
				_ = s.b.WatchAvailable(ctx, func(m *registrypb.WatchAvailableResponse) { updates <- m }, nil)
			}()
			next := func() *registrypb.WatchAvailableResponse {
				select {
				case m := <-updates:
					return m
				case <-time.After(wait):
					t.Fatal("no availability message")
					return nil
				}
			}
			first := next()
			if !first.GetSnapshot() || len(first.GetLinks()) != 1 {
				t.Fatalf("first message %v, want a snapshot of l1", first)
			}
			l := first.GetLinks()[0]
			if l.GetLinkKey() != "l1" || l.GetCapacityBps() != 10*gb || len(l.GetAvailableBps()) != 8 || l.GetAvailableBps()[4] != 6*gb {
				t.Fatalf("snapshot link %v, want l1 with 10 capacity and 6 available at priority 4", l)
			}
			// A stronger priority may preempt what priority 4 holds, so for it
			// the link is free.
			if l.GetAvailableBps()[3] != 10*gb {
				t.Errorf("available at priority 3 = %d, want the full 10", l.GetAvailableBps()[3])
			}
			mustGrant(t, reserve(t, s.a, srOwner(2), 4, bw("l1", 2*gb, 0)))
			for {
				m := next()
				if m.GetSnapshot() || len(m.GetLinks()) != 1 {
					continue
				}
				if m.GetLinks()[0].GetAvailableBps()[4] == 4*gb {
					if m.GetVersion() <= first.GetVersion() {
						t.Errorf("version %d did not rise above %d", m.GetVersion(), first.GetVersion())
					}
					break
				}
			}
		}},
		{"the first agent to ask is designated and the second is told who", func(t *testing.T, s subject) {
			ctx := t.Context()
			key := &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g1"}
			first, err := s.a.Designate(ctx, &registrypb.DesignateRequest{Key: key, AgentAddress: "agent-a:9443"})
			if err != nil || !first.GetDesignatedByCaller() || first.GetDesignatedAgentAddress() != "agent-a:9443" {
				t.Fatalf("first: %v, %v", first, err)
			}
			second, err := s.b.Designate(ctx, &registrypb.DesignateRequest{Key: key, AgentAddress: "agent-b:9443"})
			if err != nil || second.GetDesignatedByCaller() || second.GetDesignatedAgentAddress() != "agent-a:9443" {
				t.Fatalf("second: %v, %v", second, err)
			}
			if r, err := s.a.Renew(ctx, &registrypb.RenewRequest{Key: key, AgentAddress: "agent-a:9443"}); err != nil || !r.GetHeld() {
				t.Fatalf("holder's renew: %v, %v", r, err)
			}
			if r, err := s.b.Renew(ctx, &registrypb.RenewRequest{Key: key, AgentAddress: "agent-b:9443"}); err != nil || r.GetHeld() {
				t.Fatalf("other's renew: %v, %v", r, err)
			}
			if g, err := s.b.GetDesignation(ctx, &registrypb.GetDesignationRequest{Key: key}); err != nil || g.GetDesignatedAgentAddress() != "agent-a:9443" {
				t.Fatalf("get: %v, %v", g, err)
			}
			other := &registrypb.AssociationKey{Tenant: "acme", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g2"}
			if g, err := s.b.GetDesignation(ctx, &registrypb.GetDesignationRequest{Key: other}); err != nil || g.DesignatedAgentAddress != nil {
				t.Fatalf("an unknown group: %v, %v", g, err)
			}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { tc.run(t, newSubject(t)) })
	}
}
