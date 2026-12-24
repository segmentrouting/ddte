// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"strconv"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

func msg(topic, json string) topology.Message {
	return topology.Message{Topic: topic, Payload: []byte(json)}
}

func node(id string, proto int, extra string) topology.Message {
	return msg("ls_node", `{"action":"add","domain_id":0,"igp_router_id":"`+id+`","protocol_id":`+itoa(proto)+
		`,"mt_id_tlv":[{"mt_id":0},{"mt_id":2}]`+extra+`}`)
}

func itoa(i int) string { return strconv.Itoa(i) }

func link(from, to string, id int, extra string) topology.Message {
	return msg("ls_link", `{"action":"add","domain_id":0,"protocol_id":2,"igp_router_id":"`+from+`","remote_igp_router_id":"`+to+
		`","local_link_id":`+itoa(id)+`,"remote_link_id":1,"igp_metric":10`+extra+`}`)
}

func ops(ch []topology.Change) string {
	var s []string
	for _, c := range ch {
		var k string
		switch c.Element.GetKind().(type) {
		case *topologypb.Element_Node:
			k = "node"
		case *topologypb.Element_Link:
			k = "link"
		case *topologypb.Element_BgpNode:
			k = "bgpnode"
		case *topologypb.Element_BgpPeeringLink:
			k = "peering"
		case *topologypb.Element_Prefix:
			k = "prefix"
		default:
			k = "advert"
		}
		s = append(s, strings.TrimPrefix(c.Op.String(), "CHANGE_OP_")[:3]+":"+k)
	}
	return strings.Join(s, " ")
}

func apply1(t *testing.T, n *Normalizer, m topology.Message) []topology.Change {
	t.Helper()
	ch, err := n.Apply(m)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func findLink(n *Normalizer) *topologypb.Link {
	for _, e := range n.Elements() {
		if l := e.GetLink(); l != nil {
			return l
		}
	}
	return nil
}

func findNode(n *Normalizer, id string) *topologypb.Node {
	for _, e := range n.Elements() {
		if nd := e.GetNode(); nd != nil && nd.IgpRouterId == id {
			return nd
		}
	}
	return nil
}

func TestLevelsMergeIntoOneNode(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 1, `,"name":"r1","area_id":"49.0001"`))
	ch := apply1(t, n, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":65000,"area_id":"49.0002","name":"r1"`))
	if ops(ch) != "UPS:node" {
		t.Fatalf("changes = %q", ops(ch))
	}
	nd := findNode(n, "0000.0000.0001")
	if len(n.Elements()) != 1 || nd.Key != "0_0000.0000.0001" {
		t.Fatalf("elements = %d, node = %v", len(n.Elements()), nd)
	}
	if len(nd.Protocols) != 2 || len(nd.AreaIds) != 2 || nd.Asn != 65000 || len(nd.RouterIds) != 1 {
		t.Fatalf("merged node = %v", nd)
	}
	// Withdrawing Level 1 removes the level, not the router.
	apply1(t, n, msg("ls_node", `{"action":"del","domain_id":0,"igp_router_id":"0000.0000.0001","protocol_id":1}`))
	nd = findNode(n, "0000.0000.0001")
	if nd == nil || len(nd.Protocols) != 1 || nd.Protocols[0] != topologypb.Protocol_PROTOCOL_ISIS_L2 {
		t.Fatalf("node after L1 withdrawal = %v", nd)
	}
	ch = apply1(t, n, msg("ls_node", `{"action":"del","domain_id":0,"igp_router_id":"0000.0000.0001","protocol_id":2}`))
	if ops(ch) != "DEL:node" || len(n.Elements()) != 0 {
		t.Fatalf("changes = %q, elements = %d", ops(ch), len(n.Elements()))
	}
}

func TestLevel2WinsOnConflictAndNameIsKept(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, `,"name":"two"`))
	apply1(t, n, node("0000.0000.0001", 1, `,"name":"one"`))
	if got := findNode(n, "0000.0000.0001").Name; got != "two" {
		t.Fatalf("name = %q, want the Level 2 value", got)
	}
}

