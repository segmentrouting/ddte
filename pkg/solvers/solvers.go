// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package solvers

import (
	"container/heap"
	"context"
	"errors"
	"math"
	"sort"

	"github.com/segmentrouting/ddte/pkg/graph"
)

// ErrNoPath means no path exists in the topology.
var ErrNoPath = errors.New("no path")

// Unreachable is the distance to a router no path reaches.
const Unreachable = math.MaxUint64

// DefaultLimit is how many optimal paths a Solve returns at most.
const DefaultLimit = 256

// Path is a path of links. Hops[i].From is the router the path is at before
// hop i; a path of no hops is the source alone.
type Path struct {
	Hops []graph.Edge
	// Start is the router a path with no hops is at.
	Start int
	Cost  uint64
}

// Nodes returns the router indexes along the path, source first.
func (p Path) Nodes() []int {
	out := []int{p.Start}
	for _, h := range p.Hops {
		out = append(out, h.To)
	}
	return out
}

// Request is a path to find.
type Request struct {
	Source, Destination int
	// Via are routers the path must pass through, in order.
	Via []int
	// Limit is the most optimal paths to return; zero means DefaultLimit. It
	// bounds work when many equal-cost paths exist.
	Limit int
}

// Solver finds optimal paths over a topology.
type Solver interface {
	// Solve returns every optimal simple path (up to the limit) ordered by rule
	// 10, or ErrNoPath.
	Solve(ctx context.Context, t *graph.Topology, req Request) ([]Path, error)
}

// SPF is the shortest-path solver.
type SPF struct{}

// Solve implements Solver. Without Via it returns the equal-cost shortest
// paths. With Via it returns the cheapest simple paths that pass the routers in
// order: each leg is a shortest path, and a combination that visits a router
// twice is dropped.
func (SPF) Solve(ctx context.Context, t *graph.Topology, req Request) ([]Path, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	stops := append(append([]int{req.Source}, req.Via...), req.Destination)
	for _, s := range stops {
		if s < 0 || s >= t.Len() || t.Node(s) == nil {
			return nil, ErrNoPath
		}
	}
	legs := make([][]Path, 0, len(stops)-1)
	for i := 0; i+1 < len(stops); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dag := ShortestDAG(t, stops[i], stops[i+1])
		if !dag.Reachable() {
			return nil, ErrNoPath
		}
		legs = append(legs, dag.Paths(limit))
	}
	paths := combine(legs, stops[0], limit)
	if len(paths) == 0 {
		return nil, ErrNoPath
	}
	sort.Slice(paths, func(i, j int) bool { return less(t, paths[i], paths[j]) })
	return paths, nil
}

// combine joins one path per leg, keeps the simple, cheapest ones.
func combine(legs [][]Path, start, limit int) []Path {
	acc := []Path{{Start: start}}
	for _, leg := range legs {
		var next []Path
		for _, a := range acc {
			for _, b := range leg {
				p := Path{Start: start, Cost: a.Cost + b.Cost}
				p.Hops = append(append(p.Hops, a.Hops...), b.Hops...)
				if simple(p) {
					next = append(next, p)
					if len(next) >= limit*limit {
						break
					}
				}
			}
		}
		acc = next
	}
	var best []Path
	for _, p := range acc {
		switch {
		case len(best) == 0 || p.Cost < best[0].Cost:
			best = []Path{p}
		case p.Cost == best[0].Cost:
			best = append(best, p)
		}
	}
	if len(best) > limit {
		best = best[:limit]
	}
	return best
}

func simple(p Path) bool {
	seen := map[int]bool{p.Start: true}
	for _, h := range p.Hops {
		if seen[h.To] {
			return false
		}
		seen[h.To] = true
	}
	return true
}

// less is rule 10: compare the routers along the path, then the links.
func less(t *graph.Topology, a, b Path) bool {
	an, bn := a.Nodes(), b.Nodes()
	for i := 0; i < len(an) && i < len(bn); i++ {
		if an[i] != bn[i] {
			return graph.NodeLess(t.Node(an[i]), t.Node(bn[i]))
		}
	}
	for i := 0; i < len(a.Hops) && i < len(b.Hops); i++ {
		if a.Hops[i].Link != b.Hops[i].Link {
			return graph.LinkLess(a.Hops[i].Link, b.Hops[i].Link)
		}
	}
	return len(a.Hops) < len(b.Hops)
}

// Distances returns the shortest cost from src to every router, Unreachable
// where no path exists.
func Distances(t *graph.Topology, src int) []uint64 { return dijkstra(t, src, false) }

