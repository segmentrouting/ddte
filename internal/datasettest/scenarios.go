// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package datasettest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/pkg/encoders"
)

// Scenario is one TE scenario request from a dataset's scenarios/requests.json.
type Scenario struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Dest   string `json:"destination"`
	// SourceAddress and DestAddress are the host addresses the request is for,
	// when it is for hosts behind the routers and not for the routers' loopbacks.
	// The oracle and the library tests compute router to router and ignore them.
	SourceAddress string `json:"source_address"`
	DestAddress   string `json:"destination_address"`
	Template      struct {
		Algorithm uint32   `json:"algorithm"`
		Metric    string   `json:"metric"`
		Include   []string `json:"include"`
		Avoid     []string `json:"avoid"`
		Exact     string   `json:"exact"`
		Where     []struct {
			Scope string `json:"scope"`
			CEL   string `json:"cel"`
		} `json:"where"`
	} `json:"intent_template"`
	Headend struct {
		Modes    []string `json:"usid_modes"`
		MaxDepth uint32   `json:"max_sid_depth"`
	} `json:"headend"`
}

// ReadScenarioField reads one top-level field of a scenario JSON file into into.
func ReadScenarioField(t testing.TB, path, field string, into any) {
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

// Scenarios returns the dataset's TE scenario requests.
func (n *Net) Scenarios(t testing.TB) []Scenario {
	t.Helper()
	var out []Scenario
	ReadScenarioField(t, filepath.Join(n.Dir, "scenarios", "requests.json"), "requests", &out)
	return out
}

// Exactness is the scenario's exactness as the encoder takes it.
func (s Scenario) Exactness() encoders.Exactness {
	switch s.Template.Exact {
	case "reservation":
		return encoders.ExactReservation
	case "compliance":
		return encoders.ExactCompliance
	}
	return encoders.ExactNone
}

// Capabilities is the headend the scenario declares.
func (s Scenario) Capabilities() *commonpb.Capabilities {
	caps := &commonpb.Capabilities{MaxSidDepth: s.Headend.MaxDepth}
	for _, m := range s.Headend.Modes {
		caps.UsidModes = append(caps.UsidModes, map[string]commonpb.UsidMode{"UN": commonpb.UsidMode_USID_MODE_UN, "UA": commonpb.UsidMode_USID_MODE_UA}[m])
	}
	return caps
}

// IntentTemplate writes the scenario's intent template as the operator's
// intent template. A compliance scenario sets the intent template's exact flag.
func (s Scenario) IntentTemplate(n *Net) *registrypb.IntentTemplate {
	p := &registrypb.IntentTemplate{Name: s.ID, FlexAlgo: s.Template.Algorithm, Exact: s.Template.Exact == "compliance"}
	if s.Template.Metric == "delay" && s.Template.Algorithm == 0 {
		p.Cost = "link.delay_us"
	}
	if len(s.Template.Avoid) > 0 {
		p.NodeFilter = "!(node.name in " + quote(s.Template.Avoid) + ")"
	}
	var linkExprs, nodeExprs []string
	for _, w := range s.Template.Where {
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
	for _, name := range s.Template.Include {
		p.WaypointNodeKeys = append(p.WaypointNodeKeys, n.NodeKey[name])
	}
	return p
}

func quote(names []string) string {
	var q []string
	for _, n := range names {
		q = append(q, fmt.Sprintf("%q", n))
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// LoadScenarioAttributes sets the scenario operator attribute (a list of
// countries per link, keyed "router:local-link-id") on the dataset's links,
// reloads the graph, and returns the registry definition.
func (n *Net) LoadScenarioAttributes(t testing.TB) []*operatorpb.AttributeDefinition {
	t.Helper()
	var values map[string]map[string]map[string][]string
	ReadScenarioField(t, filepath.Join(n.Dir, "scenarios", "operator_attributes.json"), "values", &values)
	byKey := values["link"]
	for _, e := range n.Elements {
		l := e.GetLink()
		if l == nil || l.LocalLinkId == nil {
			continue
		}
		var name string
		for nm, key := range n.NodeKey {
			if key == l.LocalNodeKey {
				name = nm
			}
		}
		if v, ok := byKey[fmt.Sprintf("%s:%d", name, *l.LocalLinkId)]; ok {
			l.Attributes = map[string]*commonpb.AttributeValue{
				"country_codes": {Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: v["country_codes"]}}},
			}
		}
	}
	if err := n.Graph.Load(1, n.Elements); err != nil {
		t.Fatal(err)
	}
	return []*operatorpb.AttributeDefinition{{
		Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
	}}
}