func TestLinkWaitsForBothNodes(t *testing.T) {
	n := New(nil)
	if ch := apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, "")); len(ch) != 0 {
		t.Fatalf("link with no nodes produced %q", ops(ch))
	}
	apply1(t, n, node("0000.0000.0001", 2, ""))
	if findLink(n) != nil {
		t.Fatal("link appeared with one node missing")
	}
	ch := apply1(t, n, node("0000.0000.0002", 2, ""))
	if ops(ch) != "UPS:node UPS:link" {
		t.Fatalf("changes = %q", ops(ch))
	}
	if findLink(n) == nil {
		t.Fatal("link did not appear when its second node arrived")
	}
	// Removing a node removes its links.
	ch = apply1(t, n, msg("ls_node", `{"action":"del","domain_id":0,"igp_router_id":"0000.0000.0002","protocol_id":2}`))
	if findLink(n) != nil || ops(ch) != "DEL:node DEL:link" {
		t.Fatalf("after node delete: link = %v, changes = %q", findLink(n), ops(ch))
	}
}

func TestMissingMeasurementsStayUnset(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, ""))
	apply1(t, n, node("0000.0000.0002", 2, ""))
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, ""))
	l := findLink(n)
	if l.DelayUs != nil || l.DelayMinUs != nil || l.DelayVariationUs != nil || l.MaxBandwidthBps != nil || l.TeMetric != nil {
		t.Fatalf("absent measurements were set: %v", l)
	}
	// A real zero is kept as zero, not dropped.
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, `,"unidir_link_delay":0,"max_link_bw_kbps":1000000,"unidir_link_delay_min_max":[3,9]`))
	l = findLink(n)
	if l.DelayUs == nil || *l.DelayUs != 0 {
		t.Fatalf("delay = %v, want present and 0", l.DelayUs)
	}
	if *l.MaxBandwidthBps != 1_000_000_000 {
		t.Fatalf("bandwidth = %d bps, want 1e9 from 1e6 kbps", *l.MaxBandwidthBps)
	}
	if *l.DelayMinUs != 3 || *l.DelayMaxUs != 9 {
		t.Fatalf("min/max = %d/%d", *l.DelayMinUs, *l.DelayMaxUs)
	}
}

func TestFlexAlgoAffinityComesFromTheApplicationAttributes(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, ""))
	apply1(t, n, node("0000.0000.0002", 2, ""))
	// Bit mask 0x10 (Flex-Algo), admin group 6, TE metric 7, min/max delay 1/2.
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, `,"app_spec_link_attr":[{"std_app_id_bit_mask":"EAAAAA==","ud_app_id_bit_mask":"AAAAAA==","sub_tlvs":[`+
		`{"sub_tlv_type":1088,"sub_tlv_value":"AAAABg=="},{"sub_tlv_type":1092,"sub_tlv_value":"AAAABw=="},{"sub_tlv_type":1115,"sub_tlv_value":"AAAAAQAAAAI="},{"sub_tlv_type":1173,"sub_tlv_value":"AAAABg=="}]}]`))
	l := findLink(n)
	if len(l.ApplicationAttributes) != 1 {
		t.Fatalf("attributes = %v", l.ApplicationAttributes)
	}
	a := l.ApplicationAttributes[0]
	if len(a.Applications) != 1 || a.Applications[0] != topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO {
		t.Fatalf("applications = %v", a.Applications)
	}
	if *a.AdminGroup != 6 || *a.TeMetric != 7 || *a.DelayMinUs != 1 || *a.DelayMaxUs != 2 || len(a.ExtendedAdminGroup) != 1 || a.ExtendedAdminGroup[0] != 6 {
		t.Fatalf("attributes = %v", a)
	}
	if a.UserDefinedApplications != nil {
		t.Fatal("an all-zero user-defined mask should be unset")
	}
}

