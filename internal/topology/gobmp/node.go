// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"fmt"
	"sort"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// BGP-LS protocol IDs (RFC 9552) the adapter distinguishes.
const (
	protoISISL1 = 1
	protoISISL2 = 2
	protoOSPFv2 = 3
	protoOSPFv3 = 6
	protoBGP    = 7
)

// behaviorUN is the SRv6 endpoint behavior of a (micro) node SID.
const behaviorUN = 48

func protocolOf(id int) topologypb.Protocol {
	switch id {
	case protoISISL1:
		return topologypb.Protocol_PROTOCOL_ISIS_L1
	case protoISISL2:
		return topologypb.Protocol_PROTOCOL_ISIS_L2
	case protoOSPFv2:
		return topologypb.Protocol_PROTOCOL_OSPFV2
	case protoOSPFv3:
		return topologypb.Protocol_PROTOCOL_OSPFV3
	}
	return topologypb.Protocol_PROTOCOL_UNSPECIFIED
}

func protocolLabel(id int) string {
	switch id {
	case protoISISL1:
		return "isis-l1"
	case protoISISL2:
		return "isis-l2"
	case protoOSPFv2:
		return "ospfv2"
	case protoOSPFv3:
		return "ospfv3"
	}
	return fmt.Sprintf("proto%d", id)
}

// igpLayers returns the layers an element with the given MTs belongs to:
// MT 0 is IPv4, MT 2 is IPv6. Each also belongs to the composite layer.
func igpLayers(mts []uint32) []topologypb.Layer {
	var v4, v6 bool
	for _, m := range mts {
		switch m {
		case 0:
			v4 = true
		case 2:
			v6 = true
		}
	}
	var l []topologypb.Layer
	if v4 {
		l = append(l, topologypb.Layer_LAYER_IGP_V4, topologypb.Layer_LAYER_COMPOSITE_V4)
	}
	if v6 {
		l = append(l, topologypb.Layer_LAYER_IGP_V6, topologypb.Layer_LAYER_COMPOSITE_V6)
	}
	return l
}

func sortedKeys[K ~uint32 | ~string](m map[K]bool) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// buildNode merges a router's records (one per IS-IS level) into one Node. A
// router with no record left does not exist, even if SIDs for it remain.
// Fields are the union across levels; for a single-valued field the Level 2
// record wins and a disagreement is logged.
func (n *Normalizer) buildNode(key string) (string, *topologypb.Element, []string) {
	ns := n.nodes[key]
	if ns == nil || len(ns.recs) == 0 {
		return key, nil, nil
	}
	pids := make([]int, 0, len(ns.recs))
	for p := range ns.recs {
		pids = append(pids, p)
	}
	sort.Ints(pids) // Level 1 before Level 2, so Level 2 overrides

	node := &topologypb.Node{Key: key}
	routerIDs, areas, mts, algs := map[string]bool{}, map[string]bool{}, map[uint32]bool{}, map[uint32]bool{}
	protocols := map[topologypb.Protocol]bool{}
	flex := map[uint32]*topologypb.FlexAlgoDefinition{}
	for _, p := range pids {
		r := ns.recs[p]
		node.DomainId, node.IgpRouterId = r.DomainID, r.IGPRouterID
		node.Name = n.override(key, "name", node.Name, r.Name)
		if r.RouterID != "" {
			routerIDs[r.RouterID] = true
		}
		node.Asn = uint32(n.overrideNum(key, "asn", uint64(node.Asn), uint64(r.ASN)))
		protocols[protocolOf(p)] = true
		if r.AreaID != "" {
			areas[r.AreaID] = true
		}
		for _, m := range r.MTID {
			mts[m] = true
		}
		for _, a := range r.SRAlgorithm {
			algs[a] = true
		}
		for _, m := range r.NodeMSD {
			if m.Type == 1 { // base MPLS imposition / SRH maximum SID depth
				v := m.Value
				node.MaxSidDepth = &v
			}
		}
		if r.SRv6Capabilities != nil {
			node.Srv6Capable = true
		}
		for _, f := range r.FlexAlgo {
			flex[f.Algorithm] = &topologypb.FlexAlgoDefinition{
				Algorithm: f.Algorithm, MetricType: f.MetricType, CalculationType: f.CalculationType, Priority: f.Priority,
				IncludeAny: f.SubTLV.IncludeAny, IncludeAll: f.SubTLV.IncludeAll, ExcludeAny: f.SubTLV.ExcludeAny,
			}
		}
	}
	if len(mts) == 0 {
		mts[0] = true // a node that advertises no MT is in the base topology
	}
	node.RouterIds = sortedKeys(routerIDs)
	node.AreaIds = sortedKeys(areas)
	node.MtIds = sortedKeys(mts)
	node.SrAlgorithms = sortedKeys(algs)
	for _, a := range sortedKeys(flexKeys(flex)) {
		node.FlexAlgos = append(node.FlexAlgos, flex[a])
	}
	for p := range protocols {
		node.Protocols = append(node.Protocols, p)
	}
	sort.Slice(node.Protocols, func(i, j int) bool { return node.Protocols[i] < node.Protocols[j] })
	node.NodeSids = nodeSIDs(ns)
	return key, &topologypb.Element{Layers: igpLayers(node.MtIds), Kind: &topologypb.Element_Node{Node: node}}, nil
}

