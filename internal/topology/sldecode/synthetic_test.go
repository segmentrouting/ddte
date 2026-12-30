// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/slapi"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// The tests in this file use entries built here, or cloned from a capture and
// changed, and say so in their names: no capture has them.

func msg(es ...*sl.SLBgplsTopoEntry) *slapiMsg {
	return &sl.SLBgplsTopoNotifMsg{Event: &sl.SLBgplsTopoNotifMsg_Data{Data: &sl.SLBgplsTopoNotif{Entries: es}}}
}

func nodeEntry(op sl.SLBgplsTopoOperation, p sl.SLBgplsTopoProtocol, domain uint64, sysID []byte, mts ...uint32) *sl.SLBgplsTopoEntry {
	var m []*sl.SLBgplsTopoMtId
	for _, x := range mts {
		m = append(m, &sl.SLBgplsTopoMtId{MtId: x})
	}
	return &sl.SLBgplsTopoEntry{Operation: op, Data: &sl.SLBgplsTopoData{
		InstanceId: &sl.SLBgplsTopoInstanceId{Identifier: domain},
		Protocol:   p,
		Data: &sl.SLBgplsTopoData_Node{Node: &sl.SLBgplsTopoNodeData{
			Node:     &sl.SLBgplsTopoNode{NodeId: &sl.SLBgplsTopoNode_IsisNodeId{IsisNodeId: &sl.SLBgplsTopoIsisNodeId{SystemId: sysID}}},
			NodeAttr: &sl.SLBgplsTopoNodeAttr{MtId: m},
		}},
	}}
}

var (
	upd = sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE
	del = sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_DELETE
	l1  = sl.SLBgplsTopoProtocol_SL_BGPLS_TOPO_PROTOCOL_ISIS_L1
	l2  = sl.SLBgplsTopoProtocol_SL_BGPLS_TOPO_PROTOCOL_ISIS_L2
	id1 = []byte{0, 0, 0, 0, 0, 1}
)

func synthetic(t *testing.T, routers ...RouterConfig) (*Decoder, time.Time) {
	t.Helper()
	at := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	d, err := New(Config{Routers: routers, Now: func() time.Time { return at }})
	if err != nil {
		t.Fatal(err)
	}
	return d, at
}

func nodes(d *Decoder) []*topologypb.Node {
	var out []*topologypb.Node
	for _, e := range d.Elements() {
		if n := e.GetNode(); n != nil {
			out = append(out, n)
		}
	}
	return out
}

func TestNodeMT16386DecodesAsMT2(t *testing.T) {
	d, at := synthetic(t, RouterConfig{Name: "r"})
	if _, err := d.Apply("r", at, msg(nodeEntry(upd, l2, 0, id1, 0, 16386))); err != nil {
		t.Fatal(err)
	}
	ns := nodes(d)
	if len(ns) != 1 {
		t.Fatalf("%d nodes", len(ns))
	}
	got := ns[0].GetMtIds()
	if len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Errorf("MT IDs %v, want [0 2]", got)
	}
}

func TestSyntheticLevel1DeleteLeavesLevel2(t *testing.T) {
	d, at := synthetic(t, RouterConfig{Name: "r"})
	if _, err := d.Apply("r", at, msg(nodeEntry(upd, l1, 0, id1, 0), nodeEntry(upd, l2, 0, id1, 0))); err != nil {
		t.Fatal(err)
	}
	if len(nodes(d)) != 1 {
		t.Fatalf("%d nodes after two updates", len(nodes(d)))
	}
	if _, err := d.Apply("r", at, msg(nodeEntry(del, l1, 0, id1))); err != nil {
		t.Fatal(err)
	}
	if len(nodes(d)) != 1 {
		t.Errorf("the Level 1 delete removed the node, which Level 2 still reports")
	}
	if _, err := d.Apply("r", at, msg(nodeEntry(del, l2, 0, id1))); err != nil {
		t.Fatal(err)
	}
	if len(nodes(d)) != 0 {
		t.Errorf("%d nodes after both deletes", len(nodes(d)))
	}
	// A repeat is a counted no-op.
	if _, err := d.Apply("r", at, msg(nodeEntry(del, l2, 0, id1))); err != nil {
		t.Fatal(err)
	}
}

