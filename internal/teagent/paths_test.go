// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"bytes"
	"net/netip"
	"testing"
	"time"

	"google.golang.org/grpc/codes"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/encoders"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

func carriersResult(addrs ...string) compute.Result {
	var r compute.Result
	for _, a := range addrs {
		r.Encoding.Carriers = append(r.Encoding.Carriers, encoders.Carrier{Address: netip.MustParseAddr(a)})
	}
	return r
}

func TestBuildSRH(t *testing.T) {
	a, b := netip.MustParseAddr("fc00:0:2::"), netip.MustParseAddr("fc00:0:3::")
	got := buildSRH([]netip.Addr{a, b}, 2, nextIPv6)
	want := []byte{
		41, 4, 4, 2, 1, 0, 0, 0, // next header, length 2 per segment, type 4, segments left, last entry, flags, tag
	}
	// The list is stored last segment first.
	b16, a16 := b.As16(), a.As16()
	want = append(want, b16[:]...)
	want = append(want, a16[:]...)
	if !bytes.Equal(got, want) {
		t.Errorf("SRH\n got %x\nwant %x", got, want)
	}
}

func TestBuildInstructions(t *testing.T) {
	v6 := netip.MustParsePrefix("2001:db8::/48")
	v4 := netip.MustParsePrefix("10.0.0.0/8")
	reduced := &commonpb.Capabilities{MaxSidDepth: 2, EncapFlavors: []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED}}
	full := &commonpb.Capabilities{MaxSidDepth: 2, EncapFlavors: []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS}}
	l2 := &commonpb.Capabilities{MaxSidDepth: 2, EncapFlavors: []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2_RED}}
	three := carriersResult("fc00:0:1::", "fc00:0:2::", "fc00:0:3::")

	tests := []struct {
		name       string
		res        compute.Result
		caps       *commonpb.Capabilities
		dest       netip.Prefix
		flavor     commonpb.EncapFlavor
		srhLen     int // bytes
		next, left byte
		wantErr    bool
		depth      uint32
	}{
		{"one carrier needs no SRH", carriersResult("fc00:0:1::"), &commonpb.Capabilities{}, v6, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, 0, 0, 0, false, 0},
		{"reduced: the first carrier is only in the outer address", three, reduced, v6, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, 8 + 2*16, nextIPv6, 2, false, 0},
		{"reduced carrying IPv4", three, reduced, v4, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED, 8 + 2*16, nextIPv4, 2, false, 0},
		{"reduced carrying Ethernet", three, l2, v6, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2_RED, 8 + 2*16, nextEthernet, 2, false, 0},
		{"a full encapsulation lists every segment", carriersResult("fc00:0:1::", "fc00:0:2::"), &commonpb.Capabilities{MaxSidDepth: 2, EncapFlavors: full.EncapFlavors}, v6, commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS, 8 + 2*16, nextIPv6, 1, false, 0},
		{"a full encapsulation can need one more than a reduced one", three, full, v6, 0, 0, 0, 0, true, 3},
		{"too deep for the headend", three, &commonpb.Capabilities{MaxSidDepth: 1}, v6, 0, 0, 0, 0, true, 2},
		{"no SRH capacity at all", three, &commonpb.Capabilities{}, v6, 0, 0, 0, 0, true, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := buildInstructions(tc.res, tc.caps, tc.dest)
			if tc.wantErr {
				if err == nil || err.Reason != commonpb.Reason_REASON_CAPABILITY_INSUFFICIENT || err.RequiredSD != tc.depth || err.Code != codes.FailedPrecondition {
					t.Fatalf("error %+v, want CAPABILITY_INSUFFICIENT with depth %d", err, tc.depth)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			in := got[0].GetSrv6()
			if in.GetEncapFlavor() != tc.flavor || len(in.GetSegments()) != len(tc.res.Encoding.Carriers) || in.GetOuterDestination() != in.GetSegments()[0] {
				t.Errorf("instruction %v", in)
			}
			if len(in.GetSrh()) != tc.srhLen {
				t.Fatalf("SRH is %d bytes, want %d", len(in.GetSrh()), tc.srhLen)
			}
			if tc.srhLen > 0 && (in.GetSrh()[0] != tc.next || in.GetSrh()[3] != tc.left) {
				t.Errorf("next header %d segments left %d, want %d and %d", in.GetSrh()[0], in.GetSrh()[3], tc.next, tc.left)
			}
		})
	}
	t.Run("no carriers, no instruction", func(t *testing.T) {
		if got, err := buildInstructions(compute.Result{}, reduced, v6); got != nil || err != nil {
			t.Errorf("%v, %v", got, err)
		}
	})
}