// The top octet of an RFC 8570 delay value holds the anomalous flag, which is
// not part of the delay.
func TestDelayFlagBitsAreNotPartOfTheDelay(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, ""))
	apply1(t, n, node("0000.0000.0002", 2, ""))
	// Min 0x01000005 (anomalous flag set, delay 5), max 9.
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, `,"app_spec_link_attr":[{"std_app_id_bit_mask":"EAAAAA==","sub_tlvs":[{"sub_tlv_type":1115,"sub_tlv_value":"AQAABQAAAAk="}]}]`))
	a := findLink(n).ApplicationAttributes[0]
	if *a.DelayMinUs != 5 || *a.DelayMaxUs != 9 {
		t.Fatalf("min/max = %d/%d, want 5/9", *a.DelayMinUs, *a.DelayMaxUs)
	}
}

func TestUNSidsAttachToTheNodeAndUASidsToTheLink(t *testing.T) {
	n := New(nil)
	// The SID arrives before the node.
	apply1(t, n, msg("ls_srv6_sid", `{"action":"add","domain_id":0,"igp_router_id":"0000.0000.0001","srv6_sid":"fc00:0:1::","srv6_endpoint_behavior":{"algo":0,"endpoint_behavior":48},"srv6_sid_structure":{"locator_block_length":32,"locator_node_length":16}}`))
	if len(n.Elements()) != 0 {
		t.Fatal("a SID alone must not create a node")
	}
	apply1(t, n, node("0000.0000.0001", 2, ""))
	nd := findNode(n, "0000.0000.0001")
	if len(nd.NodeSids) != 1 || nd.NodeSids[0].Sid != "fc00:0:1::" || nd.NodeSids[0].Structure.LocatorNodeLength != 16 {
		t.Fatalf("node SIDs = %v", nd.NodeSids)
	}
	apply1(t, n, node("0000.0000.0002", 2, ""))
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, `,"srv6_endx_sid":[`+
		`{"endpoint_behavior":57,"algorithm":128,"flags":{"b_flag":true},"sid":"fc00:1:1:e008::","sub_tlvs":[{"type":1252,"locator_block_length":32,"locator_node_length":16,"function_length":16,"argument_length":64}]},`+
		`{"endpoint_behavior":57,"algorithm":128,"flags":{"b_flag":false},"sid":"fc00:1:1:e009::"}]`))
	l := findLink(n)
	if len(l.EndxSids) != 2 {
		t.Fatalf("End.X SIDs = %v", l.EndxSids)
	}
	var protected *topologypb.Srv6Sid
	for _, s := range l.EndxSids {
		if s.Backup {
			protected = s
		}
	}
	if protected == nil || protected.Sid != "fc00:1:1:e008::" || protected.Structure.FunctionLength != 16 {
		t.Fatalf("protected uA = %v", protected)
	}
}

// sidMsg is an ls_srv6_sid message for a uN SID of the router at one IS-IS level.
func sidMsg(action string, proto int, id, sid string, algo, nodeLen int) topology.Message {
	return msg("ls_srv6_sid", `{"action":"`+action+`","domain_id":0,"igp_router_id":"`+id+`","protocol_id":`+itoa(proto)+
		`,"srv6_sid":"`+sid+`","srv6_endpoint_behavior":{"algo":`+itoa(algo)+`,"endpoint_behavior":48},`+
		`"srv6_sid_structure":{"locator_block_length":32,"locator_node_length":`+itoa(nodeLen)+`}}`)
}

