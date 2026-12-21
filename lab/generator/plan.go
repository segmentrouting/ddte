// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package generator

import (
	"encoding/binary"
	"fmt"
	"net/netip"
)

// Plan is the addressing of a lab: what the dataset says about each router and
// link, and what the lab's nodes must be configured with to match. The dataset
// generator and the lab configuration generator both read it, so a SID or a
// link address cannot differ between the dataset and the routers.
type Plan struct {
	Algorithms []PlanAlgorithm
	Routers    []PlanRouter // sorted by name
	Links      []PlanLink   // in topology order
	Hosts      []PlanHost
}

// PlanAlgorithm is an algorithm and the SID block it owns.
type PlanAlgorithm struct {
	ID int
	// Block is the second group of the algorithm's SIDs: fc00:<Block>:<node>::.
	Block int
	// MetricType is the Flex-Algo metric: 0 IGP, 1 minimum link delay, 2 TE
	// metric. Algorithm 0 is always the IGP metric.
	MetricType int
	// IncludeAny is the affinity mask of links the algorithm may use; zero
	// means no restriction.
	IncludeAny uint32
}

// PlanRouter is a router.
type PlanRouter struct {
	Name string
	ID   int
	// Locators holds the router's uN locator /48 for each algorithm id.
	Locators map[int]netip.Prefix
}

// PlanLink is a router-to-router link, with the addresses its two ends take.
type PlanLink struct {
	A, AIf, B, BIf string
	// V6 holds the /127 addresses of ends A and B.
	V6 [2]netip.Addr
	// Metric is the IGP metric. DelayUS is nil when the link has no measured
	// delay.
	Metric   uint32
	DelayUS  *uint32
	Affinity uint32
}

// PlanHost is a host, its router and the network between them.
type PlanHost struct {
	Name, IF         string
	Router, RouterIF string
	// Network is the host's network, advertised by Router as a stub prefix.
	Network netip.Prefix
	// RouterAddr and HostAddr are the first and second addresses of Network.
	RouterAddr, HostAddr netip.Addr
}

// BuildPlan works out the addressing of t under p. It fails on a host with no
// network, or a network for a host the topology does not have.
func BuildPlan(t *Topology, p *Params) (*Plan, error) {
	if err := t.validate(); err != nil {
		return nil, err
	}
	links, err := p.linkParams(t)
	if err != nil {
		return nil, err
	}
	g := &gen{p: p, t: t, algos: p.algorithms()}
	pl := &Plan{}
	pl.Algorithms = append(pl.Algorithms, PlanAlgorithm{ID: 0, Block: 0})
	for i, a := range p.Algorithms {
		var mask uint32
		for _, m := range a.IncludeAny {
			mask |= uint32(m)
		}
		pl.Algorithms = append(pl.Algorithms, PlanAlgorithm{ID: a.ID, Block: i + 1, MetricType: a.MetricType, IncludeAny: mask})
	}
	for i, name := range t.Nodes {
		r := PlanRouter{Name: name, ID: i + 1, Locators: map[int]netip.Prefix{}}
		n := &node{id: r.ID}
		for _, a := range pl.Algorithms {
			r.Locators[a.ID] = netip.PrefixFrom(g.sidAddr(n, a.Block, 0), 48)
		}
		pl.Routers = append(pl.Routers, r)
	}
	for i, l := range t.Links {
		_, v6 := linkAddrs(i + 1)
		lp := links[i]
		pl.Links = append(pl.Links, PlanLink{
			A: l.A, AIf: l.AIf, B: l.B, BIf: l.BIf, V6: v6, Metric: *lp.Metric,
			DelayUS: delayOf(lp), Affinity: lp.Affinity,
		})
	}
	stubs := map[string]netip.Prefix{}
	for _, s := range p.Stubs {
		stubs[s.Host] = netip.MustParsePrefix(s.Prefix) // validated by LoadParams
	}
	for _, h := range t.Hosts {
		net, ok := stubs[h.Host]
		if !ok {
			return nil, fmt.Errorf("host %s has no network: add it to stubs in the params file", h.Host)
		}
		delete(stubs, h.Host)
		pl.Hosts = append(pl.Hosts, PlanHost{
			Name: h.Host, IF: h.HostIf, Router: h.Router, RouterIF: h.RouterIf, Network: net,
			RouterAddr: nthAddr(net, 1), HostAddr: nthAddr(net, 2),
		})
	}
	for h := range stubs {
		return nil, fmt.Errorf("stubs names host %q, which the topology does not have", h)
	}
	return pl, nil
}

func delayOf(l LinkParams) *uint32 {
	if l.NoDelay {
		return nil
	}
	return l.DelayUS
}

// nthAddr is the n-th address of a prefix, counting the network address as 0.
func nthAddr(p netip.Prefix, n uint64) netip.Addr {
	b := p.Addr().As16()
	lo := binary.BigEndian.Uint64(b[8:]) + n
	binary.BigEndian.PutUint64(b[8:], lo)
	return netip.AddrFrom16(b)
}

// linkAddrs returns the IPv4 /31 and IPv6 /127 addresses of the n-th link
// (counting from 1): the first address of each pair belongs to the link's
// first end.
func linkAddrs(n int) (v4, v6 [2]netip.Addr) {
	v4 = [2]netip.Addr{
		netip.AddrFrom4([4]byte{10, 1, byte(n >> 7), byte((n & 127) * 2)}),
		netip.AddrFrom4([4]byte{10, 1, byte(n >> 7), byte((n&127)*2 + 1)}),
	}
	base := [16]byte{0x20, 0x01, 0x0d, 0xb8, 0, 1}
	binary.BigEndian.PutUint16(base[6:], uint16(n))
	v6[0] = netip.AddrFrom16(base)
	base[15] = 1
	v6[1] = netip.AddrFrom16(base)
	return v4, v6
}
