// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package compute_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/constraints"
	"github.com/segmentrouting/ddte/pkg/encoders"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

type scenarioExpectation struct {
	ID       string `json:"id"`
	Error    string `json:"error"`
	Carriers []struct {
		Algorithm uint32 `json:"algorithm"`
		Carrier   string `json:"carrier"`
		SIDs      []struct {
			Kind        string `json:"kind"`
			Node        string `json:"node"`
			LocalLinkID uint32 `json:"local_link_id"`
			Protected   bool   `json:"protected"`
			SID         string `json:"sid"`
		} `json:"sids"`
	} `json:"carriers"`
}

type scenarioPaths struct {
	ID     string `json:"id"`
	NoPath bool   `json:"no_path"`
	Chosen struct {
		Nodes []string `json:"nodes"`
		Hops  []struct {
			Local  uint32 `json:"local_link_id"`
			Remote uint32 `json:"remote_link_id"`
		} `json:"hops"`
	} `json:"chosen"`
}

// TestScenarios computes every TE scenario through the whole library (intent template,
// constraint engine, solver, encoder) and compares the result with the
// independent oracle's path and the hand-derived carrier or error.
func TestScenarios(t *testing.T) {
	for _, set := range []string{"srv6-labs-22", "srv6-labs-7-node-parallel", "ddte-7-node"} {
		t.Run(set, func(t *testing.T) {
			net := datasettest.Load(t, set)
			dir := filepath.Join(net.Dir, "scenarios")
			defs := net.LoadScenarioAttributes(t)
			env, err := constraints.NewEnv(defs)
			if err != nil {
				t.Fatal(err)
			}
			eng := &compute.Engine{Graph: net.Graph, Env: env, Solver: solvers.SPF{}, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}

			var exps []scenarioExpectation
			var paths []scenarioPaths
			reqs := net.Scenarios(t)
			datasettest.ReadScenarioField(t, filepath.Join(dir, "expected_carriers.json"), "requests", &exps)
			datasettest.ReadScenarioField(t, filepath.Join(dir, "expected_paths.json"), "requests", &paths)

			for i, rq := range reqs {
				exp, want := exps[i], paths[i]
				if exp.ID != rq.ID || want.ID != rq.ID {
					t.Fatalf("scenario files disagree on request %d: %s, %s, %s", i, rq.ID, exp.ID, want.ID)
				}
				t.Run(rq.ID, func(t *testing.T) {
					run(t, net, eng, rq, exp, want)
				})
			}
		})
	}
}

func run(t *testing.T, net *datasettest.Net, eng *compute.Engine, rq datasettest.Scenario, exp scenarioExpectation, want scenarioPaths) {
	t.Helper()
	p := rq.IntentTemplate(net)
	prepared, _, err := eng.Prepare(p)
	if err != nil {
		t.Fatal(err)
	}
	caps := rq.Capabilities()
	res, err := eng.Compute(context.Background(), compute.Request{
		Source: net.NodeKey[rq.Source], Destination: net.NodeKey[rq.Dest],
		IntentTemplate: prepared, Exact: rq.Exactness(), Capabilities: caps,
	})

	switch exp.Error {
	case "NO_PATH":
		if !errors.Is(err, compute.ErrNoPath) {
			t.Fatalf("err = %v, want NO_PATH", err)
		}
		return
	case "CAPABILITY_INSUFFICIENT":
		var ce *encoders.CapabilityError
		if !errors.As(err, &ce) {
			t.Fatalf("err = %v, want a CapabilityError", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}

	// The path is the oracle's chosen one.
	var got []string
	for _, i := range res.Path.Nodes() {
		got = append(got, res.Topology.Node(i).Name)
	}
	if strings.Join(got, ",") != strings.Join(want.Chosen.Nodes, ",") {
		t.Errorf("path %v, oracle %v", got, want.Chosen.Nodes)
	}
	for i, h := range res.Path.Hops {
		if i < len(want.Chosen.Hops) && (*h.Link.LocalLinkId != want.Chosen.Hops[i].Local || *h.Link.RemoteLinkId != want.Chosen.Hops[i].Remote) {
			t.Errorf("hop %d uses link %d/%d, oracle %d/%d", i, *h.Link.LocalLinkId, *h.Link.RemoteLinkId, want.Chosen.Hops[i].Local, want.Chosen.Hops[i].Remote)
		}
	}

	// The carrier is the hand-derived one.
	if len(exp.Carriers) != len(res.Encoding.Carriers) {
		t.Fatalf("%d carriers, want %d", len(res.Encoding.Carriers), len(exp.Carriers))
	}
	for i, c := range exp.Carriers {
		g := res.Encoding.Carriers[i]
		if g.Address.String() != c.Carrier || g.Algorithm != c.Algorithm {
			t.Errorf("carrier %d is %s (algorithm %d), want %s (algorithm %d)", i, g.Address, g.Algorithm, c.Carrier, c.Algorithm)
		}
		if len(g.SIDs) != len(c.SIDs) {
			t.Fatalf("carrier %d has %d SIDs, want %d", i, len(g.SIDs), len(c.SIDs))
		}
		for j, s := range c.SIDs {
			x := g.SIDs[j]
			kind := map[encoders.Kind]string{encoders.KindUN: "un", encoders.KindUA: "ua"}[x.Kind]
			if kind != s.Kind || x.Node.Name != s.Node || x.Address.String() != s.SID {
				t.Errorf("SID %d is %s of %s %s, want %s of %s %s", j, kind, x.Node.Name, x.Address, s.Kind, s.Node, s.SID)
			}
			if s.Kind == "ua" && (x.Protected != s.Protected || *x.Link.LocalLinkId != s.LocalLinkID) {
				t.Errorf("uA %d: link %d protected=%t, want link %d protected=%t", j, *x.Link.LocalLinkId, x.Protected, s.LocalLinkID, s.Protected)
			}
		}
	}
}
