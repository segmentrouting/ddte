// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package solvers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/graph"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

func u32(v uint32) *uint32 { return &v }

// build makes a topology from "from>to:metric" strings. Routers are named by
// letter and sort in that order. A link id is its position, so a link's rule 10
// order is the order given.
func build(t *testing.T, links ...string) (*graph.Topology, map[string]int) {
	t.Helper()
	var els []*topologypb.Element
	seen := map[string]bool{}
	addNode := func(n string) {
		if !seen[n] {
			seen[n] = true
			els = append(els, &topologypb.Element{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: n, IgpRouterId: n}}})
		}
	}
	for i, l := range links {
		var from, to string
		var metric uint32
		if _, err := fmt.Sscanf(strings.NewReplacer(">", " ", ":", " ").Replace(l), "%s %s %d", &from, &to, &metric); err != nil {
			t.Fatal(err)
		}
		addNode(from)
		addNode(to)
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
			Key: fmt.Sprintf("l%d", i), LocalNodeKey: from, RemoteNodeKey: to, MtId: 2, IgpMetric: metric, LocalLinkId: u32(uint32(i)), RemoteLinkId: u32(1)}}})
		// The graph uses a link only when its other direction is present too
		// (the two-way check), so each gets a back link, which is dropped from
		// the topology below: a test's links stay one-way in what it sees.
		els = append(els, &topologypb.Element{Kind: &topologypb.Element_Link{Link: &topologypb.Link{
			Key: fmt.Sprintf("l%d-back", i), LocalNodeKey: to, RemoteNodeKey: from, MtId: 2, IgpMetric: 1, LocalLinkId: u32(1), RemoteLinkId: u32(uint32(i))}}})
	}
	g := graph.New()
	if err := g.Load(1, els); err != nil {
		t.Fatal(err)
	}
	full, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	top := full.Constrain(graph.Constraints{KeepLink: func(l *topologypb.Link) bool { return !strings.HasSuffix(l.Key, "-back") }})
	idx := map[string]int{}
	for n := range seen {
		idx[n], _ = top.Index(n)
	}
	return top, idx
}

func names(top *graph.Topology, p solvers.Path) string {
	var s []string
	for _, i := range p.Nodes() {
		s = append(s, top.Node(i).Key)
	}
	return strings.Join(s, "")
}

func solve(t *testing.T, top *graph.Topology, req solvers.Request) []solvers.Path {
	t.Helper()
	ps, err := solvers.SPF{}.Solve(context.Background(), top, req)
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestShortestPathAndEqualCostAlternatives(t *testing.T) {
	// a to d: abd and acd cost 2; aed costs 5.
	top, ix := build(t, "a>b:1", "b>d:1", "a>c:1", "c>d:1", "a>e:2", "e>d:3")
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["d"]})
	var got []string
	for _, p := range ps {
		got = append(got, names(top, p))
		if p.Cost != 2 {
			t.Errorf("%s costs %d", names(top, p), p.Cost)
		}
	}
	// Rule 10: the lower router sorts first, so abd precedes acd.
	if strings.Join(got, ",") != "abd,acd" {
		t.Fatalf("paths = %v", got)
	}
}

func TestParallelLinksAreSeparatePaths(t *testing.T) {
	top, ix := build(t, "a>b:1", "a>b:1", "a>b:2")
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["b"]})
	if len(ps) != 2 || ps[0].Hops[0].Link.Key != "l0" || ps[1].Hops[0].Link.Key != "l1" {
		t.Fatalf("paths = %v", ps)
	}
	dag := solvers.ShortestDAG(top, ix["a"], ix["b"])
	if dag.Unique() {
		t.Fatal("two equal-cost parallel links are two paths")
	}
}

