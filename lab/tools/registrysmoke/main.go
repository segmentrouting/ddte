// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command registrysmoke exercises a running ddte-registry from outside, as a TE
// agent would, with the agent's client certificate. The compose smoke test runs
// it. It prints one line per step and exits 1 if any step fails.
//
//	registrysmoke -addr 127.0.0.1:8445 -ca ca.pem -cert agent-client.pem -key agent-client.key
//
// The steps, on two links it names itself (so a rerun does not collide):
//
//  1. a reservation that fits is granted on every link, and the availability
//     stream reports both links' capacities and what is left;
//  2. one that does not fit is refused, naming the link and its available
//     bandwidth, and holds nothing on the link that did have room;
//  3. one with a stronger priority preempts the first, whose holder is told on
//     the preemption stream;
//  4. releasing frees the bandwidth, and releasing twice is harmless.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/registry/client"
)

const (
	gbps = uint64(1_000_000_000)
	wait = 15 * time.Second
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8445", "the registry's address")
	ca := flag.String("ca", "", "PEM file of the CA that signed the registry's certificate")
	cert := flag.String("cert", "", "the TE agent's client certificate")
	key := flag.String("key", "", "private key of -cert")
	flag.Parse()
	if err := run(*addr, mtls.Files{CA: *ca, Cert: *cert, Key: *key}); err != nil {
		fmt.Fprintln(os.Stderr, "FAIL:", err)
		os.Exit(1)
	}
	fmt.Println("registry smoke test passed")
}

func owner(color uint32) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{
		SrPolicy: &commonpb.SrPolicyKey{Headend: "192.0.2.1", Color: color, Endpoint: "192.0.2.9"}}}
}

func link(key string, bps uint64, capacity *uint64) *registrypb.LinkBandwidth {
	return &registrypb.LinkBandwidth{LinkKey: key, BandwidthBps: bps, LinkCapacityBps: capacity}
}

// bad reports a step that failed: the error if there is one, else the answer
// that was not what the step expected.
func bad(what string, answer any, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	return fmt.Errorf("%s: %v", what, answer)
}

func step(format string, args ...any) { fmt.Printf("ok: "+format+"\n", args...) }

