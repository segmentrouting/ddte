// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/constraints"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// TestBasisCoversWhatTheAnswerDependsOn computes every TE scenario that has a
// path and checks that its basis holds every link of the best path, of its
// equal-cost alternatives, and of every native shortest path between the
// routers of the best path. The last is what keeps a removed equal-cost branch
// that the constraints had excluded (which decides uN against uA) from being
// missed.
func TestBasisCoversWhatTheAnswerDependsOn(t *testing.T) {
	for _, set := range []string{"srv6-labs-22", "srv6-labs-7-node-parallel", "ddte-7-node"} {
		nt := datasettest.Load(t, set)
		defs := nt.LoadScenarioAttributes(t)
		env, err := constraints.NewEnv(defs)
		if err != nil {
			t.Fatal(err)
		}
		eng := &compute.Engine{Graph: nt.Graph, Env: env, Solver: solvers.SPF{}, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
		for _, sc := range nt.Scenarios(t) {
			t.Run(set+"/"+sc.ID, func(t *testing.T) {
				prep, _, err := eng.Prepare(sc.IntentTemplate(nt))
				if err != nil {
					t.Fatal(err)
				}
				res, err := eng.Compute(t.Context(), compute.Request{
					Source: nt.NodeKey[sc.Source], Destination: nt.NodeKey[sc.Dest], IntentTemplate: prep,
					Exact: sc.Exactness(), Capabilities: sc.Capabilities(),
				})
				if err != nil {
					t.Skip("no path for this scenario")
				}
				b, ok := basisOf(res)
				if !ok {
					t.Fatal("no basis")
				}
				need := func(what, key string) {
					if _, in := b[key]; !in {
						t.Errorf("the basis lacks %s %s", what, key)
					}
				}
				for _, h := range res.Path.Hops {
					need("path link", h.Link.GetKey())
				}
				for _, i := range res.Path.Nodes() {
					need("path router", res.Topology.Node(i).GetKey())
				}
				for _, alt := range res.Alternatives {
					for _, h := range alt.Hops {
						need("alternative link", h.Link.GetKey())
					}
				}
				s, _ := res.Native.Index(nt.NodeKey[sc.Source])
				d, _ := res.Native.Index(nt.NodeKey[sc.Dest])
				for _, e := range solvers.ShortestDAG(res.Native, s, d).Edges() {
					need("native shortest-path link", e.Link.GetKey())
				}
			})
		}
	}
}

func TestBasisOfAPathTooLongToListIsNotListed(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-22")
	env, err := constraints.NewEnv(nt.LoadScenarioAttributes(t))
	if err != nil {
		t.Fatal(err)
	}
	eng := &compute.Engine{Graph: nt.Graph, Env: env, Solver: solvers.SPF{}, Now: time.Now}
	prep, _, _ := eng.Prepare(nt.Scenarios(t)[0].IntentTemplate(nt))
	res, err := eng.Compute(t.Context(), compute.Request{Source: nt.NodeKey["xrd01"], Destination: nt.NodeKey["xrd18"], IntentTemplate: prep, Capabilities: bothModes})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := basisOf(res); !ok {
		t.Fatal("a short path has no basis")
	}
	// Pad the path past the limit.
	for len(res.Path.Hops) <= maxBasisRouters {
		res.Path.Hops = append(res.Path.Hops, res.Path.Hops[0])
	}
	if _, ok := basisOf(res); ok {
		t.Error("a path through more than maxBasisRouters routers was listed")
	}
}