func flexKeys(m map[uint32]*topologypb.FlexAlgoDefinition) map[uint32]bool {
	out := make(map[uint32]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

func (n *Normalizer) override(key, field, cur, next string) string {
	if next == "" {
		return cur
	}
	if cur != "" && cur != next {
		n.log.Warn("conflicting node field; Level 2 value wins", "node", key, "field", field, "kept", next, "dropped", cur)
	}
	return next
}

func (n *Normalizer) overrideNum(key, field string, cur, next uint64) uint64 {
	if next == 0 {
		return cur
	}
	if cur != 0 && cur != next {
		n.log.Warn("conflicting node field; Level 2 value wins", "node", key, "field", field, "kept", next, "dropped", cur)
	}
	return next
}

// nodeSIDs returns the node's uN SIDs, ordered by algorithm then SID.
func nodeSIDs(ns *nodeState) []*topologypb.Srv6Sid {
	// The same SID may be advertised at both levels. Go through the records
	// Level 2 first, so that when the levels disagree the Level 2 values win,
	// as they do for the node, and map order cannot decide.
	recs := make([]*lsSID, 0, len(ns.sids))
	for _, s := range ns.sids {
		recs = append(recs, s)
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].ProtocolID != recs[j].ProtocolID {
			return recs[i].ProtocolID > recs[j].ProtocolID
		}
		if recs[i].SID != recs[j].SID {
			return recs[i].SID < recs[j].SID
		}
		return fmt.Sprint([]uint32(recs[i].MTID)) < fmt.Sprint([]uint32(recs[j].MTID))
	})
	seen := map[string]bool{}
	var out []*topologypb.Srv6Sid
	for _, s := range recs {
		if s.Behavior.Behavior != behaviorUN {
			continue
		}
		id := fmt.Sprintf("%d|%s", s.Behavior.Algo, s.SID)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, &topologypb.Srv6Sid{
			Sid: s.SID, EndpointBehavior: s.Behavior.Behavior, Algorithm: s.Behavior.Algo,
			Structure: structure(s.Structure),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Algorithm != out[j].Algorithm {
			return out[i].Algorithm < out[j].Algorithm
		}
		return out[i].Sid < out[j].Sid
	})
	return out
}

func structure(s *sidStructure) *commonpb.SidStructure {
	if s == nil {
		return nil
	}
	return &commonpb.SidStructure{
		LocatorBlockLength: s.LocatorBlockLength, LocatorNodeLength: s.LocatorNodeLength,
		FunctionLength: s.FunctionLength, ArgumentLength: s.ArgumentLength,
	}
}