func TestLinkOrderIsNumericNotLexical(t *testing.T) {
	var links []string
	for i := 0; i < 11; i++ {
		links = append(links, "a>b:1")
	}
	top, ix := build(t, links...)
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["b"], Limit: 11})
	var ids []uint32
	for _, p := range ps {
		ids = append(ids, *p.Hops[0].Link.LocalLinkId)
	}
	if !sort.SliceIsSorted(ids, func(i, j int) bool { return ids[i] < ids[j] }) || ids[9] != 9 || ids[10] != 10 {
		t.Fatalf("ids = %v: 9 must come before 10", ids)
	}
}

func TestDirectionMatters(t *testing.T) {
	top, ix := build(t, "a>b:1")
	if _, err := (solvers.SPF{}).Solve(context.Background(), top, solvers.Request{Source: ix["b"], Destination: ix["a"]}); !errors.Is(err, solvers.ErrNoPath) {
		t.Fatalf("err = %v, want ErrNoPath", err)
	}
}

func TestViaPassesRoutersInOrderAndStaysSimple(t *testing.T) {
	// a to d is abd (2). Through c it is acd (cost 4) or a>b>c>d (3).
	top, ix := build(t, "a>b:1", "b>d:1", "a>c:3", "c>d:1", "b>c:1")
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["d"], Via: []int{ix["c"]}})
	if len(ps) != 1 || names(top, ps[0]) != "abcd" || ps[0].Cost != 3 {
		t.Fatalf("paths = %v", ps)
	}
	// A path may not revisit a router: through b then a is impossible.
	top, ix = build(t, "a>b:1", "b>a:1", "b>d:1")
	if _, err := (solvers.SPF{}).Solve(context.Background(), top, solvers.Request{Source: ix["a"], Destination: ix["d"], Via: []int{ix["b"], ix["a"]}}); !errors.Is(err, solvers.ErrNoPath) {
		t.Fatalf("err = %v, want ErrNoPath", err)
	}
}

func TestZeroCostCycleTerminates(t *testing.T) {
	top, ix := build(t, "a>b:0", "b>a:0", "b>c:1")
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["c"]})
	if len(ps) != 1 || names(top, ps[0]) != "abc" {
		t.Fatalf("paths = %v", ps)
	}
}

func TestSourceEqualsDestination(t *testing.T) {
	top, ix := build(t, "a>b:1")
	ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["a"]})
	if len(ps) != 1 || len(ps[0].Hops) != 0 || ps[0].Cost != 0 {
		t.Fatalf("paths = %v", ps)
	}
}

func TestLimitBoundsEnumeration(t *testing.T) {
	// Ten parallel links, then ten again: a hundred equal-cost paths.
	var links []string
	for i := 0; i < 10; i++ {
		links = append(links, "a>b:1")
	}
	for i := 0; i < 10; i++ {
		links = append(links, "b>c:1")
	}
	top, ix := build(t, links...)
	if ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["c"], Limit: 7}); len(ps) != 7 {
		t.Fatalf("got %d paths, want the limit, 7", len(ps))
	}
	if ps := solve(t, top, solvers.Request{Source: ix["a"], Destination: ix["c"]}); len(ps) != 100 {
		t.Fatalf("got %d paths, want all 100 under the default limit", len(ps))
	}
}

func TestCostOverflowIsUnreachableNotCheap(t *testing.T) {
	top, ix := build(t, "a>b:1", "b>c:1")
	huge := top.Constrain(graph.Constraints{Cost: func(l *topologypb.Link) (uint64, bool) {
		if l.Key == "l0" {
			return solvers.Unreachable - 1, true
		}
		return 5, true // the sum wraps to 3 if it is not checked
	}})
	if d := solvers.Distances(huge, ix["a"]); d[ix["c"]] != solvers.Unreachable {
		t.Fatalf("distance to c = %d, want unreachable", d[ix["c"]])
	}
}

