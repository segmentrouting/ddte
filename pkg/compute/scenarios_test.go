// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package compute_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	commonpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/common/v1alpha1"
	operatorpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/operator/v1alpha1"
	"github.com/segmentrouting/dsdn/internal/datasettest"
	"github.com/segmentrouting/dsdn/pkg/compute"
	"github.com/segmentrouting/dsdn/pkg/constraints"
	"github.com/segmentrouting/dsdn/pkg/encoders"
	"github.com/segmentrouting/dsdn/pkg/solvers"
)

type scenarioRequest struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Dest    string `json:"destination"`
	Profile struct {
		Algorithm uint32   `json:"algorithm"`
		Metric    string   `json:"metric"`
		Include   []string `json:"include"`
		Avoid     []string `json:"avoid"`
		Exact     string   `json:"exact"`
		Where     []struct {
			Scope string `json:"scope"`
			CEL   string `json:"cel"`
		} `json:"where"`
	} `json:"profile"`
	Headend struct {
		Modes    []string `json:"usid_modes"`
		MaxDepth uint32   `json:"max_sid_depth"`
	} `json:"headend"`
}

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

func readField(t *testing.T, path, field string, into any) {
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

// loadAttributes sets the scenario operator attribute (a list of countries per
// link, keyed "router:local-link-id") on the dataset's links, and returns the
// registry definition.
func loadAttributes(t *testing.T, net *datasettest.Net, dir string) []*operatorpb.AttributeDefinition {
	t.Helper()
	var values map[string]map[string]map[string][]string
	readField(t, filepath.Join(dir, "operator_attributes.json"), "values", &values)
	byKey := map[string]map[string][]string{}
	for k, v := range values["link"] {
		byKey[k] = v
	}
	for _, e := range net.Elements {
		l := e.GetLink()
		if l == nil || l.LocalLinkId == nil {
			continue
		}
		var name string
		for n, key := range net.NodeKey {
			if key == l.LocalNodeKey {
				name = n
			}
		}
		if v, ok := byKey[fmt.Sprintf("%s:%d", name, *l.LocalLinkId)]; ok {
			l.Attributes = map[string]*commonpb.AttributeValue{
				"country_codes": {Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: v["country_codes"]}}},
			}
		}
	}
	if err := net.Graph.Load(1, net.Elements); err != nil {
		t.Fatal(err)
	}
	return []*operatorpb.AttributeDefinition{{
		Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
	}}
}

func exactness(s string) encoders.Exactness {
	switch s {
	case "reservation":
		return encoders.ExactReservation
	case "compliance":
		return encoders.ExactCompliance
	}
	return encoders.ExactNone
}

func quote(names []string) string {
	var q []string
	for _, n := range names {
		q = append(q, fmt.Sprintf("%q", n))
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// TestScenarios computes every TE scenario through the whole library (profile,
// constraint engine, solver, encoder) and compares the result with the
// independent oracle's path and the hand-derived carrier or error.
func TestScenarios(t *testing.T) {
	for _, set := range []string{"srv6-labs-22", "srv6-labs-7-node-parallel"} {
		t.Run(set, func(t *testing.T) {
			net := datasettest.Load(t, set)
			dir := filepath.Join(net.Dir, "scenarios")
			defs := loadAttributes(t, net, dir)
			env, err := constraints.NewEnv(defs)
			if err != nil {
				t.Fatal(err)
			}
			eng := &compute.Engine{Graph: net.Graph, Env: env, Solver: solvers.SPF{}, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}

			var reqs []scenarioRequest
			var exps []scenarioExpectation
			var paths []scenarioPaths
			readField(t, filepath.Join(dir, "requests.json"), "requests", &reqs)
			readField(t, filepath.Join(dir, "expected_carriers.json"), "requests", &exps)
			readField(t, filepath.Join(dir, "expected_paths.json"), "requests", &paths)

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

func run(t *testing.T, net *datasettest.Net, eng *compute.Engine, rq scenarioRequest, exp scenarioExpectation, want scenarioPaths) {
	t.Helper()
	// The scenario profile, written as the operator's constraint profile.
	p := &operatorpb.ConstraintProfile{Name: "scenarios", FlexAlgo: rq.Profile.Algorithm}
	if rq.Profile.Metric == "delay" && rq.Profile.Algorithm == 0 {
		p.Cost = "link.delay_us"
	}
	if len(rq.Profile.Avoid) > 0 {
		p.NodeFilter = "!(node.name in " + quote(rq.Profile.Avoid) + ")"
	}
	var linkExprs, nodeExprs []string
	for _, w := range rq.Profile.Where {
		if w.Scope == "node" {
			nodeExprs = append(nodeExprs, w.CEL)
		} else {
			linkExprs = append(linkExprs, w.CEL)
		}
	}
	p.LinkFilter = strings.Join(linkExprs, " && ")
	if len(nodeExprs) > 0 {
		if p.NodeFilter != "" {
			nodeExprs = append(nodeExprs, p.NodeFilter)
		}
		p.NodeFilter = strings.Join(nodeExprs, " && ")
	}
	for _, n := range rq.Profile.Include {
		p.WaypointNodeKeys = append(p.WaypointNodeKeys, net.NodeKey[n])
	}
	prepared, _, err := eng.Prepare(p)
	if err != nil {
		t.Fatal(err)
	}
	caps := &commonpb.Capabilities{MaxSidDepth: rq.Headend.MaxDepth}
	for _, m := range rq.Headend.Modes {
		caps.UsidModes = append(caps.UsidModes, map[string]commonpb.UsidMode{"UN": commonpb.UsidMode_USID_MODE_UN, "UA": commonpb.UsidMode_USID_MODE_UA}[m])
	}
	res, err := eng.Compute(context.Background(), compute.Request{
		Source: net.NodeKey[rq.Source], Destination: net.NodeKey[rq.Dest],
		Profile: prepared, Exact: exactness(rq.Profile.Exact), Capabilities: caps,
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
