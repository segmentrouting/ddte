// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package graph

import (
	"fmt"
	"sort"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// Flex-Algo metric types (RFC 9350, section 5.1). Zero is the IGP metric, so a
// Topology of algorithm 0 reports MetricTypeIGP.
const (
	MetricTypeIGP   = 0
	MetricTypeDelay = 1
	MetricTypeTE    = 2
	// MetricCustom marks a Topology whose costs came from a constraint
	// intent template's cost expression, not from a link metric.
	MetricCustom = 1 << 16
)

// Selector names a topology: a multi-topology ID (0 IPv4, 2 IPv6) and an SR
// algorithm (0 for the default, 128 to 255 for a Flex-Algo).
type Selector struct {
	MT        uint32
	Algorithm uint32
}

// Edge is one directed link in a Topology. Parallel links between the same two
// routers are separate edges.
type Edge struct {
	Link     *topologypb.Link
	From, To int
	// Cost is the link's cost in the topology's metric.
	Cost uint64
}

// Topology is the graph a router computes over for one Selector. It is
// immutable.
type Topology struct {
	// Sequence is the graph sequence it was derived at.
	Sequence uint64
	Selector Selector
	// Metric is the metric type the costs are in (MetricTypeIGP, MetricTypeDelay
	// or MetricTypeTE), or MetricCustom after Constrain replaced the cost.
	Metric uint32

	nodes []*topologypb.Node // sorted by (domain, router ID); a dropped node is nil
	index map[string]int
	out   [][]Edge
}

// Topology derives the topology for sel. It fails if a Flex-Algo has no
// definition on any router that participates in it.
func (g *Graph) Topology(sel Selector) (*Topology, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()

	t := &Topology{Sequence: g.seq, Selector: sel, Metric: MetricTypeIGP, index: map[string]int{}}
	var fad *topologypb.FlexAlgoDefinition
	if sel.Algorithm != 0 {
		var err error
		if fad, err = definition(g.nodes, sel.Algorithm); err != nil {
			return nil, err
		}
		if fad.CalculationType != 0 {
			return nil, fmt.Errorf("flex-algo %d uses calculation type %d; only SPF (0) is supported", sel.Algorithm, fad.CalculationType)
		}
		switch fad.MetricType {
		case MetricTypeIGP, MetricTypeDelay, MetricTypeTE:
		default:
			return nil, fmt.Errorf("flex-algo %d has unknown metric type %d", sel.Algorithm, fad.MetricType)
		}
		t.Metric = fad.MetricType
	}
	for _, n := range g.nodes {
		if sel.Algorithm == 0 || participates(n, sel.Algorithm) {
			t.nodes = append(t.nodes, n)
		}
	}
	sort.Slice(t.nodes, func(i, j int) bool { return NodeLess(t.nodes[i], t.nodes[j]) })
	for i, n := range t.nodes {
		t.index[n.Key] = i
	}
	t.out = make([][]Edge, len(t.nodes))

	keys := make([]string, 0, len(g.links))
	for k := range g.links {
		keys = append(keys, k)
	}
	sort.Strings(keys) // a fixed order, so equal inputs give equal edge lists
	pairs := newPairs(g.links, sel.MT)
	for _, k := range keys {
		l := g.links[k]
		if l.MtId != sel.MT {
			continue
		}
		if !pairs.twoWay(l) {
			continue // IS-IS uses a link only when both ends report it
		}
		from, ok1 := t.index[l.LocalNodeKey]
		to, ok2 := t.index[l.RemoteNodeKey]
		if !ok1 || !ok2 {
			continue
		}
		if fad != nil && !admits(fad, l) {
			continue
		}
		cost, ok := metricOf(l, t.Metric)
		if !ok {
			continue // a missing delay is absent, never zero: the link cannot be used
		}
		t.out[from] = append(t.out[from], Edge{Link: l, From: from, To: to, Cost: cost})
	}
	return t, nil
}

// pairs finds the reverse direction of a link, so the graph can apply the
// two-way check: IS-IS uses a link only when both of its ends report it, and
// a router that lost one direction (the two directions of a link are
// withdrawn separately, up to tens of seconds apart) no longer forwards over
// it. The check looks only at whether the reverse link is in the graph, not
// at whether a Flex-Algo admits it.
type pairs map[pairKey][]*topologypb.Link

type pairKey struct {
	mt         uint32
	local, rem string
}

func newPairs(links map[string]*topologypb.Link, mt uint32) pairs {
	p := pairs{}
	for _, l := range links {
		if l.MtId == mt {
			k := pairKey{mt, l.LocalNodeKey, l.RemoteNodeKey}
			p[k] = append(p[k], l)
		}
	}
	return p
}

// twoWay reports whether the reverse of l is in the graph.
func (p pairs) twoWay(l *topologypb.Link) bool { return p.reverse(l) != nil }

// reverse returns the link that is l seen from the other router, or nil.
func (p pairs) reverse(l *topologypb.Link) *topologypb.Link {
	for _, r := range p[pairKey{l.MtId, l.RemoteNodeKey, l.LocalNodeKey}] {
		if reverses(l, r) {
			return r
		}
	}
	return nil
}

// reverses reports whether r is the other direction of l, given that its nodes
// are l's swapped. Parallel links are told apart by interface IDs, or by
// addresses where a source has no IDs; with neither, the nodes decide.
func reverses(l, r *topologypb.Link) bool {
	if l.LocalLinkId != nil && l.RemoteLinkId != nil && r.LocalLinkId != nil && r.RemoteLinkId != nil {
		return *l.LocalLinkId == *r.RemoteLinkId && *l.RemoteLinkId == *r.LocalLinkId
	}
	if l.LocalIp != "" && l.RemoteIp != "" && r.LocalIp != "" && r.RemoteIp != "" {
		return l.LocalIp == r.RemoteIp && l.RemoteIp == r.LocalIp
	}
	return true
}

func participates(n *topologypb.Node, algo uint32) bool {
	for _, a := range n.SrAlgorithms {
		if a == algo {
			return true
		}
	}
	return false
}

// definition picks the Flex-Algo definition a router set agrees on: among the
// routers that participate, the highest priority wins, then the highest router
// ID (RFC 9350, section 5.3).
func definition(nodes map[string]*topologypb.Node, algo uint32) (*topologypb.FlexAlgoDefinition, error) {
	var best *topologypb.FlexAlgoDefinition
	var bestNode *topologypb.Node
	for _, n := range nodes {
		if !participates(n, algo) {
			continue
		}
		for _, d := range n.FlexAlgos {
			if d.Algorithm != algo {
				continue
			}
			if best == nil || d.Priority > best.Priority || (d.Priority == best.Priority && NodeLess(bestNode, n)) {
				best, bestNode = d, n
			}
		}
	}
	if best == nil {
		return nil, fmt.Errorf("flex-algo %d has no definition on a participating router", algo)
	}
	return best, nil
}

// admits reports whether a Flex-Algo definition's affinity rules admit a link.
// The affinity comes from the link's application-specific attributes that apply
// to Flex-Algo (or to every application), with the extended admin group taking
// precedence over the legacy admin group (RFC 9350, section 12). A link with no
// such attributes has no affinity bits, so it fails any include rule.
func admits(d *topologypb.FlexAlgoDefinition, l *topologypb.Link) bool {
	aff := affinity(l)
	if anyBit(aff, d.ExcludeAny) {
		return false
	}
	if len(d.IncludeAny) > 0 && !anyBit(aff, d.IncludeAny) {
		return false
	}
	return allBits(aff, d.IncludeAll)
}

func affinity(l *topologypb.Link) []uint32 {
	for _, a := range l.ApplicationAttributes {
		if !appliesToFlexAlgo(a) {
			continue
		}
		if len(a.ExtendedAdminGroup) > 0 {
			return a.ExtendedAdminGroup
		}
		if a.AdminGroup != nil {
			return []uint32{*a.AdminGroup}
		}
		return nil
	}
	return nil
}

func appliesToFlexAlgo(a *topologypb.LinkApplicationAttributes) bool {
	if len(a.Applications) == 0 {
		return true // an empty list applies to every application (RFC 8919)
	}
	for _, x := range a.Applications {
		if x == topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO {
			return true
		}
	}
	return false
}

func anyBit(aff, mask []uint32) bool {
	for i, m := range mask {
		if i < len(aff) && aff[i]&m != 0 {
			return true
		}
	}
	return false
}

func allBits(aff, mask []uint32) bool {
	for i, m := range mask {
		var a uint32
		if i < len(aff) {
			a = aff[i]
		}
		if a&m != m {
			return false
		}
	}
	return true
}

// metricOf returns a link's cost in a Flex-Algo metric type. For delay it uses
// the link's unidirectional delay; the link has no cost if that is unreported.
func metricOf(l *topologypb.Link, metric uint32) (uint64, bool) {
	switch metric {
	case MetricTypeIGP:
		return uint64(l.IgpMetric), true
	case MetricTypeDelay:
		if l.DelayUs == nil {
			return 0, false
		}
		return uint64(*l.DelayUs), true
	case MetricTypeTE:
		if l.TeMetric == nil {
			return 0, false
		}
		return uint64(*l.TeMetric), true
	}
	return 0, false
}

// NodeLess orders routers by domain, then IGP router ID: the order rule 10 of
// the encoding rules uses to break ties.
func NodeLess(a, b *topologypb.Node) bool {
	if a.DomainId != b.DomainId {
		return a.DomainId < b.DomainId
	}
	return a.IgpRouterId < b.IgpRouterId
}

// LinkLess orders links by their interface IDs, numerically, then by key.
func LinkLess(a, b *topologypb.Link) bool {
	if a.LocalLinkId != nil && b.LocalLinkId != nil && *a.LocalLinkId != *b.LocalLinkId {
		return *a.LocalLinkId < *b.LocalLinkId
	}
	if a.RemoteLinkId != nil && b.RemoteLinkId != nil && *a.RemoteLinkId != *b.RemoteLinkId {
		return *a.RemoteLinkId < *b.RemoteLinkId
	}
	return a.Key < b.Key
}

// Len is the number of routers, dropped ones included, so indexes stay valid.
func (t *Topology) Len() int { return len(t.nodes) }

// Node returns the router at index i, or nil if it is not in the topology.
func (t *Topology) Node(i int) *topologypb.Node { return t.nodes[i] }

// Index returns the index of the router with the given key.
func (t *Topology) Index(key string) (int, bool) {
	i, ok := t.index[key]
	if !ok || t.nodes[i] == nil {
		return 0, false
	}
	return i, true
}

// Out returns the edges leaving router i. The slice must not be changed.
func (t *Topology) Out(i int) []Edge { return t.out[i] }

// Edges returns every edge, in router then link order.
func (t *Topology) Edges() []Edge {
	var all []Edge
	for _, es := range t.out {
		all = append(all, es...)
	}
	return all
}

// Constraints narrow a Topology. A nil function keeps everything (or, for Cost,
// keeps the cost already there).
type Constraints struct {
	// KeepNode reports whether a router stays. Routers named in Always stay
	// regardless: the endpoints of a request cannot be excluded.
	KeepNode func(*topologypb.Node) bool
	Always   []string
	// KeepLink reports whether a link stays.
	KeepLink func(*topologypb.Link) bool
	// Cost replaces a link's cost. ok = false removes the link: a cost the
	// expression cannot compute is absent, never zero.
	Cost func(*topologypb.Link) (cost uint64, ok bool)
}

// Constrain returns a new Topology with the constraints applied. Router indexes
// are unchanged, so paths computed on the result and on the original refer to
// the same routers.
func (t *Topology) Constrain(c Constraints) *Topology {
	always := map[string]bool{}
	for _, k := range c.Always {
		always[k] = true
	}
	n := &Topology{Sequence: t.Sequence, Selector: t.Selector, Metric: t.Metric, index: t.index}
	if c.Cost != nil {
		n.Metric = MetricCustom
	}
	n.nodes = make([]*topologypb.Node, len(t.nodes))
	for i, nd := range t.nodes {
		if nd != nil && (c.KeepNode == nil || always[nd.Key] || c.KeepNode(nd)) {
			n.nodes[i] = nd
		}
	}
	n.out = make([][]Edge, len(t.out))
	for i, es := range t.out {
		if n.nodes[i] == nil {
			continue
		}
		for _, e := range es {
			if n.nodes[e.To] == nil || (c.KeepLink != nil && !c.KeepLink(e.Link)) {
				continue
			}
			if c.Cost != nil {
				cost, ok := c.Cost(e.Link)
				if !ok {
					continue
				}
				e.Cost = cost
			}
			n.out[i] = append(n.out[i], e)
		}
	}
	return n
}
