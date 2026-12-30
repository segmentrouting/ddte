// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package sldecode

import (
	"errors"
	"fmt"
	"math"

	"github.com/segmentrouting/ddte/internal/topology/normalize"
	sl "github.com/segmentrouting/ddte/third_party/cisco-service-layer/gen/go"
)

// Topics label what is left out in Counts, as GoBMP's topics do for its
// decoder.
const (
	topicNode   = "sl_node"
	topicLink   = "sl_link"
	topicPrefix = "sl_prefix"
	topicSID    = "sl_srv6_sid"
	topicOther  = "sl"
)

// Reasons the decoder leaves an entry out, besides normalize's.
const (
	// ReasonUnsupportedProtocol: an entry of a protocol the decoder does not
	// read (OSPF, RSVP-TE, SR policy).
	ReasonUnsupportedProtocol = "unsupported_protocol"
	// ReasonUnhandledData: an entry that is not a node, link, prefix or SRv6
	// SID.
	ReasonUnhandledData = "unhandled_data"
)

// decoded is one entry turned into a mutation, or the reason it is left out.
type decoded struct {
	topic string
	mut   normalize.Mutation
	// skip is set, with topic, when the entry is left out by design.
	skip string
	err  error
}

// entry turns one entry of a message into a mutation. domain is the domain
// ID of the router's source: the entry's instance ID, or the setting that
// overrides it.
func entry(e *sl.SLBgplsTopoEntry, override *uint32) decoded {
	var del bool
	switch e.GetOperation() {
	case sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_UPDATE:
	case sl.SLBgplsTopoOperation_SL_BGPLS_TOPO_OPERATION_DELETE:
		del = true
	default:
		return decoded{topic: topicOther, err: fmt.Errorf("entry has operation %v", e.GetOperation())}
	}
	d := e.GetData()
	var domain uint32
	switch {
	case override != nil:
		domain = *override
	case d.GetInstanceId().GetIdentifier() > math.MaxUint32:
		return decoded{topic: topicOther, err: fmt.Errorf("instance ID %d does not fit a domain ID", d.GetInstanceId().GetIdentifier())}
	default:
		domain = uint32(d.GetInstanceId().GetIdentifier())
	}
	proto := int(d.GetProtocol())
	var topic string
	switch d.GetData().(type) {
	case *sl.SLBgplsTopoData_Node:
		topic = topicNode
	case *sl.SLBgplsTopoData_Link:
		topic = topicLink
	case *sl.SLBgplsTopoData_Prefix:
		topic = topicPrefix
	case *sl.SLBgplsTopoData_Srv6Sid:
		topic = topicSID
	default:
		return decoded{topic: topicOther, skip: ReasonUnhandledData}
	}
	switch proto {
	case normalize.ProtoISISL1, normalize.ProtoISISL2:
	case normalize.ProtoBGP:
		if topic == topicLink {
			break
		}
		return decoded{topic: topic, skip: normalize.ReasonBGPNode}
	case 4, 5: // direct and static routes are not IGP adjacencies
		return decoded{topic: topic, skip: normalize.ReasonNotIGP}
	default:
		return decoded{topic: topic, skip: ReasonUnsupportedProtocol}
	}
	var (
		rec normalize.Record
		err error
	)
	switch x := d.GetData().(type) {
	case *sl.SLBgplsTopoData_Node:
		rec, err = node(x.Node, domain, proto)
	case *sl.SLBgplsTopoData_Link:
		if proto == normalize.ProtoBGP {
			rec, err = epe(x.Link)
		} else {
			rec, err = link(x.Link, domain, proto)
		}
	case *sl.SLBgplsTopoData_Prefix:
		rec, err = prefix(x.Prefix, domain, proto)
	case *sl.SLBgplsTopoData_Srv6Sid:
		rec, err = srv6SID(x.Srv6Sid, domain, proto)
	}
	if err != nil {
		return decoded{topic: topic, err: err}
	}
	return decoded{topic: topic, mut: normalize.Mutation{Record: rec, Delete: del}}
}

