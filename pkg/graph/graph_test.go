// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package graph_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/graph"
)

func u32(v uint32) *uint32 { return &v }

func node(key string, algos ...uint32) *topologypb.Node {
	return &topologypb.Node{Key: key, IgpRouterId: key, SrAlgorithms: algos}
}

func link(key, from, to string, mt, metric uint32) *topologypb.Link {
	return &topologypb.Link{Key: key, LocalNodeKey: from, RemoteNodeKey: to, MtId: mt, IgpMetric: metric}
}

// back is the other direction of l: its nodes swapped, its interface IDs
// swapped, and no attributes, so a Flex-Algo that needs an affinity does not
// admit it.
func back(l *topologypb.Link) *topologypb.Link {
	return &topologypb.Link{Key: l.Key + "~", LocalNodeKey: l.RemoteNodeKey, RemoteNodeKey: l.LocalNodeKey, MtId: l.MtId, IgpMetric: l.IgpMetric,
		LocalLinkId: l.RemoteLinkId, RemoteLinkId: l.LocalLinkId, LocalIp: l.RemoteIp, RemoteIp: l.LocalIp}
}

func el(msg any) *topologypb.Element {
	switch m := msg.(type) {
	case *topologypb.Node:
		return &topologypb.Element{Kind: &topologypb.Element_Node{Node: m}}
	case *topologypb.Link:
		return &topologypb.Element{Kind: &topologypb.Element_Link{Link: m}}
	}
	panic("unsupported element")
}

func change(seq uint64, op topologypb.ChangeOp, msg any) *topologypb.TopologyChange {
	return &topologypb.TopologyChange{Sequence: seq, Op: op, Element: el(msg)}
}

func asla(group uint32, apps ...topologypb.LinkApplication) *topologypb.LinkApplicationAttributes {
	return &topologypb.LinkApplicationAttributes{Applications: apps, AdminGroup: &group}
}

var flexApp = topologypb.LinkApplication_LINK_APPLICATION_FLEX_ALGO

func TestLoadAndApply(t *testing.T) {
	g := graph.New()
	if err := g.Load(5, []*topologypb.Element{el(node("a")), el(node("b")), el(link("ab", "a", "b", 2, 10)), el(back(link("ab", "a", "b", 2, 10)))}); err != nil {
		t.Fatal(err)
	}
	up, del := topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE
	if err := g.Apply(
		change(5, up, node("zz")), // at the snapshot's sequence: skipped
		change(6, up, node("c")),
		change(7, up, link("bc", "b", "c", 2, 5)),
		change(8, up, back(link("bc", "b", "c", 2, 5))),
		change(9, del, link("ab", "a", "b", 2, 10)),
		change(10, del, node("nobody")), // not held: not an error
	); err != nil {
		t.Fatal(err)
	}
	if g.Sequence() != 10 {
		t.Fatalf("sequence = %d", g.Sequence())
	}
	top, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	if top.Len() != 3 || len(top.Edges()) != 2 || top.Edges()[0].Link.Key != "bc" || top.Edges()[1].Link.Key != "bc~" {
		// ab is gone, and ba with it: nothing uses a link whose reverse is missing.
		t.Fatalf("topology has %d nodes and edges %v", top.Len(), top.Edges())
	}
	if _, ok := top.Index("zz"); ok {
		t.Fatal("a change at the snapshot's sequence was applied")
	}
	if err := g.Apply(&topologypb.TopologyChange{Sequence: 11, Element: el(node("d"))}); err == nil {
		t.Fatal("a change with no operation was accepted")
	}
}

func TestMTSeparatesTopologies(t *testing.T) {
	g := graph.New()
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")), el(link("v4", "a", "b", 0, 1)), el(back(link("v4", "a", "b", 0, 1))), el(link("v6", "a", "b", 2, 1)), el(back(link("v6", "a", "b", 2, 1)))})
	for mt, want := range map[uint32]string{0: "v4", 2: "v6"} {
		top, _ := g.Topology(graph.Selector{MT: mt})
		if es := top.Edges(); len(es) != 2 || es[0].Link.Key != want || es[1].Link.Key != want+"~" {
			t.Errorf("MT %d: edges %v, want %s", mt, es, want)
		}
	}
}

