// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package graph_test

import (
	"net/netip"
	"strconv"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
	"github.com/segmentrouting/dsdn/internal/datasettest"
	"github.com/segmentrouting/dsdn/pkg/graph"
)

func pfx(cidr string, class topologypb.PrefixClass) *topologypb.Element {
	p := netip.MustParsePrefix(cidr)
	return &topologypb.Element{Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{
		Key: cidr, Prefix: p.Addr().String(), Length: uint32(p.Bits()), PrefixClass: class}}}
}

func adv(cidr, router string, reAdvertised bool) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: &topologypb.PrefixAdvertisement{
		Key: cidr + "_" + router + "_" + map[bool]string{true: "re", false: "or"}[reAdvertised], AdvertiserKey: router, PrefixKey: cidr,
		Source: &topologypb.PrefixAdvertisement_Igp{Igp: &topologypb.IgpPrefixAttributes{ReAdvertised: reAdvertised}}}}}
}

var other = topologypb.PrefixClass_PREFIX_CLASS_OTHER

func lookupGraph(t *testing.T, els ...*topologypb.Element) *graph.Graph {
	t.Helper()
	all := []*topologypb.Element{el(node("a")), el(node("b")), el(node("c"))}
	g := graph.New()
	if err := g.Load(1, append(all, els...)); err != nil {
		t.Fatal(err)
	}
	return g
}

func routers(m graph.Match) string { return m.Prefix.String() + " " + strings.Join(m.Routers, ",") }

func TestLookupLongestPrefix(t *testing.T) {
	g := lookupGraph(t,
		pfx("2001:db8::/32", other), adv("2001:db8::/32", "a", false),
		pfx("2001:db8:1::/48", other), adv("2001:db8:1::/48", "b", false),
		pfx("10.0.0.0/8", other), adv("10.0.0.0/8", "c", false),
		pfx("10.1.2.3/32", topologypb.PrefixClass_PREFIX_CLASS_LOOPBACK), adv("10.1.2.3/32", "a", false),
	)
	tests := []struct{ q, want string }{
		{"2001:db8:1::5/128", "2001:db8:1::/48 b"},
		{"2001:db8:2::5/128", "2001:db8::/32 a"},
		{"2001:db8:1::/64", "2001:db8:1::/48 b"}, // a prefix query: the longest that covers it
		{"2001:db8::/16", ""},                    // a prefix wider than anything advertised is not covered
		{"10.1.2.3/32", "10.1.2.3/32 a"},
		{"10.1.2.4/32", "10.0.0.0/8 c"},
		{"2002::1/128", ""},
		{"192.0.2.1/32", ""},
	}
	for _, tc := range tests {
		m, ok := g.Lookup(netip.MustParsePrefix(tc.q))
		got := ""
		if ok {
			got = routers(m)
		}
		if got != tc.want {
			t.Errorf("Lookup(%s) = %q, want %q", tc.q, got, tc.want)
		}
	}
}

func TestLookupSkipsWhatIsNotADestination(t *testing.T) {
	g := lookupGraph(t,
		pfx("2001:db8::/32", other), adv("2001:db8::/32", "a", false),
		pfx("2001:db8:1::/127", topologypb.PrefixClass_PREFIX_CLASS_POINT_TO_POINT), adv("2001:db8:1::/127", "b", false),
		pfx("fc00:0:2::/48", topologypb.PrefixClass_PREFIX_CLASS_SRV6_LOCATOR), adv("fc00:0:2::/48", "b", false),
	)
	for _, q := range []string{"2001:db8:1::1/128", "fc00:0:2::1/128"} {
		m, ok := g.Lookup(netip.MustParsePrefix(q))
		if q[0] == '2' && (!ok || m.Prefix.String() != "2001:db8::/32") {
			t.Errorf("a link prefix must fall through to the covering one: %v %v", m, ok)
		}
		if q[0] == 'f' && ok {
			t.Errorf("a SID must not resolve: %v", m)
		}
	}
}

func TestLookupPrefersOriginatorsAndIgnoresUnknownRouters(t *testing.T) {
	g := lookupGraph(t,
		pfx("2001:db8::/32", other),
		adv("2001:db8::/32", "b", true),  // re-advertised between levels
		adv("2001:db8::/32", "a", false), // the originator
		adv("2001:db8::/32", "ghost", false),
	)
	m, ok := g.Lookup(netip.MustParsePrefix("2001:db8::1/128"))
	if !ok || routers(m) != "2001:db8::/32 a" {
		t.Fatalf("match = %v", m)
	}
	// With no originator, the re-advertising routers are what there is.
	g = lookupGraph(t, pfx("2001:db8::/32", other), adv("2001:db8::/32", "c", true), adv("2001:db8::/32", "b", true))
	if m, _ = g.Lookup(netip.MustParsePrefix("2001:db8::1/128")); routers(m) != "2001:db8::/32 b,c" {
		t.Fatalf("match = %v", m)
	}
}

