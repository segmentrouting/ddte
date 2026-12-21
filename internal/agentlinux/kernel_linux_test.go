// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

//go:build linux && integration

package agentlinux

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// These tests program real seg6 routes, so they need root (CAP_NET_ADMIN) and
// run in a network namespace of their own. CI runs them under sudo; set
// DDTE_TEST_NETNS=1 to make a missing privilege a failure rather than a skip.
func needRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		return
	}
	if os.Getenv("DDTE_TEST_NETNS") != "" {
		t.Fatal("DDTE_TEST_NETNS is set but the test is not running as root")
	}
	t.Skip("needs root to create a network namespace")
}

// inNS runs fn on a thread that is in ns, and puts the thread back.
func inNS(t *testing.T, ns netns.NsHandle, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		orig, err := netns.Get()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = orig.Close() }()
		if err := netns.Set(ns); err != nil {
			t.Error(err)
			return
		}
		defer func() {
			if err := netns.Set(orig); err != nil {
				t.Error(err) // the thread is left locked, so Go discards it
				return
			}
			runtime.UnlockOSThread()
		}()
		fn()
	}()
	<-done
}

// newNS makes a namespace with loopback up and a data interface with a global address.
func newNS(t *testing.T) (netns.NsHandle, *netlink.Handle) {
	t.Helper()
	ns, h := rawNS(t)
	// A kernel built without seg6 encapsulation answers "operation not
	// supported" (Docker Desktop's, for one). That is a failure in CI and a
	// skip on a laptop.
	probe := NewKernelIn(h, 250)
	err := probe.Replace(KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:fe::/48"), Table: 254, Interface: "sr0", Mode: ModeEncap, Segments: addrs("fc00::1")})
	if errors.Is(err, syscall.EOPNOTSUPP) {
		if os.Getenv("DDTE_TEST_NETNS") != "" {
			t.Fatalf("this kernel has no seg6 encapsulation: %v", err)
		}
		t.Skipf("this kernel has no seg6 encapsulation: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := probe.Delete(KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:fe::/48"), Table: 254, Interface: "sr0"}); err != nil {
		t.Fatal(err)
	}
	return ns, h
}

// rawNS makes the namespace: loopback up and a data interface with a global
// address.
func rawNS(t *testing.T) (netns.NsHandle, *netlink.Handle) {
	t.Helper()
	needRoot(t)
	var ns netns.NsHandle
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		orig, e := netns.Get()
		if e != nil {
			err = e
			return
		}
		ns, err = netns.New() // the thread is now in the new namespace
		if e := netns.Set(orig); e != nil {
			err = e
			return
		}
		_ = orig.Close()
		runtime.UnlockOSThread()
	}()
	<-done
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ns.Close() })
	h, err := netlink.NewHandleAt(ns)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	for _, name := range []string{"lo"} {
		l, err := h.LinkByName(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.LinkSetUp(l); err != nil {
			t.Fatal(err)
		}
	}
	// The data path is a dummy interface: it needs no neighbor and a capture
	// socket sees every packet sent out of it.
	dummy := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "sr0"}}
	if err := h.LinkAdd(dummy); err != nil {
		t.Fatal(err)
	}
	if err := h.LinkSetUp(dummy); err != nil {
		t.Fatal(err)
	}
	lo := dummy
	addr, _ := netlink.ParseAddr("2001:db8:ff::1/128")
	addr.Flags = unix.IFA_F_NODAD
	if err := h.AddrAdd(lo, addr); err != nil {
		t.Fatal(err)
	}
	return ns, h
}