func TestFlexAlgoMembershipAndAffinity(t *testing.T) {
	fad := func(prio uint32, metric uint32, anyOf, all, excl []uint32) *topologypb.FlexAlgoDefinition {
		return &topologypb.FlexAlgoDefinition{Algorithm: 128, MetricType: metric, Priority: prio, IncludeAny: anyOf, IncludeAll: all, ExcludeAny: excl}
	}
	a, b, c := node("a", 0, 128), node("b", 0, 128), node("c", 0) // c does not take part in 128
	a.FlexAlgos = []*topologypb.FlexAlgoDefinition{fad(100, graph.MetricTypeIGP, []uint32{0b0110}, nil, []uint32{0b1000})}
	// A lower-priority definition elsewhere loses.
	b.FlexAlgos = []*topologypb.FlexAlgoDefinition{fad(10, graph.MetricTypeDelay, []uint32{0b0001}, nil, nil)}
	mk := func(key, to string, apps ...*topologypb.LinkApplicationAttributes) *topologypb.Link {
		l := link(key, "a", to, 2, 7)
		l.ApplicationAttributes = apps
		return l
	}
	links := []*topologypb.Link{
		mk("hit", "b", asla(0b0010, flexApp)),                                                   // shares a bit with include_any
		mk("miss", "b", asla(0b0001, flexApp)),                                                  // shares none
		mk("excluded", "b", asla(0b1010, flexApp)),                                              // has an excluded bit
		mk("other-app", "b", asla(0b0010, topologypb.LinkApplication_LINK_APPLICATION_RSVP_TE)), // not for Flex-Algo
		mk("any-app", "b", asla(0b0100)),                                                        // empty list: every application
		mk("no-asla", "b"),                                                                      // no affinity: fails an include rule
		mk("to-c", "c", asla(0b0010, flexApp)),                                                  // c is not a member
	}
	els := []*topologypb.Element{el(a), el(b), el(c)}
	for _, l := range links {
		els = append(els, el(l), el(back(l)))
	}
	g := graph.New()
	if err := g.Load(1, els); err != nil {
		t.Fatal(err)
	}
	top, err := g.Topology(graph.Selector{MT: 2, Algorithm: 128})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range top.Edges() {
		got = append(got, e.Link.Key)
	}
	if len(got) != 2 || got[0] != "any-app" || got[1] != "hit" {
		t.Fatalf("edges = %v, want [any-app hit]", got)
	}
	if top.Len() != 2 || top.Metric != graph.MetricTypeIGP {
		t.Fatalf("members = %d, metric = %d (the higher-priority definition is IGP)", top.Len(), top.Metric)
	}
	// Algorithm 0 sees every router and link of the MT.
	base, _ := g.Topology(graph.Selector{MT: 2})
	if base.Len() != 3 || len(base.Edges()) != 2*len(links) {
		t.Fatalf("algorithm 0: %d nodes, %d edges", base.Len(), len(base.Edges()))
	}
}

func TestFlexAlgoDefinitionChoice(t *testing.T) {
	def := func(prio, metric uint32) []*topologypb.FlexAlgoDefinition {
		return []*topologypb.FlexAlgoDefinition{{Algorithm: 128, Priority: prio, MetricType: metric}}
	}
	cases := []struct {
		name       string
		a, b       []*topologypb.FlexAlgoDefinition
		wantMetric uint32
	}{
		{"higher priority wins over a higher router ID", def(200, graph.MetricTypeIGP), def(100, graph.MetricTypeDelay), graph.MetricTypeIGP},
		{"equal priority: the higher router ID wins", def(100, graph.MetricTypeIGP), def(100, graph.MetricTypeDelay), graph.MetricTypeDelay},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := node("a", 128), node("b", 128)
			a.FlexAlgos, b.FlexAlgos = tc.a, tc.b
			g := graph.New()
			_ = g.Load(1, []*topologypb.Element{el(a), el(b)})
			// Nodes are held in a map, so repeat to cover its random order.
			for range 50 {
				top, err := g.Topology(graph.Selector{MT: 2, Algorithm: 128})
				if err != nil || top.Metric != tc.wantMetric {
					t.Fatalf("metric = %d (%v), want %d", top.Metric, err, tc.wantMetric)
				}
			}
		})
	}
}