func TestSIDAdvertisedAtBothLevelsIsWithdrawnPerLevel(t *testing.T) {
	const id, sid = "0000.0000.0015", "fc00:0:15::"
	n := New(nil)
	apply1(t, n, node(id, 1, ""))
	apply1(t, n, node(id, 2, ""))
	apply1(t, n, sidMsg("add", 1, id, sid, 0, 16))
	apply1(t, n, sidMsg("add", 2, id, sid, 0, 16))
	if got := findNode(n, id).NodeSids; len(got) != 1 || got[0].Sid != sid {
		t.Fatalf("both levels advertise it: node SIDs = %v, want just %s", got, sid)
	}
	cases := []struct {
		name     string
		withdraw int
		keep     int
	}{
		{"Level 1 withdraws, Level 2 still advertises", 1, 2},
		{"Level 2 withdraws, Level 1 still advertises", 2, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := New(nil)
			apply1(t, n, node(id, 1, ""))
			apply1(t, n, node(id, 2, ""))
			apply1(t, n, sidMsg("add", 1, id, sid, 0, 16))
			apply1(t, n, sidMsg("add", 2, id, sid, 0, 16))
			apply1(t, n, sidMsg("del", c.withdraw, id, sid, 0, 16))
			if got := findNode(n, id).NodeSids; len(got) != 1 || got[0].Sid != sid {
				t.Fatalf("node SIDs = %v, want %s to remain", got, sid)
			}
			apply1(t, n, sidMsg("del", c.keep, id, sid, 0, 16))
			if got := findNode(n, id).NodeSids; len(got) != 0 {
				t.Fatalf("both levels withdrew it: node SIDs = %v, want none", got)
			}
		})
	}
}

func TestSIDAtOneLevelOnly(t *testing.T) {
	const id, sid = "0000.0000.0017", "fc00:0:17::"
	n := New(nil)
	apply1(t, n, node(id, 2, ""))
	apply1(t, n, sidMsg("add", 2, id, sid, 0, 16))
	if got := findNode(n, id).NodeSids; len(got) != 1 {
		t.Fatalf("node SIDs = %v", got)
	}
	apply1(t, n, sidMsg("del", 2, id, sid, 0, 16))
	if got := findNode(n, id).NodeSids; len(got) != 0 {
		t.Fatalf("withdrawn: node SIDs = %v, want none", got)
	}
}

func TestLevel2WinsWhenTheLevelsDisagreeOnASID(t *testing.T) {
	const id, sid = "0000.0000.0015", "fc00:0:15::"
	for _, order := range [][]int{{1, 2}, {2, 1}} {
		n := New(nil)
		apply1(t, n, node(id, 1, ""))
		apply1(t, n, node(id, 2, ""))
		for _, p := range order {
			// Level 1 says node length 16, Level 2 says 24.
			apply1(t, n, sidMsg("add", p, id, sid, 0, 8*p+8))
		}
		got := findNode(n, id).NodeSids
		if len(got) != 1 || got[0].Structure.LocatorNodeLength != 24 {
			t.Fatalf("order %v: node SIDs = %v, want the Level 2 structure (node length 24)", order, got)
		}
	}
}