type item struct {
	node int
	dist uint64
}
type queue []item

func (q queue) Len() int           { return len(q) }
func (q queue) Less(i, j int) bool { return q[i].dist < q[j].dist }
func (q queue) Swap(i, j int)      { q[i], q[j] = q[j], q[i] }
func (q *queue) Push(x any)        { *q = append(*q, x.(item)) }
func (q *queue) Pop() any          { o := *q; x := o[len(o)-1]; *q = o[:len(o)-1]; return x }

// dijkstra runs from src over the edges, or over their reverse.
func dijkstra(t *graph.Topology, src int, reverse bool) []uint64 {
	dist := make([]uint64, t.Len())
	for i := range dist {
		dist[i] = Unreachable
	}
	if src < 0 || src >= t.Len() || t.Node(src) == nil {
		return dist
	}
	var in [][]graph.Edge
	if reverse {
		in = make([][]graph.Edge, t.Len())
		for _, e := range t.Edges() {
			in[e.To] = append(in[e.To], e)
		}
	}
	dist[src] = 0
	q := &queue{{src, 0}}
	for q.Len() > 0 {
		it := heap.Pop(q).(item)
		if it.dist > dist[it.node] {
			continue
		}
		edges := t.Out(it.node)
		if reverse {
			edges = in[it.node]
		}
		for _, e := range edges {
			next := e.To
			if reverse {
				next = e.From
			}
			if d := it.dist + e.Cost; d >= it.dist && d < dist[next] {
				dist[next] = d
				heap.Push(q, item{next, d})
			}
		}
	}
	return dist
}

// DAG is every link that lies on some shortest path from one router to
// another.
type DAG struct {
	Source, Destination int
	// Cost is the shortest cost, or Unreachable.
	Cost uint64
	// Edges are the links on a shortest path, grouped by the router they leave.
	edges map[int][]graph.Edge
}

// ShortestDAG finds the links on any shortest path from src to dst: an edge
// qualifies when the shortest way to its tail, plus its cost, plus the shortest
// way on from its head, equals the shortest cost.
func ShortestDAG(t *graph.Topology, src, dst int) DAG {
	d := DAG{Source: src, Destination: dst, Cost: Unreachable, edges: map[int][]graph.Edge{}}
	from := dijkstra(t, src, false)
	if dst < 0 || dst >= len(from) || from[dst] == Unreachable {
		return d
	}
	d.Cost = from[dst]
	to := dijkstra(t, dst, true)
	for _, e := range t.Edges() {
		if from[e.From] == Unreachable || to[e.To] == Unreachable {
			continue
		}
		if from[e.From]+e.Cost+to[e.To] == d.Cost {
			d.edges[e.From] = append(d.edges[e.From], e)
		}
	}
	return d
}

// Reachable reports whether dst can be reached from src.
func (d DAG) Reachable() bool { return d.Cost != Unreachable }

// Has reports whether the link is on a shortest path.
func (d DAG) Has(e graph.Edge) bool {
	for _, x := range d.edges[e.From] {
		if x.Link == e.Link {
			return true
		}
	}
	return false
}

// Edges returns every link on a shortest path.
func (d DAG) Edges() []graph.Edge {
	var out []graph.Edge
	for _, es := range d.edges {
		out = append(out, es...)
	}
	return out
}

// Unique reports whether exactly one shortest path exists: every router on the
// way has a single link leading on. Parallel links of equal cost are two paths.
func (d DAG) Unique() bool {
	if !d.Reachable() {
		return false
	}
	for _, es := range d.edges {
		if len(es) > 1 {
			return false
		}
	}
	return true
}

// Paths enumerates the shortest simple paths, at most limit of them, in no
// particular order.
func (d DAG) Paths(limit int) []Path {
	if !d.Reachable() {
		return nil
	}
	var out []Path
	onPath := map[int]bool{d.Source: true}
	var hops []graph.Edge
	var walk func(at int)
	walk = func(at int) {
		if len(out) >= limit {
			return
		}
		if at == d.Destination {
			out = append(out, Path{Start: d.Source, Hops: append([]graph.Edge(nil), hops...), Cost: d.Cost})
			return
		}
		for _, e := range d.edges[at] {
			if onPath[e.To] {
				continue // a zero-cost cycle is not a path
			}
			onPath[e.To] = true
			hops = append(hops, e)
			walk(e.To)
			hops = hops[:len(hops)-1]
			onPath[e.To] = false
		}
	}
	walk(d.Source)
	return out
}