func TestChooseFlavor(t *testing.T) {
	f := func(fl ...commonpb.EncapFlavor) *commonpb.Capabilities {
		return &commonpb.Capabilities{EncapFlavors: fl}
	}
	const (
		full    = commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS
		reduced = commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED
		l2      = commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_L2
		none    = commonpb.EncapFlavor_ENCAP_FLAVOR_UNSPECIFIED
	)
	tests := []struct {
		name string
		caps *commonpb.Capabilities
		want commonpb.EncapFlavor
	}{
		{"none declared", f(), reduced},
		{"nil capabilities", nil, reduced},
		{"a reduced one is preferred", f(full, reduced), reduced},
		{"the first declared otherwise", f(l2, full), l2},
		{"unspecified is skipped", f(none, full), full},
		{"only unspecified", f(none), reduced},
	}
	for _, tc := range tests {
		if got := chooseFlavor(tc.caps); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func link(igp uint32, te, delay *uint32) graph.Edge {
	return graph.Edge{Link: &topologypb.Link{IgpMetric: igp, TeMetric: te, DelayUs: delay}}
}

func TestMetricsOf(t *testing.T) {
	u := func(v uint32) *uint32 { return &v }
	tests := []struct {
		name        string
		hops        []graph.Edge
		igp, hops32 uint32
		te, delay   *uint32
	}{
		{"all metrics present", []graph.Edge{link(10, u(5), u(100)), link(20, u(6), u(200))}, 30, 2, u(11), u(300)},
		{"a link without delay leaves the total absent, not zero", []graph.Edge{link(10, u(5), u(100)), link(20, u(6), nil)}, 30, 2, u(11), nil},
		{"a link without a TE metric", []graph.Edge{link(10, nil, u(100)), link(20, u(6), u(200))}, 30, 2, nil, u(300)},
		{"no hops", nil, 0, 0, nil, nil},
		{"the sum saturates", []graph.Edge{link(4_000_000_000, nil, nil), link(4_000_000_000, nil, nil)}, 4294967295, 2, nil, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := metricsOf(compute.Result{Path: solvers.Path{Hops: tc.hops}})
			if m.GetIgpMetric() != tc.igp || m.GetHopCount() != tc.hops32 {
				t.Errorf("igp %d hops %d", m.GetIgpMetric(), m.GetHopCount())
			}
			if (m.TeMetric == nil) != (tc.te == nil) || (tc.te != nil && *m.TeMetric != *tc.te) {
				t.Errorf("te %v, want %v", m.TeMetric, tc.te)
			}
			if (m.DelayUs == nil) != (tc.delay == nil) || (tc.delay != nil && *m.DelayUs != *tc.delay) {
				t.Errorf("delay %v, want %v", m.DelayUs, tc.delay)
			}
		})
	}
}

func TestCapsKeyIgnoresWhatDoesNotChangeTheComputation(t *testing.T) {
	a := &commonpb.Capabilities{MaxSidDepth: 3, UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UA, commonpb.UsidMode_USID_MODE_UN}}
	b := &commonpb.Capabilities{MaxSidDepth: 3, UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA, commonpb.UsidMode_USID_MODE_UN},
		EncapFlavors: []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS}, ProgrammingTarget: commonpb.ProgrammingTarget_PROGRAMMING_TARGET_LINUX_SEG6}
	if capsKey(a) != capsKey(b) {
		t.Errorf("%q != %q", capsKey(a), capsKey(b))
	}
	for name, c := range map[string]*commonpb.Capabilities{
		"depth":  {MaxSidDepth: 4, UsidModes: a.UsidModes},
		"modes":  {MaxSidDepth: 3, UsidModes: a.UsidModes[:1]},
		"format": {MaxSidDepth: 3, UsidModes: a.UsidModes, UsidFormat: &commonpb.SidStructure{LocatorBlockLength: 40}},
	} {
		if capsKey(c) == capsKey(a) {
			t.Errorf("%s does not change the key", name)
		}
	}
}