func TestOneRouterInTwoLevelsIsOneRouter(t *testing.T) {
	l1 := adv("2001:db8::/32", "a", false)
	l2 := adv("2001:db8::/32", "a", false)
	l2.GetPrefixAdvertisement().Key = "2001:db8::/32_a_l2"
	g := lookupGraph(t, pfx("2001:db8::/32", other), l1, l2)
	if m, _ := g.Lookup(netip.MustParsePrefix("2001:db8::1/128")); routers(m) != "2001:db8::/32 a" {
		t.Fatalf("match = %v", m)
	}
}

func TestLookupFallsBackWhenTheLongerPrefixHasNoRouter(t *testing.T) {
	g := lookupGraph(t,
		pfx("2001:db8::/32", other), adv("2001:db8::/32", "a", false),
		pfx("2001:db8:1::/48", other), adv("2001:db8:1::/48", "ghost", false),
	)
	if m, ok := g.Lookup(netip.MustParsePrefix("2001:db8:1::1/128")); !ok || routers(m) != "2001:db8::/32 a" {
		t.Fatalf("match = %v, %v", m, ok)
	}
}

func TestPrefixChangesAreApplied(t *testing.T) {
	g := lookupGraph(t)
	up, del := topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE
	q := netip.MustParsePrefix("2001:db8::1/128")
	apply := func(seq uint64, op topologypb.ChangeOp, e *topologypb.Element) {
		t.Helper()
		if err := g.Apply(&topologypb.TopologyChange{Sequence: seq, Op: op, Element: e}); err != nil {
			t.Fatal(err)
		}
	}
	// The advertisement may arrive before its prefix.
	apply(2, up, adv("2001:db8::/32", "a", false))
	if _, ok := g.Lookup(q); ok {
		t.Fatal("matched before the prefix arrived")
	}
	apply(3, up, pfx("2001:db8::/32", other))
	if m, ok := g.Lookup(q); !ok || routers(m) != "2001:db8::/32 a" {
		t.Fatalf("match = %v, %v", m, ok)
	}
	apply(4, up, adv("2001:db8::/32", "b", false))
	if m, _ := g.Lookup(q); routers(m) != "2001:db8::/32 a,b" {
		t.Fatalf("anycast: %v", m)
	}
	apply(5, del, adv("2001:db8::/32", "a", false))
	if m, _ := g.Lookup(q); routers(m) != "2001:db8::/32 b" {
		t.Fatalf("after withdrawing a: %v", m)
	}
	apply(6, del, pfx("2001:db8::/32", other))
	if _, ok := g.Lookup(q); ok {
		t.Fatal("matched after the prefix was deleted")
	}
	// Re-adding it must work: the length counters were kept in step.
	apply(7, up, pfx("2001:db8::/32", other))
	if _, ok := g.Lookup(q); !ok {
		t.Fatal("did not match after the prefix came back")
	}
}

func TestBGPAdvertisementsAreIgnored(t *testing.T) {
	bgp := &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: &topologypb.PrefixAdvertisement{
		Key: "bgp", AdvertiserKey: "a", PrefixKey: "2001:db8::/32",
		Source: &topologypb.PrefixAdvertisement_Bgp{Bgp: &topologypb.BgpPrefixAttributes{}}}}}
	g := lookupGraph(t, pfx("2001:db8::/32", other), bgp)
	if _, ok := g.Lookup(netip.MustParsePrefix("2001:db8::1/128")); ok {
		t.Fatal("a BGP advertisement located an IGP router")
	}
}

func TestDatasetPrefixes(t *testing.T) {
	net := datasettest.Load(t, "srv6-labs-22")
	// A router's loopback resolves to that router.
	m, ok := net.Graph.Lookup(netip.MustParsePrefix("10.0.0.29/32"))
	if !ok || len(m.Routers) != 1 {
		t.Fatalf("loopback: %v, %v", m, ok)
	}
	// Every advertised loopback and ordinary prefix resolves to routers that exist.
	n := 0
	for _, e := range net.Elements {
		p := e.GetPrefix()
		if p == nil || p.PrefixClass == topologypb.PrefixClass_PREFIX_CLASS_POINT_TO_POINT || p.PrefixClass == topologypb.PrefixClass_PREFIX_CLASS_SRV6_LOCATOR {
			continue
		}
		q := netip.MustParsePrefix(p.Prefix + "/" + strconv.FormatUint(uint64(p.Length), 10))
		m, ok := net.Graph.Lookup(q)
		if !ok || len(m.Routers) == 0 {
			t.Errorf("%s does not resolve", q)
			continue
		}
		n++
	}
	if n == 0 {
		t.Fatal("no prefixes checked")
	}
}