func TestPeeringAndBgpNodes(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":100`))
	eBGP := `{"action":"add","local_asn":100,"remote_asn":200,"local_ip":"10.1.1.1","remote_ip":"10.1.1.2","local_bgp_id":"10.0.0.1","remote_bgp_id":"10.2.2.2"}`
	ch := apply1(t, n, msg("peer", eBGP))
	if ops(ch) != "UPS:bgpnode UPS:peering" {
		t.Fatalf("session changes = %q", ops(ch))
	}
	el := n.Elements()
	pl := el[len(el)-1].GetBgpPeeringLink()
	if pl.LocalNodeKey != "0_0000.0000.0001" || pl.RemoteBgpNodeKey != "200_10.2.2.2" || pl.PeerSid != nil ||
		len(pl.Sources) != 1 || pl.Sources[0] != topologypb.PeeringSource_PEERING_SOURCE_PEER_SESSION {
		t.Fatalf("session-only link = %v", pl)
	}
	// The EPE link for the same addresses merges in and adds the peer SID.
	ch = apply1(t, n, msg("ls_link", `{"action":"add","domain_id":0,"protocol_id":7,"local_link_ip":"10.1.1.1","remote_link_ip":"10.1.1.2","bgp_router_id":"10.0.0.1","bgp_remote_router_id":"10.2.2.2","local_node_asn":100,"remote_node_asn":200,"peer_node_sid":{"sid":24026}}`))
	if ops(ch) != "UPS:peering" {
		t.Fatalf("EPE changes = %q", ops(ch))
	}
	el = n.Elements()
	pl = el[len(el)-1].GetBgpPeeringLink()
	if pl.GetPeerNodeMplsLabel() != 24026 || len(pl.Sources) != 2 {
		t.Fatalf("merged link = %v", pl)
	}
	// An iBGP session makes neither a node nor a link.
	n2 := New(nil)
	apply1(t, n2, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":100`))
	if ch := apply1(t, n2, msg("peer", strings.Replace(eBGP, `"remote_asn":200`, `"remote_asn":100`, 1))); len(ch) != 0 {
		t.Fatalf("iBGP session produced %q", ops(ch))
	}
	// An ASN that belongs to the IGP domain never becomes a BGP node, however
	// late the router that owns it arrives.
	n3 := New(nil)
	apply1(t, n3, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":100`))
	apply1(t, n3, msg("peer", eBGP))
	ch = apply1(t, n3, node("0000.0000.0002", 2, `,"router_id":"10.2.2.2","asn":200`))
	if !strings.Contains(ops(ch), "DEL:bgpnode") || !strings.Contains(ops(ch), "DEL:peering") {
		t.Fatalf("changes = %q, want the BGP node and link withdrawn", ops(ch))
	}
}

// A peer-down ends the BGP session record and nothing else: the IGP topology
// the session carried is untouched, and only ls_* del messages remove it.
func TestPeerDownDropsOnlyTheSession(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, `,"router_id":"10.0.0.1","asn":100`))
	apply1(t, n, msg("peer", `{"action":"add","router_ip":"192.0.2.1","local_asn":100,"remote_asn":200,"local_ip":"10.1.1.1","remote_ip":"10.1.1.2","local_bgp_id":"10.0.0.1","remote_bgp_id":"10.2.2.2"}`))
	// A down for the same peer address on another router changes nothing.
	if ch := apply1(t, n, msg("peer", `{"action":"down","router_ip":"192.0.2.9","remote_ip":"10.1.1.2","remote_asn":200,"remote_bgp_id":"10.2.2.2"}`)); len(ch) != 0 {
		t.Fatalf("down from another router produced %q", ops(ch))
	}
	ch := apply1(t, n, msg("peer", `{"action":"down","router_ip":"192.0.2.1","remote_ip":"10.1.1.2","remote_asn":200,"remote_bgp_id":"10.2.2.2"}`))
	if ops(ch) != "DEL:bgpnode DEL:peering" {
		t.Fatalf("peer-down changes = %q", ops(ch))
	}
	if findNode(n, "0000.0000.0001") == nil {
		t.Fatal("peer-down removed the node")
	}
}