func TestExtendedAdminGroupTakesPrecedence(t *testing.T) {
	a, b := node("a", 128), node("b", 128)
	a.FlexAlgos = []*topologypb.FlexAlgoDefinition{{Algorithm: 128, IncludeAny: []uint32{0b10}}}
	l := link("l", "a", "b", 2, 1)
	// The legacy group has no matching bit; the extended group does.
	attrs := asla(0b01, flexApp)
	attrs.ExtendedAdminGroup = []uint32{0b10}
	l.ApplicationAttributes = []*topologypb.LinkApplicationAttributes{attrs}
	g := graph.New()
	_ = g.Load(1, []*topologypb.Element{el(a), el(b), el(l), el(back(l))})
	top, _ := g.Topology(graph.Selector{MT: 2, Algorithm: 128})
	if len(top.Edges()) != 1 {
		t.Fatal("the extended admin group was not preferred")
	}
}

func TestFlexAlgoErrors(t *testing.T) {
	cases := map[string]*topologypb.FlexAlgoDefinition{
		"no definition":    nil,
		"unknown metric":   {Algorithm: 128, MetricType: 9},
		"calculation type": {Algorithm: 128, MetricType: 1, CalculationType: 1},
	}
	for name, d := range cases {
		t.Run(name, func(t *testing.T) {
			n := node("a", 128)
			if d != nil {
				n.FlexAlgos = []*topologypb.FlexAlgoDefinition{d}
			}
			g := graph.New()
			_ = g.Load(1, []*topologypb.Element{el(n)})
			if _, err := g.Topology(graph.Selector{MT: 2, Algorithm: 128}); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestAbsentDelayMeansNoLink(t *testing.T) {
	n1, n2 := node("a", 0, 128), node("b", 0, 128)
	n1.FlexAlgos = []*topologypb.FlexAlgoDefinition{{Algorithm: 128, MetricType: graph.MetricTypeDelay, IncludeAny: []uint32{1}}}
	with, without := link("with", "a", "b", 2, 1), link("without", "a", "b", 2, 1)
	with.DelayUs = u32(0) // zero is a real delay; absent is different
	with.ApplicationAttributes = []*topologypb.LinkApplicationAttributes{asla(1, flexApp)}
	without.ApplicationAttributes = []*topologypb.LinkApplicationAttributes{asla(1, flexApp)}
	g := graph.New()
	_ = g.Load(1, []*topologypb.Element{el(n1), el(n2), el(with), el(without), el(back(with)), el(back(without))})
	top, err := g.Topology(graph.Selector{MT: 2, Algorithm: 128})
	if err != nil {
		t.Fatal(err)
	}
	if es := top.Edges(); len(es) != 1 || es[0].Link.Key != "with" || es[0].Cost != 0 {
		t.Fatalf("edges = %v", es)
	}
}

func TestConstrain(t *testing.T) {
	g := graph.New()
	_ = g.Load(1, []*topologypb.Element{
		el(node("a")), el(node("b")), el(node("c")),
		el(link("ab", "a", "b", 2, 1)), el(link("bc", "b", "c", 2, 2)), el(link("ac", "a", "c", 2, 9)),
		el(back(link("ab", "a", "b", 2, 1))), el(back(link("bc", "b", "c", 2, 2))), el(back(link("ac", "a", "c", 2, 9))),
	})
	top, _ := g.Topology(graph.Selector{MT: 2})
	ia, _ := top.Index("a")

	t.Run("a dropped router takes its links with it", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{KeepNode: func(n *topologypb.Node) bool { return n.Key != "b" }})
		if _, ok := n.Index("b"); ok || len(n.Edges()) != 2 || n.Edges()[0].Link.Key != "ac" {
			t.Fatalf("edges = %v", n.Edges())
		}
		if i, _ := n.Index("c"); i != 2 {
			t.Fatal("indexes changed")
		}
	})
	t.Run("endpoints cannot be dropped", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{KeepNode: func(*topologypb.Node) bool { return false }, Always: []string{"a", "c"}})
		if _, ok := n.Index("a"); !ok || len(n.Edges()) != 2 {
			t.Fatalf("edges = %v", n.Edges())
		}
	})
	t.Run("cost replaces and can remove", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{Cost: func(l *topologypb.Link) (uint64, bool) { return uint64(l.IgpMetric) * 10, l.Key != "bc" }})
		if len(n.Edges()) != 5 || n.Metric != graph.MetricCustom {
			t.Fatalf("edges = %v, metric = %d", n.Edges(), n.Metric)
		}
		if n.Out(ia)[0].Cost != 10 {
			t.Fatalf("cost = %d", n.Out(ia)[0].Cost)
		}
	})
	t.Run("the original is untouched", func(t *testing.T) {
		if len(top.Edges()) != 6 {
			t.Fatalf("original has %d edges", len(top.Edges()))
		}
	})
}

