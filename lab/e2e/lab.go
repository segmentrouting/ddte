// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package e2e holds what the end-to-end lab test and the checks on the lab's
// files share: the lab's addresses, the intent templates the test registers
// and the carriers it expects to see on the wire. The expected carriers are
// worked out by hand from lab/e2e/topology.yaml and params.yaml (see the
// comments on each) and checked against DDTE's own computation in a unit test,
// so the traffic test and the library cannot quietly drift apart.
package e2e

import (
	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

// The lab's hosts and the destination the test sends to.
const (
	HostASource = "2001:db8:aa::2"
	HostBAddr   = "2001:db8:bb::2"
	HostANet    = "2001:db8:aa::/64"
	HostBNet    = "2001:db8:bb::/64"
)

// The intent templates the test registers, by name.
const (
	IntentTemplateLowDelay = "low-delay"
	IntentTemplateAvoidR2  = "avoid-r2"
	// IntentTemplateAvoidBelgium excludes links the operator labelled as
	// crossing Belgium, through the operator API.
	IntentTemplateAvoidBelgium = "avoid-bel"
)

// The operator attribute the lab labels links with, and the country the
// avoid-bel intent template excludes.
const (
	AttributeCountryCodes = "country_codes"
	AvoidedCountry        = "BEL"
)

// IntentTemplates returns the intent templates the test registers.
func IntentTemplates() []*registrypb.IntentTemplate {
	return []*registrypb.IntentTemplate{
		// Flex-Algo 128 minimizes delay, so the intent template is only a Flex-Algo
		// selection and the path is r1-r3-r4-r5 (1.5 ms) over r1-r2-r5 (10 ms).
		{Name: IntentTemplateLowDelay, FlexAlgo: 128},
		// Natural routing, but not through r2: the only path left is
		// r1-r3-r4-r5, which is not the IGP's shortest, so it takes waypoints.
		{Name: IntentTemplateAvoidR2, NodeFilter: `!(node.name in ["r2"])`},
		// Natural routing, but not over a link that crosses Belgium. The
		// attribute is fail-closed, so a link with no value is excluded too:
		// the lab labels every link (see LinkCountries).
		{Name: IntentTemplateAvoidBelgium, LinkFilter: `!link.attributes.` + AttributeCountryCodes + `.exists(c, c == "` + AvoidedCountry + `")`},
	}
}

// CountryCodesDefinition is the attribute definition the test registers
// through the operator API.
func CountryCodesDefinition() *operatorpb.AttributeDefinition {
	return &operatorpb.AttributeDefinition{
		Name: AttributeCountryCodes, Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
		Description:     "Countries a link traverses (ISO 3166-1 alpha-3); invented lab data",
	}
}

// LinkCountries gives the countries each link crosses, by the names of its two
// routers (the same in both directions). The values are invented lab data.
// Both links through r2 cross Belgium, so the avoid-bel path is r1-r3-r4-r5.
func LinkCountries() map[[2]string][]string {
	return map[[2]string][]string{
		{"r1", "r2"}: {"NLD", "BEL"},
		{"r2", "r5"}: {"BEL", "FRA"},
		{"r1", "r3"}: {"NLD", "DEU"},
		{"r3", "r4"}: {"DEU"},
		{"r4", "r5"}: {"DEU", "FRA"},
	}
}

// CountryAssignments returns the operator's values for the topology's links:
// one assignment for each direction of each link in LinkCountries. nodeKey maps
// router names to topology node keys, as datasettest.Net.NodeKey does.
func CountryAssignments(els []*topologypb.Element, nodeKey map[string]string) []*operatorpb.AttributeAssignment {
	name := map[string]string{}
	for n, k := range nodeKey {
		name[k] = n
	}
	var out []*operatorpb.AttributeAssignment
	for _, e := range els {
		l := e.GetLink()
		if l == nil {
			continue
		}
		a, b := name[l.LocalNodeKey], name[l.RemoteNodeKey]
		countries, ok := LinkCountries()[[2]string{a, b}]
		if !ok {
			countries, ok = LinkCountries()[[2]string{b, a}]
		}
		if !ok {
			continue
		}
		out = append(out, &operatorpb.AttributeAssignment{
			ElementKey: l.Key, Attribute: AttributeCountryCodes,
			Value: &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: countries}}},
		})
	}
	return out
}

// What the packets must carry.
//
// Low delay: one uN, r5's in algorithm 128's block. Every router forwards it by
// algorithm 128's shortest paths, which run through r3 and r4, so the headend
// pushes a single address and no SRH (brief rule 1).
//
// Avoid Belgium: the links through r2 are the ones labelled BEL, so the path is
// again r1-r3-r4-r5 and the carrier is the same as for avoid r2.
//
// Avoid r2: the path r1-r3-r4-r5 is not a shortest path in algorithm 0 (cost 30
// against 20 through r2), so it takes waypoints (brief rule 2). Two uN SIDs
// suffice: r3, then r5, because r1 reaches r3 directly and r3's shortest path to
// r5 runs through r4. They share one carrier, fc00:0:3:5::. r3 consumes its own
// uSID, which shifts the carrier, and forwards fc00:0:5:: toward r5 via r4.
const (
	CarrierLowDelay = "fc00:1:5::"
	CarrierAvoidR2  = "fc00:0:3:5::"
	// CarrierAvoidBelgium equals CarrierAvoidR2: the same path, reached by
	// excluding links instead of a router.
	CarrierAvoidBelgium = CarrierAvoidR2
	// AfterR3 is the destination address r4 and r5 see in the avoid-r2 case,
	// after r3's uN shifted the carrier.
	AfterR3 = "fc00:0:5::"
)