func run(addr string, files mtls.Files) error {
	if !files.Complete() {
		return errors.New("-ca, -cert and -key are all needed")
	}
	c, err := client.Dial(addr, client.DialConfig{TLS: files}, client.Options{Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }() // nothing to lose on close
	ctx, cancel := context.WithTimeout(context.Background(), 2*wait)
	defer cancel()

	// Names that are this run's own, so the links start with nothing held.
	run := time.Now().UnixNano()
	l1, l2 := fmt.Sprintf("smoke-%d-l1", run), fmt.Sprintf("smoke-%d-l2", run)
	base := uint32(run%1_000_000) + 1
	first, second, third, fourth := owner(base), owner(base+1), owner(base+2), owner(base+3)
	capacity := 10 * gbps

	// Both streams are live before anything is reserved, so nothing is missed.
	notices := make(chan *registrypb.WatchPreemptionsResponse, 16)
	avail := make(chan *registrypb.WatchAvailableResponse, 64)
	live := make(chan struct{}, 2)
	go func() {
		_ = c.WatchPreemptions(ctx, func(m *registrypb.WatchPreemptionsResponse) { notices <- m }, func(error) { live <- struct{}{} })
	}()
	go func() {
		_ = c.WatchAvailable(ctx, func(m *registrypb.WatchAvailableResponse) { avail <- m }, func(error) { live <- struct{}{} })
	}()
	for range 2 {
		select {
		case <-live:
		case <-time.After(wait):
			return errors.New("the watch streams never went live")
		}
	}

	// 1. Fits.
	r, err := c.Reserve(ctx, &registrypb.ReserveRequest{Owner: first, SetupPriority: 6, HoldPriority: 6,
		Links: []*registrypb.LinkBandwidth{link(l1, 4*gbps, &capacity), link(l2, 4*gbps, &capacity)}})
	if err != nil {
		return fmt.Errorf("reserve that fits: %w", err)
	}
	if got := r.GetReservation(); got == nil || len(got.GetLinks()) != 2 {
		return fmt.Errorf("reserve that fits was not granted on both links: %v", r)
	}
	step("4 Gbit/s granted on both links")
	caps, err := awaitLinks(avail, l1, l2)
	if err != nil {
		return err
	}
	for _, k := range []string{l1, l2} {
		if caps[k].GetCapacityBps() != capacity || caps[k].GetAvailableBps()[6] != 6*gbps {
			return fmt.Errorf("availability of %s = %v, want capacity 10 Gbit/s and 6 available at priority 6", k, caps[k])
		}
		step("%s: capacity %d Gbit/s, %d available at priority 6", k, caps[k].GetCapacityBps()/gbps, caps[k].GetAvailableBps()[6]/gbps)
	}

	// 2. Does not fit: l1 has 6 left, l2 has room for 2.
	r, err = c.Reserve(ctx, &registrypb.ReserveRequest{Owner: second, SetupPriority: 6, HoldPriority: 6,
		Links: []*registrypb.LinkBandwidth{link(l1, 7*gbps, nil), link(l2, 2*gbps, nil)}})
	if err != nil {
		return fmt.Errorf("reserve that does not fit: %w", err)
	}
	ref := r.GetRefusal()
	if ref == nil || len(ref.GetShortfalls()) != 1 || ref.GetShortfalls()[0].GetLinkKey() != l1 ||
		ref.GetShortfalls()[0].GetRequestedBps() != 7*gbps || ref.GetShortfalls()[0].GetAvailableBps() != 6*gbps {
		return fmt.Errorf("want a refusal naming only %s (wants 7, has 6): %v", l1, r)
	}
	step("7 Gbit/s refused: %s has 6 Gbit/s available", l1)
	// Nothing was held on l2: all of what is left there is still available.
	r, err = c.Reserve(ctx, &registrypb.ReserveRequest{Owner: third, SetupPriority: 6, HoldPriority: 6,
		Links: []*registrypb.LinkBandwidth{link(l2, 6*gbps, nil)}})
	if err != nil || r.GetReservation() == nil {
		return bad("the refused request held bandwidth on "+l2, r, err)
	}
	if _, err := c.Release(ctx, &registrypb.ReleaseRequest{Owner: third}); err != nil {
		return err
	}
	step("nothing was held by the refused request")

	// 3. A stronger priority preempts the first reservation.
	r, err = c.Reserve(ctx, &registrypb.ReserveRequest{Owner: fourth, SetupPriority: 1, HoldPriority: 1,
		Links: []*registrypb.LinkBandwidth{link(l1, 8*gbps, nil)}})
	if err != nil || r.GetReservation() == nil {
		return bad("the priority 1 reservation was not granted", r, err)
	}
	select {
	case n := <-notices:
		if n.GetOwner().GetSrPolicy().GetColor() != base || n.GetPreemptingPriority() != 1 || n.GetReason() != commonpb.Reason_REASON_PREEMPTED {
			return fmt.Errorf("the notice is for the wrong reservation: %v", n)
		}
		step("priority 1 preempted the holder, who was told (priority %d, links %v)", n.GetPreemptingPriority(), n.GetLinkKeys())
	case <-time.After(wait):
		return errors.New("the preempted holder was not told")
	}
	conf, err := c.Confirm(ctx, &registrypb.ConfirmRequest{Owners: []*commonpb.ReservationOwner{first, fourth}})
	if err != nil || len(conf.GetMissing()) != 1 || len(conf.GetConfirmed()) != 1 {
		return bad("confirm", conf, err)
	}
	step("confirm: the preempted reservation is gone, the new one held")

	// 4. Release, twice.
	for i := 0; i < 2; i++ {
		if _, err := c.Release(ctx, &registrypb.ReleaseRequest{Owner: fourth}); err != nil {
			return fmt.Errorf("release %d: %w", i+1, err)
		}
	}
	r, err = c.Reserve(ctx, &registrypb.ReserveRequest{Owner: second, SetupPriority: 6, HoldPriority: 6,
		Links: []*registrypb.LinkBandwidth{link(l1, 10*gbps, nil)}})
	if err != nil || r.GetReservation() == nil {
		return bad("the released bandwidth is not free", r, err)
	}
	_, _ = c.Release(ctx, &registrypb.ReleaseRequest{Owner: second}) // tidy up; the links are this run's own
	step("released, and the bandwidth is free again")
	return nil
}

// awaitLinks reads the availability stream until it has shown both links, and
// returns the latest values of each.
func awaitLinks(avail <-chan *registrypb.WatchAvailableResponse, keys ...string) (map[string]*registrypb.LinkAvailability, error) {
	seen := map[string]*registrypb.LinkAvailability{}
	deadline := time.After(wait)
	for {
		ok := true
		for _, k := range keys {
			if seen[k] == nil || seen[k].GetAvailableBps()[6] != 6*gbps {
				ok = false
			}
		}
		if ok {
			return seen, nil
		}
		select {
		case m := <-avail:
			for _, l := range m.GetLinks() {
				seen[l.GetLinkKey()] = l
			}
		case <-deadline:
			return nil, fmt.Errorf("the availability stream never showed %v: %v", keys, seen)
		}
	}
}