func TestOrdering(t *testing.T) {
	a, b := &topologypb.Node{DomainId: 0, IgpRouterId: "0000.0000.0009"}, &topologypb.Node{DomainId: 0, IgpRouterId: "0000.0000.0010"}
	if !graph.NodeLess(a, b) || graph.NodeLess(b, a) {
		t.Fatal("nodes order by router ID")
	}
	l9 := &topologypb.Link{Key: "z", LocalLinkId: u32(9), RemoteLinkId: u32(1)}
	l10 := &topologypb.Link{Key: "a", LocalLinkId: u32(10), RemoteLinkId: u32(1)}
	if !graph.LinkLess(l9, l10) {
		t.Fatal("link IDs compare numerically, so 9 sorts before 10")
	}
	same := &topologypb.Link{Key: "b", LocalLinkId: u32(9), RemoteLinkId: u32(1)}
	if !graph.LinkLess(same, l9) == !graph.LinkLess(l9, same) { // a key breaks the tie
		t.Fatal("equal IDs must fall back to the key")
	}
}

// --- The real dataset ---------------------------------------------------------

const ds = "srv6-labs-22"

// TestDatasetTopologies checks the derived topologies against the manifest and
// against the independent oracle: every hop the oracle reports must be an edge
// of the topology the request is computed in, with the oracle's cost.
func TestDatasetTopologies(t *testing.T) {
	net := datasettest.Load(t, ds)
	g, names := net.Graph, net.NodeKey
	m, err := dataset.LoadManifest(filepath.Join(net.Dir, "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	base, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	if base.Len() != m.Model.IGPRouters || len(base.Edges()) != m.Model.ISISLinks.MT2 {
		t.Fatalf("algorithm 0: %d routers and %d links; manifest says %d and %d", base.Len(), len(base.Edges()), m.Model.IGPRouters, m.Model.ISISLinks.MT2)
	}
	for algo, want := range m.Model.SRv6SIDsByAlgorithm {
		if algo == 0 {
			continue
		}
		top, err := g.Topology(graph.Selector{MT: 2, Algorithm: uint32(algo)})
		if err != nil {
			t.Fatalf("algorithm %d: %v", algo, err)
		}
		if top.Len() != want {
			t.Errorf("algorithm %d has %d routers, want %d (the routers with a uN in it)", algo, top.Len(), want)
		}
	}

	raw, err := os.ReadFile(filepath.Join(net.Dir, "scenarios", "expected_paths.json"))
	if err != nil {
		t.Fatal(err)
	}
	var exp struct {
		Requests []struct {
			ID        string `json:"id"`
			Algorithm uint32 `json:"algorithm"`
			Metric    string `json:"metric"`
			Paths     []struct {
				Hops []struct {
					From, To string
					Local    uint32 `json:"local_link_id"`
					Remote   uint32 `json:"remote_link_id"`
					Cost     uint64
				}
			}
		}
	}
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatal(err)
	}
	for _, r := range exp.Requests {
		t.Run(r.ID, func(t *testing.T) {
			top, err := g.Topology(graph.Selector{MT: 2, Algorithm: r.Algorithm})
			if err != nil {
				t.Fatal(err)
			}
			if r.Algorithm == 0 && r.Metric == "delay" {
				top = top.Constrain(graph.Constraints{Cost: func(l *topologypb.Link) (uint64, bool) {
					if l.DelayUs == nil {
						return 0, false
					}
					return uint64(*l.DelayUs), true
				}})
			}
			for _, p := range r.Paths {
				for _, h := range p.Hops {
					i, ok := top.Index(names[h.From])
					if !ok {
						t.Fatalf("%s is not in the topology", h.From)
					}
					found := false
					for _, e := range top.Out(i) {
						l := e.Link
						if l.RemoteNodeKey == names[h.To] && l.LocalLinkId != nil && *l.LocalLinkId == h.Local && l.RemoteLinkId != nil && *l.RemoteLinkId == h.Remote {
							found = true
							if e.Cost != h.Cost {
								t.Errorf("%s->%s link %d: cost %d, oracle says %d", h.From, h.To, h.Local, e.Cost, h.Cost)
							}
						}
					}
					if !found {
						t.Errorf("%s->%s link %d/%d is not an edge", h.From, h.To, h.Local, h.Remote)
					}
				}
			}
		})
	}
}

