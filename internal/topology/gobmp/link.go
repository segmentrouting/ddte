// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package gobmp

import (
	"encoding/binary"
	"sort"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
	"github.com/segmentrouting/dsdn/internal/topology"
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

// buildLink turns the records for one link into a Link. A link whose end nodes
// are not both known yet does not exist; it appears when they do.
func (n *Normalizer) buildLink(key string) (string, *topologypb.Element, []string) {
	recs := n.links[key]
	if len(recs) == 0 {
		return key, nil, nil
	}
	pids := make([]int, 0, len(recs))
	for p := range recs {
		pids = append(pids, p)
	}
	sort.Ints(pids)
	r := recs[pids[len(pids)-1]] // Level 2 wins over Level 1 for the same link
	local := topology.NodeKey(r.DomainID, r.IGPRouterID)
	remote := topology.NodeKey(r.DomainID, r.RemoteIGPRouterID)
	deps := []string{"node:" + local, "node:" + remote}
	if !n.nodeExists(local) || !n.nodeExists(remote) {
		return key, nil, deps
	}

	mt := mtOf(r.MTID)
	l := &topologypb.Link{
		Key: key, LocalNodeKey: local, RemoteNodeKey: remote, DomainId: r.DomainID, MtId: mt,
		Protocol:     protocolOf(r.ProtocolID),
		LocalLinkId:  r.LocalLinkID,
		RemoteLinkId: r.RemoteLinkID,
		LocalIp:      r.LocalIP, RemoteIp: r.RemoteIP,
		IgpMetric:        r.IGPMetric,
		DelayUs:          r.Delay,
		DelayVariationUs: r.DelayVar,
	}
	if len(r.DelayMinMx) == 2 {
		lo, hi := r.DelayMinMx[0], r.DelayMinMx[1]
		l.DelayMinUs, l.DelayMaxUs = &lo, &hi
	}
	if r.MaxBWKbps != nil {
		bps := *r.MaxBWKbps * 1000 // GoBMP reports kbps
		l.MaxBandwidthBps = &bps
	}
	for _, a := range r.AdjacencySIDs {
		l.AdjacencySids = append(l.AdjacencySids, a.SID)
	}
	for _, e := range r.EndXSIDs {
		s := &topologypb.Srv6Sid{Sid: e.SID, EndpointBehavior: e.Behavior, Algorithm: e.Algorithm, Weight: e.Weight, Backup: e.Flags.B}
		for _, t := range e.SubTLVs {
			if t.Type == structureSubTLV {
				sd := t.sidStructure
				s.Structure = structure(&sd)
			}
		}
		l.EndxSids = append(l.EndxSids, s)
	}
	sort.Slice(l.EndxSids, func(i, j int) bool {
		a, b := l.EndxSids[i], l.EndxSids[j]
		if a.Algorithm != b.Algorithm {
			return a.Algorithm < b.Algorithm
		}
		if a.Sid != b.Sid {
			return a.Sid < b.Sid
		}
		return !a.Backup && b.Backup
	})
	for _, a := range r.ASLA {
		l.ApplicationAttributes = append(l.ApplicationAttributes, applicationAttributes(a.StdBitMask, a.UDBitMask, a.SubTLVs))
	}
	layers := igpLayers([]uint32{mt})
	if len(layers) == 0 {
		layers = igpLayers([]uint32{0}) // an MT other than 0 and 2 is not modelled; treat as base
	}
	return key, &topologypb.Element{Layers: layers, Kind: &topologypb.Element_Link{Link: l}}, deps
}

func applicationAttributes(std, ud []byte, subs []subTLV) *topologypb.LinkApplicationAttributes {
	a := &topologypb.LinkApplicationAttributes{}
	if len(std) > 0 {
		for bit, app := range map[byte]topologypb.LinkApplication{
			appRSVPTE:   topologypb.LinkApplication_LINK_APPLICATION_RSVP_TE,
			appSRPolicy: topologypb.LinkApplication_LINK_APPLICATION_SR_POLICY,
			appLFA:      topologypb.LinkApplication_LINK_APPLICATION_LOOP_FREE_ALTERNATE,
			appFlexAlgo: topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO,
		} {
			if std[0]&bit != 0 {
				a.Applications = append(a.Applications, app)
			}
		}
		sort.Slice(a.Applications, func(i, j int) bool { return a.Applications[i] < a.Applications[j] })
	}
	if nonZero(ud) {
		a.UserDefinedApplications = ud
	}
	for _, s := range subs {
		v := s.Value
		switch {
		case s.Type == subAdminGroup && len(v) >= 4:
			x := binary.BigEndian.Uint32(v)
			a.AdminGroup = &x
		case s.Type == subTEMetric && len(v) >= 4:
			x := binary.BigEndian.Uint32(v)
			a.TeMetric = &x
		case s.Type == subDelayMinMax && len(v) >= 8:
			lo, hi := binary.BigEndian.Uint32(v)&delayMask, binary.BigEndian.Uint32(v[4:])&delayMask
			a.DelayMinUs, a.DelayMaxUs = &lo, &hi
		case s.Type == subExtAdminGroup:
			for i := 0; i+4 <= len(v); i += 4 {
				a.ExtendedAdminGroup = append(a.ExtendedAdminGroup, binary.BigEndian.Uint32(v[i:]))
			}
		case s.Type == subSRLG:
			for i := 0; i+4 <= len(v); i += 4 {
				a.Srlgs = append(a.Srlgs, binary.BigEndian.Uint32(v[i:]))
			}
		}
	}
	return a
}

func nonZero(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return true
		}
	}
	return false
}
