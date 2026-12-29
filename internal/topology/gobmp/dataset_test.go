// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package gobmp

import (
	"encoding/json"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/dataset"
	"github.com/segmentrouting/ddte/internal/topology"
)

var datasets = []string{"srv6-labs-22", "srv6-labs-7-node", "srv6-labs-7-node-parallel", "ddte-7-node"}

func datasetDir(name string) string {
	return filepath.Join("..", "..", "..", "lab", "datasets", name)
}

// load reads a dataset's GoBMP messages in publish order.
func load(t testing.TB, name string) []topology.Message {
	t.Helper()
	var msgs []topology.Message
	for _, tp := range dataset.Topics() {
		err := dataset.EachMessage(filepath.Join(datasetDir(name), "gobmp", dataset.FileName(tp.Name)), func(b []byte) error {
			msgs = append(msgs, topology.Message{Topic: tp.Name, Payload: append([]byte(nil), b...)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return msgs
}

func feed(t testing.TB, n *Normalizer, msgs []topology.Message) []topology.Change {
	t.Helper()
	var all []topology.Change
	for _, m := range msgs {
		ch, err := n.Apply(m)
		if err != nil {
			t.Fatalf("%s: %v", m.Topic, err)
		}
		all = append(all, ch...)
	}
	return all
}

func sameElements(a, b []*topologypb.Element) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !proto.Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

// TestMatchesManifest checks the normalized state against the counts the
// manifest records, which were computed independently from the raw messages.
func TestMatchesManifest(t *testing.T) {
	for _, name := range datasets {
		t.Run(name, func(t *testing.T) {
			m, err := dataset.LoadManifest(filepath.Join(datasetDir(name), "manifest.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			n := New(nil)
			feed(t, n, load(t, name))

			var nodes, bgpNodes, epe, noDelay int
			links := map[uint32]int{}
			sids := map[int]int{}
			for _, e := range n.Elements() {
				switch k := e.GetKind().(type) {
				case *topologypb.Element_Node:
					nodes++
					for _, s := range k.Node.NodeSids {
						sids[int(s.Algorithm)]++
					}
				case *topologypb.Element_BgpNode:
					bgpNodes++
				case *topologypb.Element_BgpPeeringLink:
					for _, s := range k.BgpPeeringLink.Sources {
						if s == topologypb.PeeringSource_PEERING_SOURCE_BGP_LS_EPE {
							epe++
						}
					}
				case *topologypb.Element_Link:
					links[k.Link.MtId]++
					if k.Link.DelayUs == nil {
						noDelay++
					}
				}
			}
			want := m.Model
			if nodes != want.IGPRouters {
				t.Errorf("nodes = %d, want %d", nodes, want.IGPRouters)
			}
			if links[0] != want.ISISLinks.MT0 || links[2] != want.ISISLinks.MT2 {
				t.Errorf("links MT0/MT2 = %d/%d, want %d/%d", links[0], links[2], want.ISISLinks.MT0, want.ISISLinks.MT2)
			}
			if noDelay != want.ISISLinksWithoutDelay {
				t.Errorf("links without delay = %d, want %d", noDelay, want.ISISLinksWithoutDelay)
			}
			if epe != want.EPEPeeringLinks {
				t.Errorf("EPE peering links = %d, want %d", epe, want.EPEPeeringLinks)
			}
			if bgpNodes != want.BGPNodes {
				t.Errorf("BGP nodes = %d, want %d", bgpNodes, want.BGPNodes)
			}
			for alg, c := range want.SRv6SIDsByAlgorithm {
				if sids[alg] != c {
					t.Errorf("uN SIDs for algorithm %d = %d, want %d", alg, sids[alg], c)
				}
			}
		})
	}
}

// TestReplayTwiceChangesNothing and TestArrivalOrderDoesNotMatter are the
// adapter-level half of "replaying twice changes nothing": the normalized
// state is a function of the raw records, not of when or how often they came.
func TestReplayTwiceChangesNothing(t *testing.T) {
	for _, name := range datasets {
		t.Run(name, func(t *testing.T) {
			msgs := load(t, name)
			n := New(nil)
			feed(t, n, msgs)
			before := n.Elements()
			if len(before) == 0 {
				t.Fatal("no elements")
			}
			if again := feed(t, n, msgs); len(again) != 0 {
				t.Fatalf("second replay produced %d changes, first: %v", len(again), again[0].Element)
			}
			if !sameElements(before, n.Elements()) {
				t.Fatal("state changed on replay")
			}
		})
	}
}

func TestArrivalOrderDoesNotMatter(t *testing.T) {
	for _, name := range datasets {
		t.Run(name, func(t *testing.T) {
			msgs := load(t, name)
			ref := New(nil)
			feed(t, ref, msgs)
			for seed := int64(1); seed <= 3; seed++ {
				shuffled := append([]topology.Message(nil), msgs...)
				rand.New(rand.NewSource(seed)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
				n := New(nil)
				feed(t, n, shuffled)
				if !sameElements(ref.Elements(), n.Elements()) {
					t.Fatalf("seed %d: state differs from file order", seed)
				}
			}
		})
	}
}

// TestAgainstJalapenoGraph compares against Jalapeno's derived collections
// where the rules agree: the node set, and for each IPv6 link its endpoints
// and its number of uA SIDs.
func TestAgainstJalapenoGraph(t *testing.T) {
	const name = "srv6-labs-22"
	n := New(nil)
	feed(t, n, load(t, name))

	read := func(file string) []map[string]any {
		b, err := os.ReadFile(filepath.Join(datasetDir(name), "arango", file))
		if err != nil {
			t.Fatal(err)
		}
		var l []map[string]any
		if err := json.Unmarshal(b, &l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	routerOf := func(id any) string { // "igp_node/2_0_0_0000.0000.0015" -> "0000.0000.0015"
		s := id.(string)
		return s[strings.LastIndex(s, "_")+1:]
	}

	jNodes := map[string]bool{}
	for _, d := range read("igp_node.json") {
		jNodes[d["igp_router_id"].(string)] = true
	}
	ours := map[string]bool{}
	type edge struct {
		from, to string
		id       uint32
	}
	ourLinks := map[edge]int{}
	for _, e := range n.Elements() {
		switch k := e.GetKind().(type) {
		case *topologypb.Element_Node:
			ours[k.Node.IgpRouterId] = true
		case *topologypb.Element_Link:
			if k.Link.MtId == 2 {
				ourLinks[edge{routerOf(k.Link.LocalNodeKey), routerOf(k.Link.RemoteNodeKey), *k.Link.LocalLinkId}] = len(k.Link.EndxSids)
			}
		}
	}
	if len(ours) != len(jNodes) {
		t.Fatalf("nodes: %d, Jalapeno has %d", len(ours), len(jNodes))
	}
	for r := range jNodes {
		if !ours[r] {
			t.Errorf("node %s is in Jalapeno's graph but not ours", r)
		}
	}
	matched := 0
	for _, d := range read("igpv6_graph.json") {
		id, ok := d["local_link_id"].(float64)
		if !ok {
			continue
		}
		e := edge{routerOf(d["_from"]), routerOf(d["_to"]), uint32(id)}
		want, found := ourLinks[e]
		if !found {
			continue // Jalapeno's v6 graph also holds links our rules place in MT 0
		}
		matched++
		sids, _ := d["srv6_endx_sid"].([]any)
		if got := len(sids); got != want {
			t.Errorf("link %v: %d uA SIDs, Jalapeno has %d", e, want, got)
		}
	}
	if matched != len(ourLinks) {
		t.Errorf("matched %d of our %d MT 2 links in Jalapeno's graph", matched, len(ourLinks))
	}
}