func TestApplyDelta(t *testing.T) {
	g := graph.New()
	if err := g.Load(5, []*topologypb.Element{el(node("a")), el(node("b")), el(link("ab", "a", "b", 2, 10)), el(back(link("ab", "a", "b", 2, 10)))}); err != nil {
		t.Fatal(err)
	}
	up, del := topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE
	adv := &topologypb.PrefixAdvertisement{Key: "p@a", AdvertiserKey: "a", PrefixKey: "p"}

	tests := []struct {
		name                     string
		changes                  []*topologypb.TopologyChange
		added, modified, removed []string
		prefixes, empty          bool
		seq                      uint64
	}{
		{"an identical upsert changes nothing", []*topologypb.TopologyChange{change(6, up, link("ab", "a", "b", 2, 10))}, nil, nil, nil, false, true, 6},
		{"a new link is added", []*topologypb.TopologyChange{change(7, up, link("bc", "b", "a", 3, 5))}, []string{"bc"}, nil, nil, false, false, 7},
		{"a changed metric is modified", []*topologypb.TopologyChange{change(8, up, link("ab", "a", "b", 2, 11))}, nil, []string{"ab"}, nil, false, false, 8},
		{"a delete removes", []*topologypb.TopologyChange{change(9, del, link("bc", "b", "a", 3, 5))}, nil, nil, []string{"bc"}, false, false, 9},
		{"a delete of what is not held is nothing", []*topologypb.TopologyChange{change(10, del, node("nobody"))}, nil, nil, nil, false, true, 10},
		{"a stale change is skipped", []*topologypb.TopologyChange{change(10, up, node("zz"))}, nil, nil, nil, false, true, 10},
		{"a node is added", []*topologypb.TopologyChange{change(11, up, node("c"))}, []string{"c"}, nil, nil, false, false, 11},
		{"a prefix advertisement is reported without a key", []*topologypb.TopologyChange{{Sequence: 12, Op: up, Element: &topologypb.Element{Kind: &topologypb.Element_PrefixAdvertisement{PrefixAdvertisement: adv}}}}, nil, nil, nil, true, false, 12},
		{"one batch, several kinds", []*topologypb.TopologyChange{change(13, up, node("d")), change(14, up, link("ab", "a", "b", 2, 12)), change(15, del, node("d"))}, []string{"d"}, []string{"ab"}, []string{"d"}, false, false, 15},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, err := g.ApplyDelta(tc.changes...)
			if err != nil {
				t.Fatal(err)
			}
			eq := func(got, want []string) bool { return strings.Join(got, ",") == strings.Join(want, ",") }
			if !eq(d.Added, tc.added) || !eq(d.Modified, tc.modified) || !eq(d.Removed, tc.removed) || d.Prefixes != tc.prefixes || d.Empty() != tc.empty || d.Sequence != tc.seq {
				t.Errorf("delta %+v", d)
			}
		})
	}
	if _, err := g.ApplyDelta(&topologypb.TopologyChange{Sequence: 99, Element: el(node("x"))}); err == nil {
		t.Error("a change with no operation was accepted")
	}
}

