// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"strings"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

var bgpLayers = []topologypb.Layer{topologypb.Layer_LAYER_COMPOSITE_V4, topologypb.Layer_LAYER_COMPOSITE_V6}

// buildBgpNode makes an external BGP speaker. It exists while a session or EPE
// link refers to it, unless its ASN belongs to the IGP domain: those speakers
// are routers already modelled as Nodes.
func (n *Normalizer) buildBgpNode(key string) (string, *topologypb.Element, []string) {
	deps := []string{"igpasn"}
	b, ok := n.bgpParts[key]
	if !ok || len(n.bgpRefs[key]) == 0 || n.asnCount[b.ASN] > 0 {
		return key, nil, deps
	}
	return key, &topologypb.Element{Layers: bgpLayers, Kind: &topologypb.Element_BgpNode{
		BgpNode: &topologypb.BgpNode{Key: key, Asn: b.ASN, RouterId: b.ID},
	}}, deps
}

// buildPeering merges the BGP-LS EPE link and the BMP peer message that
// describe one session, keyed by its local and remote addresses. The EPE link
// carries the peer SID; the peer message carries session state. Either alone
// is kept, but only an EPE link can be used for egress steering. An iBGP
// session makes no link: internal speakers are reached over the IGP.
func (n *Normalizer) buildPeering(id string) (string, *topologypb.Element, []string) {
	ps := n.sessions[id]
	if ps == nil {
		return id, nil, nil
	}
	localIP, remoteIP, _ := strings.Cut(id, "|")
	var (
		rid              string
		localASN, remASN uint32
		remoteID         string
		sources          []topologypb.PeeringSource
	)
	switch {
	case ps.epe != nil:
		rid, localASN, remASN, remoteID = ps.epe.BGPRouterID, ps.epe.LocalNodeASN, ps.epe.RemoteNodeASN, ps.epe.BGPRemoteRouterID
	case ps.session != nil:
		rid, localASN, remASN, remoteID = ps.session.LocalBGPID, ps.session.LocalASN, ps.session.RemoteASN, ps.session.RemoteBGPID
	}
	deps := []string{"rid:" + rid, "igpasn"}
	if localASN == remASN || n.asnCount[remASN] > 0 {
		return id, nil, deps
	}
	local, ok := n.nodeByRouterID(rid)
	if !ok || !n.nodeExists(local) {
		return id, nil, deps
	}
	l := &topologypb.BgpPeeringLink{
		Key: topology.PeeringLinkKey(local, localIP, remoteIP), LocalNodeKey: local,
		RemoteBgpNodeKey: topology.BgpNodeKey(remASN, remoteID),
		LocalIp:          localIP, RemoteIp: remoteIP, LocalAsn: localASN, RemoteAsn: remASN,
	}
	if ps.epe != nil {
		sources = append(sources, topologypb.PeeringSource_PEERING_SOURCE_BGP_LS_EPE)
		if s := ps.epe.PeerNodeSID; s != nil {
			l.PeerSid = &topologypb.BgpPeeringLink_PeerNodeMplsLabel{PeerNodeMplsLabel: s.SID}
		}
	}
	if ps.session != nil {
		sources = append(sources, topologypb.PeeringSource_PEERING_SOURCE_PEER_SESSION)
	}
	l.Sources = sources
	return l.Key, &topologypb.Element{Layers: bgpLayers, Kind: &topologypb.Element_BgpPeeringLink{BgpPeeringLink: l}}, deps
}