func TestBucket(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBucket(2, 3, now)
	for i := range 3 {
		if !b.allow(now) {
			t.Fatalf("burst token %d refused", i)
		}
	}
	if b.allow(now) {
		t.Error("allowed past the burst")
	}
	if b.allow(now.Add(400 * time.Millisecond)) {
		t.Error("0.8 of a token allowed")
	}
	if !b.allow(now.Add(500 * time.Millisecond)) {
		t.Error("one token not available after half a second at 2 a second")
	}
	// A long idle time refills to the burst and no further.
	later := now.Add(time.Hour)
	n := 0
	for b.allow(later) {
		n++
	}
	if n != 3 {
		t.Errorf("%d tokens after a long idle time, want the burst of 3", n)
	}
	// A clock that goes backwards neither adds nor removes tokens.
	if b.allow(later.Add(-time.Hour)) {
		t.Error("token from a clock that ran backwards")
	}
}

func TestValidName(t *testing.T) {
	for s, want := range map[string]bool{"": true, "abc": true, "a b": true, "a\nb": false, "a\x7f": false, "ab\x00": false} {
		if got := validName(s, 10); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
	if validName("12345678901", 10) || !validName("1234567890", 10) {
		t.Error("the length limit is off by one")
	}
}

func TestLeaseTable(t *testing.T) {
	now := time.Unix(1000, 0)
	mk := func(id, path, who string) lease {
		return lease{LeaseID: id, PathID: path, PrincipalID: who, Expires: now.Add(time.Minute)}
	}
	tb := newLeaseTable()
	if !tb.add(mk("l1", "p1", "a"), 2) || !tb.add(mk("l2", "p2", "a"), 2) {
		t.Fatal("add refused")
	}
	if tb.add(mk("l3", "p3", "a"), 2) {
		t.Error("add past the quota")
	}
	if !tb.add(mk("l3", "p3", "b"), 2) {
		t.Error("another principal's quota is separate")
	}
	if tb.add(mk("l1", "p9", "b"), 9) || tb.add(mk("l9", "p1", "b"), 9) {
		t.Error("a taken ID was reused")
	}
	if _, ok := tb.get("b", "l1"); ok {
		t.Error("get across principals")
	}
	if _, ok := tb.byPathID("b", "p1"); ok {
		t.Error("byPathID across principals")
	}
	if l, ok := tb.byPathID("a", "p1"); !ok || l.LeaseID != "l1" {
		t.Error("byPathID")
	}
	// reattach: same principal and path moves, a foreign or conflicting one does not.
	moved := mk("l1", "p1", "a")
	moved.SessionID = "s2"
	if !tb.reattach(moved, 2) {
		t.Error("reattach of own lease refused")
	}
	if l, _ := tb.get("a", "l1"); l.SessionID != "s2" {
		t.Error("reattach did not move the lease")
	}
	if tb.reattach(mk("l1", "p1", "b"), 9) || tb.reattach(mk("l1", "other", "a"), 9) || tb.reattach(mk("lx", "p1", "a"), 9) {
		t.Error("reattach of a foreign or conflicting lease")
	}
	if tb.reattach(mk("lnew", "pnew", "a"), 2) {
		t.Error("reattach created a lease past the quota")
	}
	if !tb.reattach(mk("lnew", "pnew", "c"), 2) {
		t.Error("reattach did not create an unknown lease")
	}
	// renew and release.
	if _, ok := tb.renew("b", "l1", now, time.Minute); ok {
		t.Error("renew across principals")
	}
	if l, ok := tb.renew("a", "l1", now.Add(30*time.Second), time.Minute); !ok || !l.Expires.Equal(now.Add(90*time.Second)) {
		t.Error("renew")
	}
	if _, ok := tb.renew("a", "l2", now.Add(time.Minute), time.Minute); ok {
		t.Error("renewed a lease at its expiry instant")
	}
	tb.release("b", []string{"l1"})
	if _, ok := tb.get("a", "l1"); !ok {
		t.Error("released across principals")
	}
	tb.release("a", []string{"l1"})
	if _, ok := tb.get("a", "l1"); ok || tb.count["a"] != 0 {
		t.Errorf("release left %d", tb.count["a"])
	}
	// detach and sweep.
	d := mk("ld", "pd", "a")
	d.SessionID = "sd"
	d.Expires = now.Add(time.Hour)
	tb.add(d, 9)
	tb.detach("sd", now)
	if n := tb.sweep(now.Add(61*time.Second), 2*time.Minute); n != 2 {
		t.Errorf("swept %d expired leases, want 2 (the third was removed by the renewal at its expiry)", n)
	}
	if tb.sweep(now.Add(119*time.Second), 2*time.Minute) != 0 {
		t.Error("swept before the stale timeout")
	}
	if tb.sweep(now.Add(120*time.Second), 2*time.Minute) != 1 {
		t.Error("kept at the stale timeout")
	}
}