func edgeKeys(t *testing.T, g *graph.Graph, sel graph.Selector) string {
	t.Helper()
	top, err := g.Topology(sel)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, e := range top.Edges() {
		keys = append(keys, e.Link.Key)
	}
	return strings.Join(keys, ",")
}

// IS-IS uses a link only when both ends report it, and the two directions of
// a link are withdrawn separately, so a one-way link must not be computed over.
func TestAOneWayLinkIsNotUsed(t *testing.T) {
	fa := func(l *topologypb.Link) *topologypb.Link {
		l.ApplicationAttributes = []*topologypb.LinkApplicationAttributes{asla(1, flexApp)}
		return l
	}
	a, b := node("a", 0, 128), node("b", 0, 128)
	a.FlexAlgos = []*topologypb.FlexAlgoDefinition{{Algorithm: 128, IncludeAny: []uint32{1}}}
	ab, ba := fa(link("ab", "a", "b", 2, 1)), fa(link("ba", "b", "a", 2, 1))
	ab4 := link("ab4", "a", "b", 0, 1) // an IPv4 link whose reverse is IPv6 only
	load := func(els ...*topologypb.Link) *graph.Graph {
		g := graph.New()
		out := []*topologypb.Element{el(a), el(b)}
		for _, l := range els {
			out = append(out, el(l))
		}
		if err := g.Load(1, out); err != nil {
			t.Fatal(err)
		}
		return g
	}
	cases := []struct {
		name string
		g    *graph.Graph
		sel  graph.Selector
		want string
	}{
		{"both directions, algorithm 0", load(ab, ba), graph.Selector{MT: 2}, "ab,ba"},
		{"one direction, algorithm 0", load(ab), graph.Selector{MT: 2}, ""},
		{"both directions, Flex-Algo", load(ab, ba), graph.Selector{MT: 2, Algorithm: 128}, "ab,ba"},
		{"one direction, Flex-Algo", load(ab), graph.Selector{MT: 2, Algorithm: 128}, ""},
		{"the reverse in another MT does not count", load(ab4, ba), graph.Selector{MT: 0}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := edgeKeys(t, tc.g, tc.sel); got != tc.want {
				t.Fatalf("edges = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParallelLinksArePairedByInterface(t *testing.T) {
	mk := func(key, from, to string, local, remote uint32) *topologypb.Link {
		l := link(key, from, to, 2, 1)
		l.LocalLinkId, l.RemoteLinkId = u32(local), u32(remote)
		return l
	}
	g := graph.New()
	// Two parallel links, 1-to-1 and 2-to-2; the second has lost its reverse,
	// and the third pairs with nothing because its IDs do not match.
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")),
		el(mk("ab1", "a", "b", 1, 1)), el(mk("ba1", "b", "a", 1, 1)),
		el(mk("ab2", "a", "b", 2, 2)), el(mk("ab3", "a", "b", 3, 9)), el(mk("ba3", "b", "a", 3, 3))})
	if got := edgeKeys(t, g, graph.Selector{MT: 2}); got != "ab1,ba1" {
		t.Fatalf("edges = %q", got)
	}
	// Without interface IDs, addresses tell the parallel links apart.
	ip := func(key, from, to, local, remote string) *topologypb.Link {
		l := link(key, from, to, 2, 1)
		l.LocalIp, l.RemoteIp = local, remote
		return l
	}
	g = graph.New()
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")),
		el(ip("ab1", "a", "b", "10.0.0.1", "10.0.0.2")), el(ip("ba1", "b", "a", "10.0.0.2", "10.0.0.1")),
		el(ip("ab2", "a", "b", "10.0.1.1", "10.0.1.2"))})
	if got := edgeKeys(t, g, graph.Selector{MT: 2}); got != "ab1,ba1" {
		t.Fatalf("edges by address = %q", got)
	}
}

