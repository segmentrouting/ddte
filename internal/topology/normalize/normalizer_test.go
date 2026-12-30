// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package normalize

import (
	"testing"
	"time"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

const (
	rA = "0000.0000.0001"
	rB = "0000.0000.0002"
)

func u32(v uint32) *uint32 { return &v }

type rig struct {
	t *testing.T
	n *Normalizer
}

func newRig(t *testing.T) *rig { return &rig{t: t, n: New(nil, "test")} }

func (r *rig) put(rec Record) []topology.Change {
	r.t.Helper()
	ch, err := r.n.Put(r.n.Source(), Stamp{At: time.Unix(1, 0), Topic: "test"}, rec)
	if err != nil {
		r.t.Fatal(err)
	}
	return ch
}

func (r *rig) del(rec Record) []topology.Change {
	r.t.Helper()
	ch, err := r.n.Delete(r.n.Source(), Stamp{At: time.Unix(2, 0), Topic: "test"}, rec)
	if err != nil {
		r.t.Fatal(err)
	}
	return ch
}

func (r *rig) links() []*topologypb.Link {
	var out []*topologypb.Link
	for _, e := range r.n.Elements() {
		if l := e.GetLink(); l != nil {
			out = append(out, l)
		}
	}
	return out
}

func node(id string, proto int, mts ...uint32) *Node {
	return &Node{IGPRouterID: id, Protocol: proto, MTIDs: mts}
}

func link(proto int, from, to string, local, remote uint32, mt uint32, localIP, remoteIP string) *Link {
	return &Link{
		Protocol: proto, IGPRouterID: from, RemoteIGPRouterID: to, MTIDs: []uint32{mt},
		LocalLinkID: u32(local), RemoteLinkID: u32(remote), LocalIP: localIP, RemoteIP: remoteIP, IGPMetric: 10,
	}
}

func TestMTIDsAreMaskedToTwelveBits(t *testing.T) {
	r := newRig(t)
	r.put(node(rA, ProtoISISL2, 0, 16386)) // MT 2 with the A flag
	r.put(node(rB, ProtoISISL2, 0, 2))
	r.put(link(ProtoISISL2, rA, rB, 1, 2, 16386, "", ""))
	nd := r.n.Elements()[0].GetNode()
	if got := nd.MtIds; len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("node MT IDs = %v, want [0 2]", got)
	}
	ls := r.links()
	if len(ls) != 1 || ls[0].MtId != 2 || ls[0].Key != topology.LinkKey(0, 2, topology.NodeKey(0, rA), "id1", topology.NodeKey(0, rB), "id2") {
		t.Fatalf("links = %v", ls)
	}
	// A withdrawal that names the MT with its flag finds the same link.
	if ch := r.del(link(ProtoISISL2, rA, rB, 1, 2, 16386, "", "")); len(ch) != 1 {
		t.Fatalf("changes = %v", ch)
	}
	if len(r.links()) != 0 {
		t.Fatal("the link is still there")
	}
}

func TestARecordSentAgainChangesNothing(t *testing.T) {
	r := newRig(t)
	r.put(node(rA, ProtoISISL2, 0))
	r.put(node(rB, ProtoISISL2, 0))
	l := link(ProtoISISL2, rA, rB, 1, 2, 0, "10.0.0.1", "10.0.0.2")
	if ch := r.put(l); len(ch) != 1 {
		t.Fatalf("first: %v", ch)
	}
	cp := *l
	if ch := r.put(&cp); len(ch) != 0 {
		t.Fatalf("an unchanged record changed %d elements", len(ch))
	}
	cp.IGPMetric = 20
	if ch := r.put(&cp); len(ch) != 1 || ch[0].Element.GetLink().IgpMetric != 20 {
		t.Fatalf("a changed metric: %v", ch)
	}
}

