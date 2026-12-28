// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

func srOwner(headend string, color uint32, endpoint string) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_SrPolicy{
		SrPolicy: &commonpb.SrPolicyKey{Headend: headend, Color: color, Endpoint: endpoint}}}
}

func classOwner(id string) *commonpb.ReservationOwner {
	return &commonpb.ReservationOwner{Owner: &commonpb.ReservationOwner_PathClass{PathClass: &commonpb.PathClassKey{ClassId: id}}}
}

func TestCanonicalOwnerSameOwner(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b *commonpb.ReservationOwner
	}{
		{"IPv6 case", srOwner("2001:DB8::1", 100, "2001:db8::2"), srOwner("2001:db8::1", 100, "2001:DB8::2")},
		{"IPv6 zeros, compressed or not", srOwner("2001:db8:0:0:0:0:0:1", 100, "2001:db8::2"), srOwner("2001:db8::1", 100, "2001:0db8:0000::0002")},
		{"IPv6 leading zeros", srOwner("2001:0db8::0001", 7, "fc00:0:0:0:0:0:0:5"), srOwner("2001:db8::1", 7, "fc00::5")},
		{"null endpoint, empty or ::", srOwner("2001:db8::1", 100, ""), srOwner("2001:db8::1", 100, "::")},
		{"null endpoint, IPv6 zero spelled out", srOwner("2001:db8::1", 100, "0:0:0:0:0:0:0:0"), srOwner("2001:db8::1", 100, "")},
		{"null endpoint of an IPv4 headend", srOwner("192.0.2.1", 5, ""), srOwner("192.0.2.1", 5, "0.0.0.0")},
		{"path class", classOwner("c1"), classOwner("c1")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := canonicalOwner(tc.a)
			if err != nil {
				t.Fatal(err)
			}
			b, err := canonicalOwner(tc.b)
			if err != nil {
				t.Fatal(err)
			}
			if a != b {
				t.Errorf("%v and %v are different owners", a, b)
			}
		})
	}
}

func TestCanonicalOwnerDifferentOwner(t *testing.T) {
	base := srOwner("2001:db8::1", 100, "2001:db8::2")
	for name, other := range map[string]*commonpb.ReservationOwner{
		"color":             srOwner("2001:db8::1", 101, "2001:db8::2"),
		"headend":           srOwner("2001:db8::3", 100, "2001:db8::2"),
		"endpoint":          srOwner("2001:db8::1", 100, "2001:db8::4"),
		"null endpoint":     srOwner("2001:db8::1", 100, ""),
		"path class":        classOwner("2001:db8::1|100|2001:db8::2"),
		"IPv4 vs IPv4-in-6": srOwner("::ffff:192.0.2.1", 100, "2001:db8::2"),
	} {
		a, _ := canonicalOwner(base)
		b, err := canonicalOwner(other)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if a == b {
			t.Errorf("%s: owners are the same, want different", name)
		}
	}
	// A different family is a different owner.
	a, _ := canonicalOwner(srOwner("192.0.2.1", 5, ""))
	b, _ := canonicalOwner(srOwner("2001:db8::1", 5, ""))
	if a == b {
		t.Error("IPv4 and IPv6 headends are the same owner")
	}
}

func TestCanonicalOwnerRejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    *commonpb.ReservationOwner
		want string
	}{
		{"not set", &commonpb.ReservationOwner{}, "not set"},
		{"nil", nil, "not set"},
		{"no headend", srOwner("", 1, "2001:db8::2"), "headend"},
		{"bad headend", srOwner("router1", 1, "2001:db8::2"), "headend"},
		{"zone", srOwner("fe80::1%eth0", 1, ""), "zone"},
		{"color 0", srOwner("2001:db8::1", 0, ""), "color"},
		{"bad endpoint", srOwner("2001:db8::1", 1, "nope"), "endpoint"},
		{"empty path class", classOwner(""), "empty"},
		{"long path class", classOwner(strings.Repeat("x", maxPathClassBytes+1)), "longer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := canonicalOwner(tc.o)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// A stored key parses back to the owner it came from, in canonical form.
func TestOwnerRoundTrip(t *testing.T) {
	for _, in := range []*commonpb.ReservationOwner{
		srOwner("2001:DB8:0::1", 4294967295, ""),
		srOwner("192.0.2.1", 1, "198.51.100.7"),
		classOwner("a|b|c"),
	} {
		k, err := canonicalOwner(in)
		if err != nil {
			t.Fatal(err)
		}
		out, err := k.owner()
		if err != nil {
			t.Fatal(err)
		}
		k2, err := canonicalOwner(out)
		if err != nil || k2 != k {
			t.Errorf("round trip of %v gave %v, %v", k, k2, err)
		}
		if p := out.GetSrPolicy(); p != nil && strings.ContainsAny(p.GetHeadend(), "ABCDEF") {
			t.Errorf("headend %q is not in canonical form", p.GetHeadend())
		}
		if proto.Equal(in, out) && in.GetSrPolicy() != nil && in.GetSrPolicy().GetEndpoint() == "" {
			t.Error("a null endpoint came back empty, want an address")
		}
	}
}