// Withdrawing one direction takes the other out of use, and the delta says so:
// a consumer recomputes the paths that used a link when its key is removed.
func TestWithdrawingOneDirectionRemovesTheOther(t *testing.T) {
	g := graph.New()
	ab, ba := link("ab", "a", "b", 2, 1), link("ba", "b", "a", 2, 1)
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")), el(ab), el(ba)})
	del, up := topologypb.ChangeOp_CHANGE_OP_DELETE, topologypb.ChangeOp_CHANGE_OP_UPSERT
	d, err := g.ApplyDelta(change(2, del, ba))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(d.Removed, ",") != "ab,ba" {
		t.Fatalf("removed = %v, want ab and ba", d.Removed)
	}
	if got := edgeKeys(t, g, graph.Selector{MT: 2}); got != "" {
		t.Fatalf("edges after the withdrawal = %q", got)
	}
	// The reverse comes back: the link is usable again, and that is an Added.
	d, _ = g.ApplyDelta(change(3, up, ba))
	if strings.Join(d.Added, ",") != "ba" {
		t.Fatalf("added = %v", d.Added)
	}
	if got := edgeKeys(t, g, graph.Selector{MT: 2}); got != "ab,ba" {
		t.Fatalf("edges after its return = %q", got)
	}
	// A link that never had a reverse reports only itself.
	d, _ = g.ApplyDelta(change(4, up, link("ac", "a", "c", 2, 1)), change(5, del, link("ac", "a", "c", 2, 1)))
	if strings.Join(d.Removed, ",") != "ac" {
		t.Fatalf("removed = %v", d.Removed)
	}
}

func TestWithdrawingBothDirectionsNamesEachOnce(t *testing.T) {
	g := graph.New()
	ab, ba := link("ab", "a", "b", 2, 1), link("ba", "b", "a", 2, 1)
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")), el(ab), el(ba)})
	del := topologypb.ChangeOp_CHANGE_OP_DELETE
	d, _ := g.ApplyDelta(change(2, del, ab), change(3, del, ba))
	if strings.Join(d.Removed, ",") != "ba,ab" {
		t.Fatalf("removed = %v", d.Removed)
	}
}

func TestElementsAreWhatASnapshotWouldCarry(t *testing.T) {
	g := graph.New()
	in := []*topologypb.Element{
		{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: "n2", Name: "b"}}},
		{Kind: &topologypb.Element_Node{Node: &topologypb.Node{Key: "n1", Name: "a"}}},
		{Kind: &topologypb.Element_Link{Link: &topologypb.Link{Key: "l1", LocalNodeKey: "n1", RemoteNodeKey: "n2"}}},
		{Kind: &topologypb.Element_Prefix{Prefix: &topologypb.Prefix{Key: "p1", Prefix: "10.0.0.0", Length: 24}}},
	}
	if err := g.Load(5, in); err != nil {
		t.Fatal(err)
	}
	out := g.Elements()
	if len(out) != 4 || out[0].GetNode().GetKey() != "n1" || out[1].GetNode().GetKey() != "n2" || out[2].GetLink() == nil || out[3].GetPrefix() == nil {
		t.Fatalf("elements %v", out)
	}
	out[0].GetNode().Name = "changed"
	if g.Elements()[0].GetNode().GetName() != "a" {
		t.Error("an element handed out aliases the graph's own")
	}
	g2 := graph.New()
	if err := g2.Load(5, out); err != nil || len(g2.Elements()) != 4 {
		t.Errorf("elements do not load back: %v", err)
	}
}
