// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/binary"
	"sort"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology/normalize"
)

// ASLA sub-TLV types (BGP-LS, RFC 9294 and the attribute TLVs it carries).
const (
	subAdminGroup    = 1088
	subTEMetric      = 1092
	subSRLG          = 1096
	subDelayMinMax   = 1115
	subExtAdminGroup = 1173
)

// Standard application bits in the first octet of the ASLA bit mask.
const (
	appRSVPTE   = 0x80
	appSRPolicy = 0x40
	appLFA      = 0x20
	appFlexAlgo = 0x10
)

// structureSubTLV is the SRv6 SID structure sub-sub-TLV inside an End.X SID.
const structureSubTLV = 1252

// delayMask keeps the 24-bit delay of an RFC 8570 delay value; the top octet
// holds the anomalous flag and reserved bits.
const delayMask = 0x00FFFFFF

// msdBaseSIDDepth is the node MSD type for the base MPLS imposition / SRH
// maximum SID depth.
const msdBaseSIDDepth = 1

func (r *lsNode) record() *normalize.Node {
	n := &normalize.Node{
		DomainID: r.DomainID, IGPRouterID: r.IGPRouterID, Protocol: r.ProtocolID,
		RouterID: r.RouterID, ASN: r.ASN, Name: r.Name, AreaID: r.AreaID,
		MTIDs: []uint32(r.MTID), SRAlgorithms: r.SRAlgorithm,
		SRv6Capable: r.SRv6Capabilities != nil,
	}
	for _, m := range r.NodeMSD {
		if m.Type == msdBaseSIDDepth {
			v := m.Value // the last one wins
			n.MaxSIDDepth = &v
		}
	}
	for _, f := range r.FlexAlgo {
		n.FlexAlgos = append(n.FlexAlgos, normalize.FlexAlgo{
			Algorithm: f.Algorithm, MetricType: f.MetricType, CalculationType: f.CalculationType, Priority: f.Priority,
			IncludeAny: f.SubTLV.IncludeAny, IncludeAll: f.SubTLV.IncludeAll, ExcludeAny: f.SubTLV.ExcludeAny,
		})
	}
	return n
}

func (s *sidStructure) record() *normalize.SIDStructure {
	if s == nil {
		return nil
	}
	return &normalize.SIDStructure{
		LocatorBlockLength: s.LocatorBlockLength, LocatorNodeLength: s.LocatorNodeLength,
		FunctionLength: s.FunctionLength, ArgumentLength: s.ArgumentLength,
	}
}

func (r *lsSID) record() *normalize.SID {
	return &normalize.SID{
		DomainID: r.DomainID, IGPRouterID: r.IGPRouterID, Protocol: r.ProtocolID, SID: r.SID,
		MTIDs: []uint32(r.MTID), Algorithm: r.Behavior.Algo, Behavior: r.Behavior.Behavior,
		Structure: r.Structure.record(),
	}
}

func (r *lsLink) record() *normalize.Link {
	l := &normalize.Link{
		DomainID: r.DomainID, Protocol: r.ProtocolID, IGPRouterID: r.IGPRouterID, RemoteIGPRouterID: r.RemoteIGPRouterID,
		MTIDs:       []uint32(r.MTID),
		LocalLinkID: r.LocalLinkID, RemoteLinkID: r.RemoteLinkID, LocalIP: r.LocalIP, RemoteIP: r.RemoteIP,
		IGPMetric: r.IGPMetric, Delay: r.Delay, DelayVariation: r.DelayVar,
	}
	if len(r.DelayMinMx) == 2 {
		lo, hi := r.DelayMinMx[0], r.DelayMinMx[1]
		l.DelayMin, l.DelayMax = &lo, &hi
	}
	if r.MaxBWKbps != nil {
		bps := *r.MaxBWKbps * 1000 // GoBMP reports kbps
		l.MaxBandwidthBps = &bps
	}
	for _, a := range r.AdjacencySIDs {
		l.AdjacencySIDs = append(l.AdjacencySIDs, a.SID)
	}
	for _, e := range r.EndXSIDs {
		x := normalize.EndXSID{Behavior: e.Behavior, Algorithm: e.Algorithm, Weight: e.Weight, SID: e.SID, Backup: e.Flags.B}
		for _, t := range e.SubTLVs {
			if t.Type == structureSubTLV {
				sd := t.sidStructure
				x.Structure = sd.record()
			}
		}
		l.EndXSIDs = append(l.EndXSIDs, x)
	}
	for _, a := range r.ASLA {
		l.ASLA = append(l.ASLA, a.record())
	}
	return l
}

