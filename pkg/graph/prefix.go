// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package graph

import (
	"net/netip"
	"sort"
	"strconv"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// prefixes indexes the IGP prefixes for longest-prefix match. Prefix and
// advertisement elements arrive in any order, so both are kept by key and
// joined at lookup.
type prefixes struct {
	byKey map[string]*topologypb.Prefix // prefix key -> prefix
	byNet map[netip.Prefix]string       // prefix -> prefix key
	ads   map[string]*topologypb.PrefixAdvertisement
	// adsByPrefix: prefix key -> advertisement key -> advertisement.
	adsByPrefix map[string]map[string]*topologypb.PrefixAdvertisement
	// lengths counts the advertised prefixes per length, so a lookup skips
	// lengths nothing uses.
	lengths [2][129]int // [0] IPv4, [1] IPv6
}

func newPrefixes() prefixes {
	return prefixes{
		byKey: map[string]*topologypb.Prefix{}, byNet: map[netip.Prefix]string{},
		ads: map[string]*topologypb.PrefixAdvertisement{}, adsByPrefix: map[string]map[string]*topologypb.PrefixAdvertisement{},
	}
}

// netOf parses a Prefix element's network, or reports that it is malformed.
func netOf(pf *topologypb.Prefix) (netip.Prefix, bool) {
	n, err := netip.ParsePrefix(pf.Prefix + "/" + strconv.FormatUint(uint64(pf.Length), 10))
	if err != nil {
		return netip.Prefix{}, false
	}
	return n.Masked(), true
}

func fam(p netip.Prefix) int {
	if p.Addr().Is4() {
		return 0
	}
	return 1
}

func (p *prefixes) apply(e *topologypb.Element, del bool) {
	switch k := e.GetKind().(type) {
	case *topologypb.Element_Prefix:
		pf := k.Prefix
		if old := p.byKey[pf.Key]; old != nil {
			if n, ok := netOf(old); ok {
				delete(p.byNet, n)
				p.lengths[fam(n)][n.Bits()]--
			}
			delete(p.byKey, pf.Key)
		}
		if del {
			return
		}
		p.byKey[pf.Key] = proto.Clone(pf).(*topologypb.Prefix)
		if n, ok := netOf(pf); ok {
			p.byNet[n] = pf.Key
			p.lengths[fam(n)][n.Bits()]++
		}
	case *topologypb.Element_PrefixAdvertisement:
		a := k.PrefixAdvertisement
		if old := p.ads[a.Key]; old != nil {
			delete(p.adsByPrefix[old.PrefixKey], old.Key)
			delete(p.ads, a.Key)
		}
		if del {
			return
		}
		if a.GetIgp() == nil {
			return // BGP advertisements do not locate an IGP router
		}
		c := proto.Clone(a).(*topologypb.PrefixAdvertisement)
		p.ads[a.Key] = c
		m := p.adsByPrefix[a.PrefixKey]
		if m == nil {
			m = map[string]*topologypb.PrefixAdvertisement{}
			p.adsByPrefix[a.PrefixKey] = m
		}
		m[a.Key] = c
	}
}

// Match is the advertised prefix that covers an address or prefix, and the
// routers that originate it.
type Match struct {
	// Prefix is the longest advertised prefix that covers the query.
	Prefix netip.Prefix
	// Routers are the node keys that advertise it, sorted. Routers that only
	// re-advertise it between IS-IS levels are left out when any router
	// originates it.
	Routers []string
}

// Lookup returns the longest advertised prefix that contains q, and the
// routers that advertise it. Point-to-point link prefixes and SRv6 locators are
// not reachable destinations or source networks, so they never match.
func (g *Graph) Lookup(q netip.Prefix) (Match, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	q = q.Masked()
	f := fam(q)
	for bits := q.Bits(); bits >= 0; bits-- {
		if g.pfx.lengths[f][bits] == 0 {
			continue
		}
		cand, err := q.Addr().Prefix(bits)
		if err != nil {
			continue
		}
		key, ok := g.pfx.byNet[cand]
		if !ok {
			continue
		}
		if routers := g.originators(key); len(routers) > 0 {
			return Match{Prefix: cand, Routers: routers}, true
		}
		// An advertised prefix that nothing usable originates does not stop
		// the search: a shorter one may still cover it.
	}
	return Match{}, false
}

// originators returns the sorted keys of the IGP routers that advertise the
// prefix, preferring those that originate it over those that re-advertise it.
func (g *Graph) originators(prefixKey string) []string {
	pf := g.pfx.byKey[prefixKey]
	if pf == nil || pf.PrefixClass == topologypb.PrefixClass_PREFIX_CLASS_POINT_TO_POINT || pf.PrefixClass == topologypb.PrefixClass_PREFIX_CLASS_SRV6_LOCATOR {
		return nil
	}
	var origin, re []string
	for _, a := range g.pfx.adsByPrefix[prefixKey] {
		if _, ok := g.nodes[a.AdvertiserKey]; !ok {
			continue
		}
		if a.GetIgp().GetReAdvertised() {
			re = append(re, a.AdvertiserKey)
		} else {
			origin = append(origin, a.AdvertiserKey)
		}
	}
	out := origin
	if len(out) == 0 {
		out = re
	}
	sort.Strings(out)
	return dedupe(out)
}

func dedupe(s []string) []string {
	out := s[:0]
	for i, x := range s {
		if i == 0 || x != s[i-1] {
			out = append(out, x)
		}
	}
	return out
}
