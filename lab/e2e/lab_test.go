// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package e2e

import (
	"testing"
	"time"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	"github.com/segmentrouting/ddte/internal/datasettest"
	"github.com/segmentrouting/ddte/pkg/compute"
	"github.com/segmentrouting/ddte/pkg/constraints"
	"github.com/segmentrouting/ddte/pkg/solvers"
)

// TestExpectedCarriersAreWhatTheLibraryComputes derives the carriers from
// the generated dataset with DDTE's own computation, and compares them with the
// constants the traffic test looks for on the wire.
func TestExpectedCarriersAreWhatTheLibraryComputes(t *testing.T) {
	nt := datasettest.Load(t, "srv6-labs-5-node")
	// Label the links as the traffic test does through the operator API.
	assigns := CountryAssignments(nt.Elements, nt.NodeKey)
	byKey := map[string]*commonpb.AttributeValue{}
	for _, a := range assigns {
		byKey[a.ElementKey] = a.Value
	}
	for _, e := range nt.Elements {
		if l := e.GetLink(); l != nil && byKey[l.Key] != nil {
			l.Attributes = map[string]*commonpb.AttributeValue{AttributeCountryCodes: byKey[l.Key]}
		}
	}
	if err := nt.Graph.Load(1, nt.Elements); err != nil {
		t.Fatal(err)
	}
	if len(assigns) != 20 {
		t.Fatalf("%d link values, want 20 (five links, both directions, in two topologies)", len(assigns))
	}
	env, err := constraints.NewEnv([]*operatorpb.AttributeDefinition{CountryCodesDefinition()})
	if err != nil {
		t.Fatal(err)
	}
	eng := &compute.Engine{Graph: nt.Graph, Env: env, Solver: solvers.SPF{}, Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	caps := &commonpb.Capabilities{
		MaxSidDepth: 8, UsidModes: []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA},
		EncapFlavors: []commonpb.EncapFlavor{commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED},
	}
	for intentTemplate, want := range map[string][]string{
		IntentTemplateLowDelay:     {CarrierLowDelay},
		IntentTemplateAvoidR2:      {CarrierAvoidR2},
		IntentTemplateAvoidBelgium: {CarrierAvoidBelgium},
	} {
		t.Run(intentTemplate, func(t *testing.T) {
			var prof = IntentTemplates()
			for _, p := range prof {
				if p.GetName() != intentTemplate {
					continue
				}
				prep, _, err := eng.Prepare(p)
				if err != nil {
					t.Fatal(err)
				}
				res, err := eng.Compute(t.Context(), compute.Request{
					Source: nt.NodeKey["r1"], Destination: nt.NodeKey["r5"], IntentTemplate: prep, Capabilities: caps,
				})
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, c := range res.Encoding.Carriers {
					got = append(got, c.Address.String())
				}
				if len(got) != len(want) || got[0] != want[0] {
					t.Errorf("carriers %v, want %v", got, want)
				}
				var via []string
				for _, i := range res.Path.Nodes() {
					via = append(via, res.Topology.Node(i).GetName())
				}
				t.Logf("path %v", via)
			}
		})
	}
}