func (r *lsLink) epe() *normalize.EPELink {
	e := &normalize.EPELink{
		LocalIP: r.LocalIP, RemoteIP: r.RemoteIP, BGPRouterID: r.BGPRouterID, BGPRemoteRouterID: r.BGPRemoteRouterID,
		LocalASN: r.LocalNodeASN, RemoteASN: r.RemoteNodeASN,
	}
	if r.PeerNodeSID != nil {
		sid := r.PeerNodeSID.SID
		e.PeerNodeSID = &sid
	}
	return e
}

func (r *lsPrefix) record() *normalize.Prefix {
	p := &normalize.Prefix{
		DomainID: r.DomainID, IGPRouterID: r.IGPRouterID, Protocol: r.ProtocolID,
		Prefix: r.Prefix, Length: r.PrefixLen, Metric: r.PrefixMetric,
		ReAdvertised: r.Attrs.Flags.R, SourceRouterID: r.Attrs.SourceRouterID,
	}
	if r.SRv6Locator != nil {
		p.Locator = &normalize.Locator{Metric: r.SRv6Locator.Metric}
	}
	for _, s := range r.Attrs.SIDs {
		p.SIDs = append(p.SIDs, normalize.PrefixSID{Algorithm: s.Algo, Index: s.SID})
	}
	return p
}

func (r *peer) record() *normalize.Session {
	return &normalize.Session{
		LocalIP: r.LocalIP, RemoteIP: r.RemoteIP, LocalASN: r.LocalASN, RemoteASN: r.RemoteASN,
		LocalBGPID: r.LocalBGPID, RemoteBGPID: r.RemoteBGPID,
	}
}

// record reads the application bits and the sub-TLVs of one ASLA entry.
func (a asla) record() normalize.ASLA {
	out := normalize.ASLA{}
	if len(a.StdBitMask) > 0 {
		for bit, app := range map[byte]topologypb.LinkApplication{
			appRSVPTE:   topologypb.LinkApplication_LINK_APPLICATION_RSVP_TE,
			appSRPolicy: topologypb.LinkApplication_LINK_APPLICATION_SR_POLICY,
			appLFA:      topologypb.LinkApplication_LINK_APPLICATION_LOOP_FREE_ALTERNATE,
			appFlexAlgo: topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO,
		} {
			if a.StdBitMask[0]&bit != 0 {
				out.Applications = append(out.Applications, app)
			}
		}
		sort.Slice(out.Applications, func(i, j int) bool { return out.Applications[i] < out.Applications[j] })
	}
	if nonZero(a.UDBitMask) {
		out.UserDefined = a.UDBitMask
	}
	for _, s := range a.SubTLVs {
		v := s.Value
		switch {
		case s.Type == subAdminGroup && len(v) >= 4:
			x := binary.BigEndian.Uint32(v)
			out.AdminGroup = &x
		case s.Type == subTEMetric && len(v) >= 4:
			x := binary.BigEndian.Uint32(v)
			out.TEMetric = &x
		case s.Type == subDelayMinMax && len(v) >= 8:
			lo, hi := binary.BigEndian.Uint32(v)&delayMask, binary.BigEndian.Uint32(v[4:])&delayMask
			out.DelayMin, out.DelayMax = &lo, &hi
		case s.Type == subExtAdminGroup:
			for i := 0; i+4 <= len(v); i += 4 {
				out.ExtAdminGroup = append(out.ExtAdminGroup, binary.BigEndian.Uint32(v[i:]))
			}
		case s.Type == subSRLG:
			for i := 0; i+4 <= len(v); i += 4 {
				out.SRLGs = append(out.SRLGs, binary.BigEndian.Uint32(v[i:]))
			}
		}
	}
	return out
}

func nonZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return true
		}
	}
	return false
}
