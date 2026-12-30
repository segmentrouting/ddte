// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package normalize

import (
	"sort"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/topology"
)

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

	mt := mtOf(r.MTIDs)
	l := &topologypb.Link{
		Key: key, LocalNodeKey: local, RemoteNodeKey: remote, DomainId: r.DomainID, MtId: mt,
		Protocol:     protocolOf(r.Protocol),
		LocalLinkId:  r.LocalLinkID,
		RemoteLinkId: r.RemoteLinkID,
		LocalIp:      r.LocalIP, RemoteIp: r.RemoteIP,
		IgpMetric:        r.IGPMetric,
		DelayUs:          r.Delay,
		DelayVariationUs: r.DelayVariation,
		DelayMinUs:       r.DelayMin,
		DelayMaxUs:       r.DelayMax,
	}
	l.MaxBandwidthBps = r.MaxBandwidthBps
	l.AdjacencySids = append(l.AdjacencySids, r.AdjacencySIDs...)
	for _, e := range r.EndXSIDs {
		l.EndxSids = append(l.EndxSids, &topologypb.Srv6Sid{
			Sid: e.SID, EndpointBehavior: e.Behavior, Algorithm: e.Algorithm, Weight: e.Weight, Backup: e.Backup,
			Structure: structure(e.Structure),
		})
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
		l.ApplicationAttributes = append(l.ApplicationAttributes, applicationAttributes(a))
	}
	layers := igpLayers([]uint32{mt})
	if len(layers) == 0 {
		layers = igpLayers([]uint32{0}) // an MT other than 0 and 2 is not modelled; treat as base
	}
	return key, &topologypb.Element{Layers: layers, Kind: &topologypb.Element_Link{Link: l}}, deps
}

func applicationAttributes(in ASLA) *topologypb.LinkApplicationAttributes {
	a := &topologypb.LinkApplicationAttributes{
		AdminGroup: in.AdminGroup, TeMetric: in.TEMetric, DelayMinUs: in.DelayMin, DelayMaxUs: in.DelayMax,
	}
	if len(in.Applications) > 0 {
		a.Applications = append(a.Applications, in.Applications...)
		sort.Slice(a.Applications, func(i, j int) bool { return a.Applications[i] < a.Applications[j] })
	}
	if len(in.UserDefined) > 0 {
		a.UserDefinedApplications = in.UserDefined
	}
	a.ExtendedAdminGroup = append(a.ExtendedAdminGroup, in.ExtAdminGroup...)
	a.Srlgs = append(a.Srlgs, in.SRLGs...)
	return a
}