func TestDistancesAndUnreachable(t *testing.T) {
	top, ix := build(t, "a>b:2", "b>c:3", "d>a:1")
	d := solvers.Distances(top, ix["a"])
	if d[ix["a"]] != 0 || d[ix["b"]] != 2 || d[ix["c"]] != 5 || d[ix["d"]] != solvers.Unreachable {
		t.Fatalf("distances = %v", d)
	}
	if _, err := (solvers.SPF{}).Solve(context.Background(), top, solvers.Request{Source: ix["a"], Destination: 99}); !errors.Is(err, solvers.ErrNoPath) {
		t.Fatalf("err = %v", err)
	}
}

func TestShortestDAG(t *testing.T) {
	// The diamond: both sides are on a shortest path, the long way round is not.
	top, ix := build(t, "a>b:1", "b>d:1", "a>c:1", "c>d:1", "a>e:2", "e>d:3")
	dag := solvers.ShortestDAG(top, ix["a"], ix["d"])
	if dag.Cost != 2 || len(dag.Edges()) != 4 || dag.Unique() {
		t.Fatalf("cost %d, %d edges, unique %v", dag.Cost, len(dag.Edges()), dag.Unique())
	}
	for _, e := range top.Edges() {
		on := e.Link.Key != "l4" && e.Link.Key != "l5"
		if dag.Has(e) != on {
			t.Errorf("Has(%s) = %v, want %v", e.Link.Key, dag.Has(e), on)
		}
	}
	single, ix2 := build(t, "a>b:1", "b>c:1", "a>c:5")
	if !solvers.ShortestDAG(single, ix2["a"], ix2["c"]).Unique() {
		t.Fatal("a single shortest path is unique")
	}
}

// --- The scenario set -----------------------------------------------------------

type scenarioRequest struct {
	ID             string `json:"id"`
	Source         string `json:"source"`
	Dest           string `json:"destination"`
	IntentTemplate struct {
		Algorithm uint32   `json:"algorithm"`
		Metric    string   `json:"metric"`
		Include   []string `json:"include"`
		Avoid     []string `json:"avoid"`
		Where     []any    `json:"where"`
	} `json:"intent_template"`
}

type scenarioPath struct {
	Cost  uint64 `json:"cost"`
	Nodes []string
	Hops  []struct {
		From, To string
		Local    uint32 `json:"local_link_id"`
		Remote   uint32 `json:"remote_link_id"`
	}
}

type scenarioResult struct {
	ID       string `json:"id"`
	NoPath   bool   `json:"no_path"`
	Paths    []scenarioPath
	Segments []struct {
		From           int    `json:"from_index"`
		To             int    `json:"to_index"`
		ShortestCost   uint64 `json:"shortest_cost"`
		Count          int    `json:"shortest_path_count"`
		AllShortestOK  bool   `json:"all_shortest_valid"`
		CrossesParLink bool   `json:"crosses_parallel_links"`
	} `json:"segment_costs"`
}

func readJSON(t *testing.T, path, field string, into any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(m[field], into); err != nil {
		t.Fatal(err)
	}
}

func costByDelay(l *topologypb.Link) (uint64, bool) {
	if l.DelayUs == nil {
		return 0, false
	}
	return uint64(*l.DelayUs), true
}

func pathKey(top *graph.Topology, p solvers.Path) string {
	s := names(top, p) // routers by key; add the link ids so parallel links differ
	for _, h := range p.Hops {
		s += fmt.Sprintf("/%d.%d", *h.Link.LocalLinkId, *h.Link.RemoteLinkId)
	}
	return s
}