func node(d *sl.SLBgplsTopoNodeData, domain uint32, proto int) (*normalize.Node, error) {
	id, err := isisID(d.GetNode())
	if err != nil {
		return nil, fmt.Errorf("node: %w", err)
	}
	a := d.GetNodeAttr()
	n := &normalize.Node{
		DomainID: domain, IGPRouterID: id, Protocol: proto, ASN: d.GetNode().GetAsn(),
		Name:         a.GetNodeName().GetName(),
		MTIDs:        mtIDs(a.GetMtId()),
		SRAlgorithms: bytesToUint32s(a.GetSrAlgorithm().GetAlgorithms()),
		SRv6Capable:  a.GetSrv6CapFlags() != nil,
	}
	if r := a.GetLocalIpv4(); len(r) > 0 {
		if n.RouterID, err = addr(r[0].GetRouterId()); err != nil {
			return nil, fmt.Errorf("node router ID: %w", err)
		}
	}
	if r := a.GetIsisAreaId(); len(r) > 0 {
		n.AreaID = areaID(r[0].GetAreaId())
	}
	for _, m := range a.GetNodeMsd() {
		if m.GetType() == msdBaseSIDDepth {
			v := m.GetValue() // the last one wins, as in the GoBMP decoder
			n.MaxSIDDepth = &v
		}
	}
	for _, f := range a.GetFad() {
		n.FlexAlgos = append(n.FlexAlgos, normalize.FlexAlgo{
			Algorithm: firstByte(f.GetAlgorithm()), MetricType: firstByte(f.GetMetricType()),
			CalculationType: firstByte(f.GetCalcType()), Priority: firstByte(f.GetPriority()),
			IncludeAny: f.GetIncAnyAff(), IncludeAll: f.GetIncAllAff(), ExcludeAny: f.GetExcAnyAff(),
		})
	}
	return n, nil
}

func link(d *sl.SLBgplsTopoLinkData, domain uint32, proto int) (*normalize.Link, error) {
	k := d.GetLink()
	from, err := isisID(k.GetLocalNodeDescr())
	if err != nil {
		return nil, fmt.Errorf("link local node: %w", err)
	}
	to, err := isisID(k.GetRemoteNodeDescr())
	if err != nil {
		return nil, fmt.Errorf("link remote node: %w", err)
	}
	ld, a := k.GetLinkDescr(), d.GetLinkAttr()
	l := &normalize.Link{
		DomainID: domain, Protocol: proto, IGPRouterID: from, RemoteIGPRouterID: to,
		MTIDs: mtID(ld.GetMtId()),
	}
	// One address family per entry: IPv4 for MT 0, IPv6 for MT 2.
	local, remote := ld.GetLocalIpv4(), ld.GetRemoteIpv4()
	if len(local) == 0 && len(remote) == 0 {
		local, remote = ld.GetLocalIpv6(), ld.GetRemoteIpv6()
	}
	if l.LocalIP, err = addr(local); err != nil {
		return nil, fmt.Errorf("link local address: %w", err)
	}
	if l.RemoteIP, err = addr(remote); err != nil {
		return nil, fmt.Errorf("link remote address: %w", err)
	}
	// The interface IDs are in the attributes, so a delete has none (it falls
	// back to a descriptor that carries them, if any does).
	if ids := a.GetLinkLocRemId(); ids != nil {
		lo, re := ids.GetLocalId(), ids.GetRemoteId()
		l.LocalLinkID, l.RemoteLinkID = &lo, &re
	} else if ld.GetLocalId() != 0 || ld.GetRemoteId() != 0 {
		lo, re := ld.GetLocalId(), ld.GetRemoteId()
		l.LocalLinkID, l.RemoteLinkID = &lo, &re
	}
	if m := a.GetIgpMetric(); m != nil {
		if l.IGPMetric, err = bigEndian(m.GetMetric()); err != nil {
			return nil, fmt.Errorf("link IGP metric: %w", err)
		}
	}
	if b := a.GetMaxBandwidth(); b != nil {
		bps, err := bandwidth(b.GetBandwidth())
		if err != nil {
			return nil, fmt.Errorf("link bandwidth: %w", err)
		}
		l.MaxBandwidthBps = &bps
	}
	if x := a.GetUniLinkDelay(); x != nil {
		v := x.GetDelay()
		l.Delay = &v
		l.DelayAnomalous = len(x.GetFlags()) > 0 && x.GetFlags()[0]&delayFlagA != 0
	}
	if x := a.GetMinMaxUniLinkDelay(); x != nil {
		lo, hi := x.GetMin(), x.GetMax()
		l.DelayMin, l.DelayMax = &lo, &hi
	}
	if x := a.GetUniDelayVar(); x != nil {
		v := x.GetVariation()
		l.DelayVariation = &v
	}
	for _, s := range a.GetAdjSid() {
		l.AdjacencySIDs = append(l.AdjacencySIDs, s.GetLabelIndex())
	}
	for _, s := range a.GetSrv6EndXSid() {
		sid, err := addr(s.GetSid())
		if err != nil || len(s.GetSid()) != 16 {
			return nil, errors.New("link End.X SID is not 16 bytes")
		}
		l.EndXSIDs = append(l.EndXSIDs, normalize.EndXSID{
			Behavior: s.GetEndPointBehavior(), Algorithm: s.GetAlgorithm(), Weight: s.GetWeight(), SID: sid,
			Backup: s.GetFlags()&endXFlagB != 0, Structure: structure(s.GetSidStruct()),
		})
	}
	for _, x := range a.GetAsla() {
		l.ASLA = append(l.ASLA, asla(x))
	}
	return l, nil
}