// The records of the two IS-IS levels are held separately and merged into one
// element: withdrawing one leaves the other.
func TestLevelsAreMergedInTheNormalizerNotTheTracker(t *testing.T) {
	r := newRig(t)
	r.put(node(rA, ProtoISISL1, 0))
	r.put(node(rA, ProtoISISL2, 0))
	r.put(node(rB, ProtoISISL2, 0))
	l2 := link(ProtoISISL2, rA, rB, 1, 2, 0, "", "")
	l1 := link(ProtoISISL1, rA, rB, 1, 2, 0, "", "")
	l1.IGPMetric = 5
	r.put(l1)
	r.put(l2)
	if ls := r.links(); len(ls) != 1 || ls[0].IgpMetric != 10 || ls[0].Protocol != topologypb.Protocol_PROTOCOL_ISIS_L2 {
		t.Fatalf("links = %v, want the Level 2 record's", ls)
	}
	r.del(l2)
	if ls := r.links(); len(ls) != 1 || ls[0].IgpMetric != 5 {
		t.Fatalf("links = %v, want the Level 1 record's", ls)
	}
	r.del(l1)
	if len(r.links()) != 0 {
		t.Fatal("the link is still there")
	}
	if len(r.n.addrLinks) != 0 || len(r.n.linkAddrs) != 0 || len(r.n.links) != 0 {
		t.Fatalf("state left behind: %d %d %d", len(r.n.addrLinks), len(r.n.linkAddrs), len(r.n.links))
	}
}

// A withdrawal that has no interface IDs finds its link by nodes, MT and
// addresses, and the address index follows the links that are held.
func TestAddressIndexFollowsTheLinksHeld(t *testing.T) {
	r := newRig(t)
	r.put(node(rA, ProtoISISL2, 0, 2))
	r.put(node(rB, ProtoISISL2, 0, 2))
	r.put(link(ProtoISISL2, rA, rB, 1, 2, 2, "2001:db8::1", "2001:db8::2"))
	r.put(link(ProtoISISL2, rB, rA, 2, 1, 2, "2001:db8::2", "2001:db8::1"))
	if len(r.n.addrLinks) != 2 || len(r.n.linkAddrs) != 2 {
		t.Fatalf("address index holds %d and %d entries for 2 links", len(r.n.addrLinks), len(r.n.linkAddrs))
	}
	withdrawal := &Link{Protocol: ProtoISISL2, IGPRouterID: rA, RemoteIGPRouterID: rB, MTIDs: []uint32{2}, LocalIP: "2001:db8::1", RemoteIP: "2001:db8::2"}
	if ch := r.del(withdrawal); len(ch) != 1 {
		t.Fatalf("changes = %v", ch)
	}
	if len(r.links()) != 1 || len(r.n.addrLinks) != 1 || len(r.n.linkAddrs) != 1 {
		t.Fatalf("%d links, index %d and %d", len(r.links()), len(r.n.addrLinks), len(r.n.linkAddrs))
	}
	if c := r.n.Counts(); len(c) != 0 {
		t.Fatalf("counts = %v", c)
	}
	r.del(withdrawal) // nothing to match now: counted, and the other link stays
	if len(r.links()) != 1 || r.n.Counts()["test/delete_matches_nothing"] != 1 {
		t.Fatalf("links %d, counts %v", len(r.links()), r.n.Counts())
	}
}

func TestInvalidRecordsAreRejected(t *testing.T) {
	r := newRig(t)
	for name, rec := range map[string]Record{
		"node without a router ID": &Node{Protocol: ProtoISISL2},
		"link without an end":      &Link{Protocol: ProtoISISL2, IGPRouterID: rA, RemoteIGPRouterID: rB, LocalLinkID: u32(1)},
		"sid without an address":   &SID{IGPRouterID: rA, Protocol: ProtoISISL2},
		"prefix without a prefix":  &Prefix{IGPRouterID: rA, Protocol: ProtoISISL2},
		"epe without a BGP ID":     &EPELink{LocalIP: "1.1.1.1", RemoteIP: "1.1.1.2"},
		"session without a BGP ID": &Session{LocalIP: "1.1.1.1", RemoteIP: "1.1.1.2"},
	} {
		if _, err := r.n.Put(r.n.Source(), Stamp{Topic: "test"}, rec); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := r.n.Put(r.n.Source(), Stamp{}, nil); err == nil {
		t.Error("a nil record was accepted")
	}
}