func addrs(ss ...string) []netip.Addr {
	var out []netip.Addr
	for _, s := range ss {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func TestNetlinkRoundTrip(t *testing.T) {
	_, h := newNS(t)
	k := NewKernelIn(h, 201)
	other := NewKernelIn(h, 99) // a different owner in the same table

	want := KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:1::/48"), Table: 254, Interface: "sr0", Mode: ModeEncapRed,
		Segments: addrs("fc00:0:3:4::", "fc00:0:5::", "fc00:0:9::")}
	if err := k.Replace(want); err != nil {
		t.Fatal(err)
	}
	v4 := KernelRoute{Prefix: netip.MustParsePrefix("10.7.0.0/16"), Table: 254, Interface: "sr0", Mode: ModeEncap, Segments: addrs("fc00:0:3::")}
	if err := k.Replace(v4); err != nil {
		t.Fatal(err)
	}
	foreign := KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:2::/48"), Table: 254, Interface: "sr0", Mode: ModeEncap, Segments: addrs("fc00:0:3::")}
	if err := other.Replace(foreign); err != nil {
		t.Fatal(err)
	}

	got, err := k.Owned(254)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d owned routes, want 2 (the other owner's must not be listed): %+v", len(got), got)
	}
	byPrefix := map[netip.Prefix]KernelRoute{}
	for _, r := range got {
		byPrefix[r.Prefix] = r
	}
	if r := byPrefix[want.Prefix]; r.Mode != ModeEncapRed || r.Interface != "sr0" || !slices.Equal(r.Segments, want.Segments) {
		t.Errorf("read back %+v, want %+v", r, want)
	}
	if r := byPrefix[v4.Prefix]; r.Mode != ModeEncap || !slices.Equal(r.Segments, v4.Segments) {
		t.Errorf("IPv4 route read back %+v", r)
	}

	// Replacing is in place: one route, new segments.
	want.Segments = addrs("fc00:0:6::")
	if err := k.Replace(want); err != nil {
		t.Fatal(err)
	}
	got, _ = k.Owned(254)
	if len(got) != 2 {
		t.Fatalf("a replace made %d routes", len(got))
	}
	for _, r := range got {
		if r.Prefix == want.Prefix && !slices.Equal(r.Segments, want.Segments) {
			t.Errorf("the replace did not take: %+v", r)
		}
	}

	// Delete removes only that route, and twice is fine.
	for range 2 {
		if err := k.Delete(want); err != nil {
			t.Fatal(err)
		}
	}
	got, _ = k.Owned(254)
	if len(got) != 1 || got[0].Prefix != v4.Prefix {
		t.Errorf("after delete: %+v", got)
	}
	if foreignGot, _ := other.Owned(254); len(foreignGot) != 1 {
		t.Error("deleting removed another owner's route")
	}
	// A table the agent never wrote to is empty.
	if got, _ := k.Owned(100); len(got) != 0 {
		t.Errorf("table 100: %+v", got)
	}
	if err := k.Replace(KernelRoute{Prefix: want.Prefix, Table: 254, Interface: "nope0", Mode: ModeEncap, Segments: want.Segments}); err == nil {
		t.Error("a route on a missing interface was accepted")
	}
}

func TestNetlinkRoutesInAnotherTable(t *testing.T) {
	_, h := newNS(t)
	k := NewKernelIn(h, 201)
	r := KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:1::/48"), Table: 100, Interface: "sr0", Mode: ModeEncap, Segments: addrs("fc00:0:3::")}
	if err := k.Replace(r); err != nil {
		t.Fatal(err)
	}
	if got, _ := k.Owned(100); len(got) != 1 {
		t.Errorf("table 100: %+v", got)
	}
	if got, _ := k.Owned(254); len(got) != 0 {
		t.Errorf("table 254: %+v", got)
	}
}

// packet is what the kernel put on the wire.
type packet struct {
	dst      netip.Addr
	segments []netip.Addr // as in the SRH, last segment first
	segLeft  int
	hasSRH   bool
	inner    byte // next header after the encapsulation
}

func parsePacket(b []byte) (packet, bool) {
	if len(b) < 40 || b[0]>>4 != 6 {
		return packet{}, false
	}
	dst, _ := netip.AddrFromSlice(b[24:40])
	p := packet{dst: dst}
	switch b[6] {
	case 43: // an SRH
		if len(b) < 48 || b[42] != 4 {
			return packet{}, false
		}
		p.hasSRH, p.segLeft = true, int(b[43])
		last := int(b[44])
		for i := 0; i <= last; i++ {
			a, _ := netip.AddrFromSlice(b[48+16*i : 64+16*i])
			p.segments = append(p.segments, a)
		}
		p.inner = b[40]
	case 41, 4: // IPv6 or IPv4 inside, no SRH
		p.inner = b[6]
	case 17: // not encapsulated at all: the test's assertions say so
		p.inner = b[6]
	default:
		return packet{}, false
	}
	return p, true
}

// capture sends one UDP packet to dst inside ns and returns the first
// encapsulated packet that loopback carries.
func capture(t *testing.T, ns netns.NsHandle, dst string) packet {
	t.Helper()
	var got packet
	var found bool
	inNS(t, ns, func() {
		fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_DGRAM, int(htons(unix.ETH_P_ALL)))
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = unix.Close(fd) }()
		lo, err := net.InterfaceByName("sr0")
		if err != nil {
			t.Error(err)
			return
		}
		if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ALL), Ifindex: lo.Index}); err != nil {
			t.Error(err)
			return
		}
		tv := unix.NsecToTimeval(int64(5 * time.Second)) // a guard against a hung test
		if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &tv); err != nil {
			t.Error(err)
			return
		}
		c, err := net.DialUDP("udp6", &net.UDPAddr{IP: net.ParseIP("2001:db8:ff::1")}, &net.UDPAddr{IP: net.ParseIP(dst), Port: 9})
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = c.Close() }()
		if _, err := c.Write([]byte("probe")); err != nil {
			t.Errorf("sending the probe: %v", err)
			return
		}
		buf := make([]byte, 2048)
		// Only an all-protocol socket sees outgoing packets. Neighbor and router
		// chatter arrives too, and is skipped.
		for range 64 {
			n, _, err := unix.Recvfrom(fd, buf, 0)
			if err != nil {
				t.Errorf("no packet: %v", err)
				return
			}
			if p, ok := parsePacket(buf[:n]); ok {
				got, found = p, true
				return
			}
		}
	})
	if !found {
		t.Fatal("no encapsulated packet was seen")
	}
	return got
}

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// TestTheKernelPutsTheSegmentsInPathOrder checks, on the wire, what a round
// trip cannot: that the first segment of the path is the outer destination and
// the SRH lists the others the way RFC 8754 does (last segment first). A
// reversed list would round-trip through netlink and still be wrong.
func TestTheKernelPutsTheSegmentsInPathOrder(t *testing.T) {
	ns, h := newNS(t)
	k := NewKernelIn(h, 201)
	segs := addrs("fc00:0:3:4::", "fc00:0:5::", "fc00:0:9::")
	// The outer destination needs a route to leave by.
	for _, p := range []string{"fc00:0:3:4::/128"} {
		_, dst, _ := net.ParseCIDR(p)
		l, _ := h.LinkByName("sr0")
		if err := h.RouteAdd(&netlink.Route{LinkIndex: l.Attrs().Index, Dst: dst}); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name string
		mode Mode
		// The SRH the kernel writes, last segment first.
		srh     []string
		segLeft int
	}{
		{"H.Encaps puts every segment in the SRH", ModeEncap, []string{"fc00:0:9::", "fc00:0:5::", "fc00:0:3:4::"}, 2},
		// RFC 8986: the first segment is left out of the list but still counted
		// in Segments Left, so a router that receives the packet finds it
		// pointing at the next segment.
		{"H.Encaps.Red leaves the first segment to the outer destination", ModeEncapRed, []string{"fc00:0:9::", "fc00:0:5::"}, 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := k.Replace(KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:1::/48"), Table: 254, Interface: "sr0", Mode: tc.mode, Segments: segs}); err != nil {
				t.Fatal(err)
			}
			p := capture(t, ns, "2001:db8:1::5")
			if p.dst != segs[0] {
				t.Errorf("outer destination %s, want the first segment %s", p.dst, segs[0])
			}
			if !p.hasSRH {
				t.Fatal("no SRH")
			}
			var got []string
			for _, a := range p.segments {
				got = append(got, a.String())
			}
			if !slices.Equal(got, tc.srh) || p.segLeft != tc.segLeft {
				t.Errorf("SRH %v with %d segments left, want %v with %d", got, p.segLeft, tc.srh, tc.segLeft)
			}
		})
	}

	t.Run("H.Encaps.Red with one segment has no SRH", func(t *testing.T) {
		if err := k.Replace(KernelRoute{Prefix: netip.MustParsePrefix("2001:db8:1::/48"), Table: 254, Interface: "sr0", Mode: ModeEncapRed, Segments: segs[:1]}); err != nil {
			t.Fatal(err)
		}
		p := capture(t, ns, "2001:db8:1::5")
		if p.dst != segs[0] || p.hasSRH {
			t.Errorf("packet %+v: want the carrier as outer destination and no SRH", p)
		}
	})
}