// TestScenarioPaths solves every TE scenario that needs no operator attribute
// and compares with the independent oracle: the same set of optimal paths, the
// same one first, and the same shortest-path facts between positions on it.
func TestScenarioPaths(t *testing.T) {
	net := datasettest.Load(t, "srv6-labs-22")
	var reqs []scenarioRequest
	readJSON(t, filepath.Join(net.Dir, "scenarios", "requests.json"), "requests", &reqs)
	var res []scenarioResult
	readJSON(t, filepath.Join(net.Dir, "scenarios", "expected_paths.json"), "requests", &res)
	want := map[string]scenarioResult{}
	for _, r := range res {
		want[r.ID] = r
	}

	for _, rq := range reqs {
		if len(rq.IntentTemplate.Where) > 0 {
			continue // operator attributes: covered with the constraint engine
		}
		t.Run(rq.ID, func(t *testing.T) {
			native, err := net.Graph.Topology(graph.Selector{MT: 2, Algorithm: rq.IntentTemplate.Algorithm})
			if err != nil {
				t.Fatal(err)
			}
			cons := graph.Constraints{Always: []string{net.NodeKey[rq.Source], net.NodeKey[rq.Dest]}}
			if rq.IntentTemplate.Metric == "delay" && rq.IntentTemplate.Algorithm == 0 {
				cons.Cost = costByDelay
			}
			avoid := map[string]bool{}
			for _, n := range rq.IntentTemplate.Avoid {
				avoid[net.NodeKey[n]] = true
			}
			cons.KeepNode = func(n *topologypb.Node) bool { return !avoid[n.Key] }
			top := native.Constrain(cons)

			sidx, _ := top.Index(net.NodeKey[rq.Source])
			didx, _ := top.Index(net.NodeKey[rq.Dest])
			req := solvers.Request{Source: sidx, Destination: didx}
			for _, n := range rq.IntentTemplate.Include {
				i, _ := top.Index(net.NodeKey[n])
				req.Via = append(req.Via, i)
			}
			ps, err := solvers.SPF{}.Solve(context.Background(), top, req)
			exp := want[rq.ID]
			if exp.NoPath {
				if !errors.Is(err, solvers.ErrNoPath) {
					t.Fatalf("err = %v, want ErrNoPath", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got, wantKeys []string
			for _, p := range ps {
				got = append(got, pathKey(top, p))
			}
			for _, p := range exp.Paths {
				s := ""
				for _, n := range p.Nodes {
					s += net.NodeKey[n]
				}
				for _, h := range p.Hops {
					s += fmt.Sprintf("/%d.%d", h.Local, h.Remote)
				}
				wantKeys = append(wantKeys, s)
			}
			if strings.Join(got, "\n") != strings.Join(wantKeys, "\n") {
				t.Fatalf("paths differ (in order, so the first is rule 10's choice):\n got %v\nwant %v", got, wantKeys)
			}
			if ps[0].Cost != exp.Paths[0].Cost {
				t.Errorf("cost = %d, oracle says %d", ps[0].Cost, exp.Paths[0].Cost)
			}
			checkSegments(t, native, top, ps[0], exp)
		})
	}
}

// checkSegments compares the shortest-path facts between every pair of
// positions on the chosen path with the oracle's table: the shortest cost, how
// many shortest paths there are, and whether all of them survive the request's
// constraints. A uN segment is safe only if these say so.
func checkSegments(t *testing.T, native, constrained *graph.Topology, p solvers.Path, exp scenarioResult) {
	t.Helper()
	nodes := p.Nodes()
	for _, s := range exp.Segments {
		dag := solvers.ShortestDAG(native, nodes[s.From], nodes[s.To])
		if dag.Cost != s.ShortestCost {
			t.Errorf("segment %d-%d: shortest cost %d, oracle %d", s.From, s.To, dag.Cost, s.ShortestCost)
		}
		if n := len(dag.Paths(10000)); n != s.Count {
			t.Errorf("segment %d-%d: %d shortest paths, oracle %d", s.From, s.To, n, s.Count)
		}
		if dag.Unique() != (s.Count == 1) {
			t.Errorf("segment %d-%d: Unique() = %v with %d paths", s.From, s.To, dag.Unique(), s.Count)
		}
		all := true
		for _, e := range dag.Edges() {
			found := false
			for _, c := range constrained.Out(e.From) {
				if c.Link == e.Link {
					found = true
				}
			}
			all = all && found
		}
		if all != s.AllShortestOK {
			t.Errorf("segment %d-%d: all shortest paths valid = %v, oracle %v", s.From, s.To, all, s.AllShortestOK)
		}
	}
}
