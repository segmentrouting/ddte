// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// basis is the set of topology elements (router and link keys) a computed path
// depends on: if none of them is removed, the path and its encoding are the
// same. An added or changed element can make any path better, so those are not
// tested against a basis.
type basis map[string]struct{}

// maxBasisRouters bounds the pairwise work in basisOf: a path through more
// routers than this is treated as depending on everything.
const maxBasisRouters = 16

// basisOf lists what a successful result depends on. It holds:
//
//   - the best path and its equal-cost alternatives, every router and link;
//   - every link on a shortest path, in the routers' own (native) topology,
//     between any two routers of the best path. The encoder decides whether a
//     uN is safe from those: a uN is right only if every equal-cost shortest
//     path survives the intent template's constraints, so removing an equal-cost branch
//     the constraints had excluded can make a uN valid where a uA was needed.
//
// ok is false when the path is too long to enumerate; the caller then treats
// the lease as depending on everything.
func basisOf(res compute.Result) (b basis, ok bool) {
	b = basis{}
	nodes := res.Path.Nodes()
	if len(nodes) > maxBasisRouters {
		return nil, false
	}
	add := func(p solvers.Path) {
		for _, i := range p.Nodes() {
			b[res.Topology.Node(i).GetKey()] = struct{}{}
		}
		for _, h := range p.Hops {
			b[h.Link.GetKey()] = struct{}{}
		}
	}
	add(res.Path)
	for _, alt := range res.Alternatives {
		add(alt)
	}
	idx := make([]int, 0, len(nodes))
	for _, i := range nodes {
		n, found := res.Native.Index(res.Topology.Node(i).GetKey())
		if !found {
			return nil, false
		}
		idx = append(idx, n)
	}
	for x := 0; x < len(idx); x++ {
		for y := x + 1; y < len(idx); y++ {
			dag := solvers.ShortestDAG(res.Native, idx[x], idx[y])
			for _, e := range dag.Edges() {
				b[e.Link.GetKey()] = struct{}{}
				b[res.Native.Node(e.From).GetKey()] = struct{}{}
				b[res.Native.Node(e.To).GetKey()] = struct{}{}
			}
		}
	}
	return b, true
}

// touches reports whether any of keys is in the basis.
func (b basis) touches(keys []string) bool {
	for _, k := range keys {
		if _, ok := b[k]; ok {
			return true
		}
	}
	return false
}

// union adds o to b.
func (b basis) union(o basis) {
	for k := range o {
		b[k] = struct{}{}
	}
}