func TestPrefixClassesAndReadvertisement(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, ""))
	apply1(t, n, node("0000.0000.0001", 1, ""))
	add := func(proto int, prefix string, length string, extra string) {
		apply1(t, n, msg("ls_prefix", `{"action":"add","domain_id":0,"igp_router_id":"0000.0000.0001","protocol_id":`+itoa(proto)+`,"prefix":"`+prefix+`","prefix_len":`+length+extra+`}`))
	}
	add(2, "10.0.0.1", "32", `,"prefix_attr_tlvs":{"flags":{"r_flag":false},"ls_prefix_sid":[{"algo":0,"prefix_sid":1}]}`)
	add(2, "10.1.1.0", "31", `,"prefix_metric":10`)
	add(2, "fc00:0:1::", "48", `,"srv6_locator":{"algo":0,"metric":1}`)
	add(2, "2001:db8::", "64", "")
	// The same prefix re-advertised from Level 1 is a second advertisement.
	add(1, "10.0.0.1", "32", `,"prefix_attr_tlvs":{"flags":{"r_flag":true}}`)

	classes := map[string]topologypb.PrefixClass{}
	adverts := 0
	for _, e := range n.Elements() {
		if pf := e.GetPrefix(); pf != nil {
			classes[pf.Key] = pf.PrefixClass
		}
		if a := e.GetPrefixAdvertisement(); a != nil {
			adverts++
		}
	}
	want := map[string]topologypb.PrefixClass{
		"10.0.0.1/32":   topologypb.PrefixClass_PREFIX_CLASS_LOOPBACK,
		"10.1.1.0/31":   topologypb.PrefixClass_PREFIX_CLASS_POINT_TO_POINT,
		"fc00:0:1::/48": topologypb.PrefixClass_PREFIX_CLASS_SRV6_LOCATOR,
		"2001:db8::/64": topologypb.PrefixClass_PREFIX_CLASS_OTHER,
	}
	for k, c := range want {
		if classes[k] != c {
			t.Errorf("class of %s = %v, want %v", k, classes[k], c)
		}
	}
	// A point-to-point subnet with a metric has it; a prefix without one has none.
	for _, e := range n.Elements() {
		if a := e.GetPrefixAdvertisement(); a != nil {
			switch {
			case strings.HasPrefix(a.PrefixKey, "10.1.1.0/31"):
				if a.Metric == nil || *a.Metric != 10 {
					t.Errorf("metric of 10.1.1.0/31 = %v, want 10", a.Metric)
				}
			case strings.HasPrefix(a.PrefixKey, "2001:db8::/64"):
				if a.Metric != nil {
					t.Errorf("metric of 2001:db8::/64 = %d, want unset", *a.Metric)
				}
			case strings.HasPrefix(a.PrefixKey, "fc00:0:1::/48"):
				if a.Metric == nil || *a.Metric != 1 {
					t.Errorf("metric of the locator = %v, want 1", a.Metric)
				}
			}
		}
	}
	if len(classes) != 4 || adverts != 5 {
		t.Fatalf("prefixes = %d, advertisements = %d, want 4 and 5", len(classes), adverts)
	}
}

func TestRejectsMalformedAndIgnoresUnhandled(t *testing.T) {
	n := New(nil)
	bad := []topology.Message{
		msg("ls_node", `not json`),
		msg("ls_node", `{"action":"add","domain_id":0}`),
		msg("ls_link", `{"action":"add","protocol_id":2,"igp_router_id":"a"}`),
		msg("ls_link", `{"action":"add","protocol_id":2,"igp_router_id":"a","remote_igp_router_id":"b"}`),
		msg("ls_prefix", `{"action":"add","protocol_id":2,"igp_router_id":"a"}`),
		msg("ls_srv6_sid", `{"action":"add","igp_router_id":"a"}`),
		msg("peer", `{"action":"add"}`),
	}
	for i, m := range bad {
		if _, err := n.Apply(m); err == nil {
			t.Errorf("message %d (%s): expected an error", i, m.Topic)
		}
	}
	if len(n.Elements()) != 0 {
		t.Fatal("a rejected message changed state")
	}
	for _, topic := range []string{"unicast_prefix_v4", "l3vpn_v6", "something_new"} {
		if ch, err := n.Apply(msg(topic, `{"action":"add"}`)); err != nil || len(ch) != 0 {
			t.Errorf("%s: changes %v, err %v", topic, ch, err)
		}
	}
	// BGP-LS node records of protocol BGP are not IGP routers.
	if ch := apply1(t, n, node("0000.0000.0009", 7, "")); len(ch) != 0 {
		t.Fatalf("protocol 7 node produced %q", ops(ch))
	}
}

func TestChangesCarrySourceAndTime(t *testing.T) {
	n := New(nil)
	ch := apply1(t, n, node("0000.0000.0001", 2, `,"timestamp":"2026-02-02T17:34:36.000405721Z"`))
	if len(ch) != 1 || ch[0].Source != "gobmp" || ch[0].ObservedAt.IsZero() || ch[0].ObservedAt.Year() != 2026 {
		t.Fatalf("change = %+v", ch)
	}
}