// epe reads a BGP peering (EPE) link: a link of protocol BGP, whose end points
// are BGP speakers and whose attribute is the peer node SID.
func epe(d *sl.SLBgplsTopoLinkData) (*normalize.EPELink, error) {
	k := d.GetLink()
	ld := k.GetLinkDescr()
	e := &normalize.EPELink{LocalASN: k.GetLocalNodeDescr().GetAsn(), RemoteASN: k.GetRemoteNodeDescr().GetAsn()}
	var err error
	local, remote := ld.GetLocalIpv4(), ld.GetRemoteIpv4()
	if len(local) == 0 && len(remote) == 0 {
		local, remote = ld.GetLocalIpv6(), ld.GetRemoteIpv6()
	}
	if e.LocalIP, err = addr(local); err != nil {
		return nil, fmt.Errorf("EPE local address: %w", err)
	}
	if e.RemoteIP, err = addr(remote); err != nil {
		return nil, fmt.Errorf("EPE remote address: %w", err)
	}
	if e.BGPRouterID, err = addr(k.GetLocalNodeDescr().GetBgpNodeId().GetRouterId()); err != nil {
		return nil, fmt.Errorf("EPE local BGP router ID: %w", err)
	}
	if e.BGPRemoteRouterID, err = addr(k.GetRemoteNodeDescr().GetBgpNodeId().GetRouterId()); err != nil {
		return nil, fmt.Errorf("EPE remote BGP router ID: %w", err)
	}
	if s := d.GetLinkAttr().GetBgpPeerNodeSid(); len(s) > 0 {
		b := s[0].GetSid()
		v, err := bigEndian(b)
		if err != nil {
			return nil, fmt.Errorf("EPE peer node SID: %w", err)
		}
		if len(b) == 3 {
			v &= 0xFFFFF // a three-octet SID is a label in its 20 rightmost bits (RFC 9086, section 3.1)
		}
		e.PeerNodeSID = &v
	}
	return e, nil
}

func prefix(d *sl.SLBgplsTopoPrefixData, domain uint32, proto int) (*normalize.Prefix, error) {
	id, err := isisID(d.GetPrefix().GetNodeDescr())
	if err != nil {
		return nil, fmt.Errorf("prefix node: %w", err)
	}
	pd := d.GetPrefix().GetPrefixDescr()
	p, err := addr(pd.GetPrefix())
	if err != nil || len(pd.GetPrefix()) == 0 {
		return nil, fmt.Errorf("prefix: %v bytes", len(pd.GetPrefix()))
	}
	a := d.GetPrefixAttr()
	r := &normalize.Prefix{
		DomainID: domain, IGPRouterID: id, Protocol: proto, Prefix: p, Length: pd.GetPrefixLength(),
	}
	if m := a.GetMetric(); m != nil {
		v := m.GetMetric()
		r.Metric = &v
	}
	if l := a.GetSrv6Loc(); l != nil {
		r.Locator = &normalize.Locator{Metric: l.GetMetric()}
	}
	if f := a.GetAttrFlags().GetFlags(); len(f) > 0 {
		r.ReAdvertised = f[0]&prefixFlagR != 0
	}
	for _, s := range a.GetSid() {
		r.SIDs = append(r.SIDs, normalize.PrefixSID{Algorithm: s.GetAlgorithm(), Index: s.GetLabelIndex()})
	}
	if s := a.GetSrcRouterId(); s != nil {
		raw := s.GetIpv4Addr()
		if len(raw) == 0 {
			raw = s.GetIpv6Addr()
		}
		if r.SourceRouterID, err = addr(raw); err != nil {
			return nil, fmt.Errorf("prefix source router ID: %w", err)
		}
	}
	return r, nil
}

func srv6SID(d *sl.SLBgplsTopoSrv6SidData, domain uint32, proto int) (*normalize.SID, error) {
	id, err := isisID(d.GetSrv6Sid().GetNodeDescr())
	if err != nil {
		return nil, fmt.Errorf("SID node: %w", err)
	}
	sd := d.GetSrv6Sid().GetSrv6SidDescr()
	if len(sd.GetSrv6Sid()) != 16 {
		return nil, fmt.Errorf("SID has %d bytes, want 16", len(sd.GetSrv6Sid()))
	}
	sid, _ := addr(sd.GetSrv6Sid())
	a := d.GetSrv6SidAttr()
	return &normalize.SID{
		DomainID: domain, IGPRouterID: id, Protocol: proto, SID: sid, MTIDs: mtID(sd.GetMtId()),
		Algorithm: a.GetEndPointBehavior().GetAlgorithm(), Behavior: a.GetEndPointBehavior().GetEndPointBehavior(),
		Structure: structure(a.GetSidStruct()),
	}, nil
}