// A link of the capture, cloned as a Level 1 link, then deleted by descriptors
// only, as the router sends deletes.
func TestSyntheticLevel1LinkDeleteFoundByAddresses(t *testing.T) {
	recs := readCapture(t, "ddte-7-node-xrd/slapi/capture.jsonl")
	p := newPlayer(t, "r05")
	var l2Link *sl.SLBgplsTopoEntry
	for _, r := range recs {
		if r.Router != "r05" || r.Kind != slapi.KindData {
			continue
		}
		p.play(r)
		for _, e := range r.Msg.GetData().GetEntries() {
			if l2Link == nil && e.GetOperation() == upd && e.GetData().GetLink() != nil && e.GetData().GetProtocol() == l2 {
				l2Link = e
			}
		}
		if l2Link != nil {
			break
		}
	}
	if l2Link == nil {
		t.Fatal("no link in the capture")
	}
	before := count(p.d.Elements()).links
	one := proto.Clone(l2Link).(*sl.SLBgplsTopoEntry)
	one.Data.Protocol = l1
	if _, err := p.d.Apply("r05", p.now, msg(one)); err != nil {
		t.Fatal(err)
	}
	if got := count(p.d.Elements()).links; got != before {
		t.Fatalf("%d links after a Level 1 copy, want %d: levels merge into one link", got, before)
	}
	gone := proto.Clone(one).(*sl.SLBgplsTopoEntry)
	gone.Operation = del
	gone.Data.GetLink().LinkAttr = nil
	if _, err := p.d.Apply("r05", p.now, msg(gone)); err != nil {
		t.Fatal(err)
	}
	if got := count(p.d.Elements()).links; got != before {
		t.Errorf("%d links after the Level 1 delete, want %d: Level 2 still reports it", got, before)
	}
	gone2 := proto.Clone(gone).(*sl.SLBgplsTopoEntry)
	gone2.Data.Protocol = l2
	if _, err := p.d.Apply("r05", p.now, msg(gone2)); err != nil {
		t.Fatal(err)
	}
	if got := count(p.d.Elements()).links; got >= before {
		t.Errorf("%d links after the Level 2 delete, want fewer than %d", got, before)
	}
}

func TestEntriesLeftOutAreCountedAndTheRestApply(t *testing.T) {
	d, at := synthetic(t, RouterConfig{Name: "r"})
	bad := nodeEntry(upd, l2, 0, []byte{1, 2, 3}) // a system ID of three bytes
	ospf := nodeEntry(upd, sl.SLBgplsTopoProtocol_SL_BGPLS_TOPO_PROTOCOL_OSPFv2, 0, id1)
	direct := nodeEntry(upd, sl.SLBgplsTopoProtocol_SL_BGPLS_TOPO_PROTOCOL_DIRECT, 0, id1)
	wide := nodeEntry(upd, l2, 1<<40, id1)
	good := nodeEntry(upd, l2, 0, []byte{0, 0, 0, 0, 0, 2})
	if _, err := d.Apply("r", at, msg(bad, ospf, direct, wide, good)); err != nil {
		t.Fatal(err)
	}
	if n := len(nodes(d)); n != 1 {
		t.Errorf("%d nodes, want only the good one", n)
	}
	c := d.Counts()
	var total uint64
	for _, v := range c {
		total += v
	}
	if total != 4 {
		t.Errorf("%d entries counted as left out, want 4: %v", total, c)
	}
}

func TestADomainOverrideReplacesTheInstanceID(t *testing.T) {
	nine := uint32(9)
	d, at := synthetic(t, RouterConfig{Name: "r", Domain: &nine})
	if _, err := d.Apply("r", at, msg(nodeEntry(upd, l2, 5, id1))); err != nil {
		t.Fatal(err)
	}
	ns := nodes(d)
	if len(ns) != 1 || ns[0].GetDomainId() != 9 {
		t.Errorf("nodes %v, want one in domain 9", ns)
	}
	// Without it the instance ID is the domain.
	d2, at2 := synthetic(t, RouterConfig{Name: "r"})
	if _, err := d2.Apply("r", at2, msg(nodeEntry(upd, l2, 5, id1))); err != nil {
		t.Fatal(err)
	}
	if ns := nodes(d2); len(ns) != 1 || ns[0].GetDomainId() != 5 {
		t.Errorf("nodes %v, want one in domain 5", ns)
	}
}

// One of two routers stopping changes nothing; the topology is the other's.
func TestOneRouterLostChangesNothing(t *testing.T) {
	recs := readCapture(t, "ddte-7-node-xrd/slapi/capture.jsonl")
	p := newPlayer(t, "r05", "r06")
	ended := map[string]bool{}
	for _, r := range recs {
		if ended["r05"] && ended["r06"] {
			break
		}
		p.play(r)
		if r.Kind == slapi.KindEnd {
			ended[r.Router] = true
		}
	}
	before := views(t, p.d.Elements())
	if err := p.d.Lost("r06"); err != nil {
		t.Fatal(err)
	}
	p.now = p.now.Add(2 * time.Minute)
	p.d.Advance(p.now)
	if gone, changed, added := diff(before, views(t, p.d.Elements())); len(gone)+len(changed)+len(added) != 0 {
		t.Errorf("after r06 was lost and expired: gone %v changed %v added %v", gone, changed, added)
	}
	if c := count(p.d.Elements()); c.nodes != 7 || c.links != 40 {
		t.Errorf("%+v", c)
	}
}
