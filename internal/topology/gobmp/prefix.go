// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package gobmp

import (
	"sort"
	"strings"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
)

func isIPv6(prefix string) bool { return strings.Contains(prefix, ":") }

// compositeLayer is the only layer a prefix belongs to: prefixes live in the
// composite graphs, not the pure IGP ones.
func compositeLayer(prefix string) []topologypb.Layer {
	if isIPv6(prefix) {
		return []topologypb.Layer{topologypb.Layer_LAYER_COMPOSITE_V6}
	}
	return []topologypb.Layer{topologypb.Layer_LAYER_COMPOSITE_V4}
}

// classify labels a prefix instead of dropping it, so consumers filter by
// class: a path computation ignores point-to-point subnets and the identity
// service uses them to map a source address to its first-hop node.
func classify(prefix string, length uint32, locator bool) topologypb.PrefixClass {
	v6 := isIPv6(prefix)
	switch {
	case locator:
		return topologypb.PrefixClass_PREFIX_CLASS_SRV6_LOCATOR
	case (!v6 && length == 32) || (v6 && length == 128):
		return topologypb.PrefixClass_PREFIX_CLASS_LOOPBACK
	case (!v6 && (length == 30 || length == 31)) || (v6 && (length == 126 || length == 127)):
		return topologypb.PrefixClass_PREFIX_CLASS_POINT_TO_POINT
	}
	return topologypb.PrefixClass_PREFIX_CLASS_OTHER
}

// buildPrefix makes the Prefix vertex for a prefix some advertisement refers
// to. It exists while any advertisement record does, even one whose advertiser
// is not known yet.
func (n *Normalizer) buildPrefix(key string) (string, *topologypb.Element, []string) {
	ids := n.prefixAdverts[key]
	if len(ids) == 0 {
		return key, nil, nil
	}
	sorted := make([]string, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Strings(sorted)
	first := n.adverts[sorted[0]].rec
	locator := false
	for _, id := range sorted {
		if n.adverts[id].rec.SRv6Locator != nil {
			locator = true
		}
	}
	p := &topologypb.Prefix{
		Key: key, Prefix: first.Prefix, Length: first.PrefixLen,
		PrefixClass: classify(first.Prefix, first.PrefixLen, locator),
	}
	return key, &topologypb.Element{Layers: compositeLayer(first.Prefix), Kind: &topologypb.Element_Prefix{Prefix: p}}, nil
}

// buildAdvert makes the advertisement of a prefix by one IGP node. Every
// advertisement is kept, re-advertised copies included, so a path computation
// can prefer the original and inter-level leaking stays visible.
func (n *Normalizer) buildAdvert(id string) (string, *topologypb.Element, []string) {
	st := n.adverts[id]
	if st == nil {
		return id, nil, nil
	}
	deps := []string{"node:" + st.nodeKey}
	if !n.nodeExists(st.nodeKey) {
		return id, nil, deps
	}
	r := st.rec
	a := &topologypb.PrefixAdvertisement{
		Key: id, AdvertiserKey: st.nodeKey, PrefixKey: st.prefixKey,
		SourceRouterId: r.Attrs.SourceRouterID,
		Source: &topologypb.PrefixAdvertisement_Igp{Igp: &topologypb.IgpPrefixAttributes{
			ReAdvertised: r.Attrs.Flags.R, Protocol: protocolOf(r.ProtocolID),
		}},
	}
	// An advertisement with no metric has metric 0 here, because the field is
	// not optional in the API; only SRv6 locators and point-to-point subnets
	// are seen without one.
	switch {
	case r.PrefixMetric != nil:
		a.Metric = *r.PrefixMetric
	case r.SRv6Locator != nil:
		a.Metric = r.SRv6Locator.Metric
	}
	for _, s := range r.Attrs.SIDs {
		a.PrefixSids = append(a.PrefixSids, &topologypb.PrefixSid{Algorithm: s.Algo, SidIndex: s.SID})
	}
	sort.Slice(a.PrefixSids, func(i, j int) bool { return a.PrefixSids[i].Algorithm < a.PrefixSids[j].Algorithm })
	return id, &topologypb.Element{Layers: compositeLayer(r.Prefix), Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: a}}, deps
}