func TestApplyBatchReportsOnlyTheNetChange(t *testing.T) {
	n := New(nil)
	// A node that appears and is withdrawn inside the batch leaves no trace,
	// and a node changed twice is reported once, in its final form.
	ch, err := n.ApplyBatch([]topology.Message{
		node("0000.0000.0001", 2, `,"name":"first"`),
		node("0000.0000.0002", 2, ""),
		msg("ls_node", `{"action":"del","domain_id":0,"igp_router_id":"0000.0000.0002","protocol_id":2}`),
		node("0000.0000.0001", 2, `,"name":"final","timestamp":"2026-02-02T17:34:36Z"`),
	})
	if err != nil || ops(ch) != "UPS:node" || ch[0].Element.GetNode().Name != "final" || ch[0].ObservedAt.IsZero() {
		t.Fatalf("changes = %q, err %v", ops(ch), err)
	}
	// Applying the same batch again changes nothing.
	if ch, err = n.ApplyBatch([]topology.Message{node("0000.0000.0001", 2, `,"name":"final"`)}); err != nil || len(ch) != 0 {
		t.Fatalf("repeat = %q, %v", ops(ch), err)
	}
	// Removals come first and dependents go before what they depend on.
	apply1(t, n, node("0000.0000.0002", 2, ""))
	apply1(t, n, link("0000.0000.0001", "0000.0000.0002", 5, ""))
	ch, err = n.ApplyBatch([]topology.Message{
		msg("ls_node", `{"action":"del","domain_id":0,"igp_router_id":"0000.0000.0002","protocol_id":2}`),
		node("0000.0000.0003", 2, ""),
	})
	if err != nil || ops(ch) != "DEL:link DEL:node UPS:node" {
		t.Fatalf("changes = %q, err %v", ops(ch), err)
	}
	// A rejected message stops the batch; what came before it stays applied.
	ch, err = n.ApplyBatch([]topology.Message{node("0000.0000.0004", 2, ""), msg("ls_node", `{"action":"add"}`), node("0000.0000.0005", 2, "")})
	if err == nil || !strings.Contains(err.Error(), "message 1") || ops(ch) != "UPS:node" || findNode(n, "0000.0000.0005") != nil {
		t.Fatalf("changes = %q, err %v", ops(ch), err)
	}
}

// Replaying a feed into an empty adapter message by message passes through
// states that never existed; a batch reports only the final one.
func TestBatchOfADatasetEqualsItsFinalState(t *testing.T) {
	msgs := load(t, "srv6-labs-22")
	one := New(nil)
	feed(t, one, msgs)
	batch := New(nil)
	ch, err := batch.ApplyBatch(msgs)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch) != len(one.Elements()) {
		t.Fatalf("batch reported %d changes for %d elements", len(ch), len(one.Elements()))
	}
	for _, c := range ch {
		if c.Op != topologypb.ChangeOp_CHANGE_OP_UPSERT {
			t.Fatal("a batch from empty reported a removal")
		}
	}
	if !sameElements(one.Elements(), batch.Elements()) {
		t.Fatal("batch state differs from message-by-message state")
	}
}

func TestBeginEndNetChange(t *testing.T) {
	n := New(nil)
	apply1(t, n, node("0000.0000.0001", 2, `,"name":"before"`))
	n.Begin()
	apply1(t, n, node("0000.0000.0001", 2, `,"name":"mid"`))
	apply1(t, n, node("0000.0000.0002", 2, ""))
	apply1(t, n, node("0000.0000.0001", 2, `,"name":"before"`)) // back to where it started
	ch := n.End()
	if ops(ch) != "UPS:node" || ch[0].Element.GetNode().IgpRouterId != "0000.0000.0002" {
		t.Fatalf("net change = %q", ops(ch))
	}
}
