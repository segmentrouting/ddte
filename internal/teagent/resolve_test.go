// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"errors"
	"net/netip"
	"strings"
	"testing"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/graph"
)

func testResolver(t *testing.T) *Resolver {
	t.Helper()
	node := func(k string) *topologypb.Element {
		return &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: k}}}
	}
	prefix := func(cidr string) []*topologypb.Element {
		p := netip.MustParsePrefix(cidr)
		return []*topologypb.Element{
			{Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{Key: cidr, Prefix: p.Addr().String(), Length: uint32(p.Bits()), PrefixClass: topologypb.PrefixClass_PREFIX_CLASS_OTHER}}},
		}
	}
	adv := func(cidr, router string) *topologypb.Element {
		return &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: &topologypb.PrefixAdvertisement{
			Key: cidr + router, AdvertiserKey: router, PrefixKey: cidr, Source: &topologypb.PrefixAdvertisement_Igp{Igp: &topologypb.IgpPrefixAttributes{}}}}}
	}
	els := []*topologypb.Element{node("a"), node("b")}
	els = append(els, prefix("2001:db8:a::/48")...)
	els = append(els, adv("2001:db8:a::/48", "a"))
	els = append(els, prefix("2001:db8:b::/48")...)
	els = append(els, adv("2001:db8:b::/48", "b"))
	els = append(els, prefix("10.0.0.0/8")...)
	els = append(els, adv("10.0.0.0/8", "b"))
	g := graph.New()
	if err := g.Load(1, els); err != nil {
		t.Fatal(err)
	}
	return &Resolver{Graph: g, Services: map[string]netip.Prefix{"llm": netip.MustParsePrefix("2001:db8:b::/48"), "dark": netip.MustParsePrefix("2001:db8:ff::/48")}}
}

func dest(kind, v string) *commonpb.Destination {
	switch kind {
	case "address":
		return &commonpb.Destination{Target: &commonpb.Destination_Address{Address: v}}
	case "prefix":
		return &commonpb.Destination{Target: &commonpb.Destination_Prefix{Prefix: v}}
	}
	return &commonpb.Destination{Target: &commonpb.Destination_ServiceName{ServiceName: v}}
}

func TestDestination(t *testing.T) {
	r := testResolver(t)
	tests := []struct {
		name    string
		d       *commonpb.Destination
		want    string
		wantErr error
	}{
		{"host address", dest("address", "2001:db8:b::7"), "2001:db8:b::/48 b", nil},
		{"prefix inside an advertised one", dest("prefix", "2001:db8:a:1::/64"), "2001:db8:a::/48 a", nil},
		{"the advertised prefix itself", dest("prefix", "2001:db8:a::/48"), "2001:db8:a::/48 a", nil},
		{"an IPv4 address", dest("address", "10.1.2.3"), "10.0.0.0/8 b", nil},
		{"IPv4-mapped IPv6 is IPv4", dest("address", "::ffff:10.1.2.3"), "10.0.0.0/8 b", nil},
		{"a service name", dest("service", "llm"), "2001:db8:b::/48 b", nil},
		{"a service whose prefix is not advertised", dest("service", "dark"), "", ErrNoRoute},
		{"an unknown service", dest("service", "nope"), "", ErrUnknownService},
		{"not advertised", dest("address", "2001:db8:c::1"), "", ErrNoRoute},
		{"a prefix wider than any advertised", dest("prefix", "2001:db8::/32"), "", ErrNoRoute},
		{"garbage address", dest("address", "not-an-ip"), "", ErrInvalid},
		{"garbage prefix", dest("prefix", "2001:db8::/129"), "", ErrInvalid},
		{"empty address", dest("address", ""), "", ErrInvalid},
		{"unspecified", dest("address", "::"), "", ErrInvalid},
		{"multicast", dest("address", "ff02::1"), "", ErrInvalid},
		{"loopback", dest("address", "::1"), "", ErrInvalid},
		{"link local", dest("address", "fe80::1"), "", ErrInvalid},
		{"zone", dest("address", "2001:db8:b::7%eth0"), "", ErrInvalid},
		{"no destination", &commonpb.Destination{}, "", ErrInvalid},
		{"nil destination", nil, "", ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := r.Destination(tc.d)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err == nil && got.Prefix.String()+" "+strings.Join(got.Routers, ",") != tc.want {
				t.Fatalf("got %v, want %s", got, tc.want)
			}
		})
	}
}

func TestSource(t *testing.T) {
	r := testResolver(t)
	if got, err := r.Source("2001:db8:a::99"); err != nil || got.Routers[0] != "a" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := r.Source("2001:db8:ee::1"); !errors.Is(err, ErrNoRoute) {
		t.Fatalf("err = %v", err)
	}
	if _, err := r.Source("zzz"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
}
