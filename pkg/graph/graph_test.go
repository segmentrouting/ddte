// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package graph_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	topologypb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/topology/v1alpha1"
	"github.com/segmentrouting/dsdn/internal/dataset"
	"github.com/segmentrouting/dsdn/internal/datasettest"
	"github.com/segmentrouting/dsdn/pkg/graph"
)

func u32(v uint32) *uint32 { return &v }

func node(key string, algos ...uint32) *topologypb.Node {
	return &topologypb.Node{Key: key, IgpRouterId: key, SrAlgorithms: algos}
}

func link(key, from, to string, mt, metric uint32) *topologypb.Link {
	return &topologypb.Link{Key: key, LocalNodeKey: from, RemoteNodeKey: to, MtId: mt, IgpMetric: metric}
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
	if err := g.Load(5, []*topologypb.Element{el(node("a")), el(node("b")), el(link("ab", "a", "b", 2, 10))}); err != nil {
		t.Fatal(err)
	}
	up, del := topologypb.ChangeOp_CHANGE_OP_UPSERT, topologypb.ChangeOp_CHANGE_OP_DELETE
	if err := g.Apply(
		change(5, up, node("zz")), // at the snapshot's sequence: skipped
		change(6, up, node("c")),
		change(7, up, link("bc", "b", "c", 2, 5)),
		change(8, del, link("ab", "a", "b", 2, 10)),
		change(9, del, node("nobody")), // not held: not an error
	); err != nil {
		t.Fatal(err)
	}
	if g.Sequence() != 9 {
		t.Fatalf("sequence = %d", g.Sequence())
	}
	top, err := g.Topology(graph.Selector{MT: 2})
	if err != nil {
		t.Fatal(err)
	}
	if top.Len() != 3 || len(top.Edges()) != 1 || top.Edges()[0].Link.Key != "bc" {
		t.Fatalf("topology has %d nodes and edges %v", top.Len(), top.Edges())
	}
	if _, ok := top.Index("zz"); ok {
		t.Fatal("a change at the snapshot's sequence was applied")
	}
	if err := g.Apply(&topologypb.TopologyChange{Sequence: 10, Element: el(node("d"))}); err == nil {
		t.Fatal("a change with no operation was accepted")
	}
}

func TestMTSeparatesTopologies(t *testing.T) {
	g := graph.New()
	_ = g.Load(1, []*topologypb.Element{el(node("a")), el(node("b")), el(link("v4", "a", "b", 0, 1)), el(link("v6", "a", "b", 2, 1))})
	for mt, want := range map[uint32]string{0: "v4", 2: "v6"} {
		top, _ := g.Topology(graph.Selector{MT: mt})
		if es := top.Edges(); len(es) != 1 || es[0].Link.Key != want {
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
		els = append(els, el(l))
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
	if base.Len() != 3 || len(base.Edges()) != len(links) {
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
	_ = g.Load(1, []*topologypb.Element{el(a), el(b), el(l)})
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
	_ = g.Load(1, []*topologypb.Element{el(n1), el(n2), el(with), el(without)})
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
	})
	top, _ := g.Topology(graph.Selector{MT: 2})
	ia, _ := top.Index("a")

	t.Run("a dropped router takes its links with it", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{KeepNode: func(n *topologypb.Node) bool { return n.Key != "b" }})
		if _, ok := n.Index("b"); ok || len(n.Edges()) != 1 || n.Edges()[0].Link.Key != "ac" {
			t.Fatalf("edges = %v", n.Edges())
		}
		if i, _ := n.Index("c"); i != 2 {
			t.Fatal("indexes changed")
		}
	})
	t.Run("endpoints cannot be dropped", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{KeepNode: func(*topologypb.Node) bool { return false }, Always: []string{"a", "c"}})
		if _, ok := n.Index("a"); !ok || len(n.Edges()) != 1 {
			t.Fatalf("edges = %v", n.Edges())
		}
	})
	t.Run("cost replaces and can remove", func(t *testing.T) {
		n := top.Constrain(graph.Constraints{Cost: func(l *topologypb.Link) (uint64, bool) { return uint64(l.IgpMetric) * 10, l.Key != "bc" }})
		if len(n.Edges()) != 2 || n.Metric != graph.MetricCustom {
			t.Fatalf("edges = %v, metric = %d", n.Edges(), n.Metric)
		}
		if n.Out(ia)[0].Cost != 10 {
			t.Fatalf("cost = %d", n.Out(ia)[0].Cost)
		}
	})
	t.Run("the original is untouched", func(t *testing.T) {
		if len(top.Edges()) != 6/2 {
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
	if err := g.Load(5, []*topologypb.Element{el(node("a")), el(node("b")), el(link("ab", "a", "b", 2, 10))}); err != nil {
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
