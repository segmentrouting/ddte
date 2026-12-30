// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package parity_test

import (
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology/parity"
)

func link(key string, delay uint32) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: key, LocalNodeKey: "a", RemoteNodeKey: "b", LocalIp: "10.0.0.1", IgpMetric: 10, DelayUs: &delay}}}
}

func node(key string) *topologypb.Element {
	return &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: key, Name: key}}}
}

func TestCompare(t *testing.T) {
	a := []*topologypb.Element{node("n1"), node("n2"), link("l1", 100), link("l2", 5)}
	b := []*topologypb.Element{node("n1"), node("n3"), link("l1", 100), link("l2", 6)}
	r, err := parity.Compare(a, b, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r.Same != 2 || len(r.OnlyA) != 1 || r.OnlyA[0] != "node n2" || len(r.OnlyB) != 1 || r.OnlyB[0] != "node n3" || len(r.Differ) != 1 || !strings.HasPrefix(r.Differ[0], "link l2") {
		t.Errorf("report %+v", r)
	}
	if r.Empty() {
		t.Error("a report with differences is empty")
	}
	same, err := parity.Compare(a, a, nil)
	if err != nil || !same.Empty() || same.Same != 4 {
		t.Errorf("%+v %v", same, err)
	}
}

// Fields no path computation reads do not count as a difference.
func TestCompareIgnoresWhatNothingReads(t *testing.T) {
	x, y := link("l", 1), link("l", 1)
	y.GetLink().LocalIp = "10.9.9.9"
	zero := uint32(0)
	y.GetLink().DelayVariationUs = &zero
	if r, err := parity.Compare([]*topologypb.Element{x}, []*topologypb.Element{y}, nil); err != nil || !r.Empty() {
		t.Errorf("%+v %v", r, err)
	}
}

func TestCompareKeepsOnlyWhatKeepSelects(t *testing.T) {
	peering := &topologypb.Element{Kind: &topologypb.Element_BgpPeeringLink{BgpPeeringLink: &topologypb.BgpPeeringLink{Key: "p"}}}
	r, err := parity.Compare([]*topologypb.Element{node("n"), peering}, []*topologypb.Element{node("n")}, parity.IGP)
	if err != nil || !r.Empty() {
		t.Errorf("%+v %v", r, err)
	}
	r, _ = parity.Compare([]*topologypb.Element{node("n"), peering}, []*topologypb.Element{node("n")}, nil)
	if len(r.OnlyA) != 1 {
		t.Errorf("without keep the peering link is compared: %+v", r)
	}
}

func TestReadElementsAcceptsBothFormats(t *testing.T) {
	const list = `[{"node":{"key":"n1","name":"r1"}},{"link":{"key":"l1","localNodeKey":"n1","remoteNodeKey":"n2"}}]`
	for name, in := range map[string]string{
		"the array of ddtectl topology show -o json": list,
		"an agent's dump": `{"feed":"service-layer","ready":true,"elements":` + list + `}`,
	} {
		els, err := parity.ReadElements(strings.NewReader(in))
		if err != nil || len(els) != 2 || parity.Key(els[0]) != "node n1" || parity.Key(els[1]) != "link l1" {
			t.Errorf("%s: %v %v", name, els, err)
		}
	}
	for _, bad := range []string{``, `42`, `[{"node":{"nonsense":1}}`} {
		if _, err := parity.ReadElements(strings.NewReader(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
