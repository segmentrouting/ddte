// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package constraints

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
)

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func u32(v uint32) *uint32 { return &v }

func strs(v ...string) *commonpb.AttributeValue {
	return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: v}}}
}

func num(v float64) *commonpb.AttributeValue {
	return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_DoubleValue{DoubleValue: v}}
}

func withTTL(v *commonpb.AttributeValue, collected time.Time, ttl time.Duration) *commonpb.AttributeValue {
	v.Provenance = &commonpb.Provenance{CollectedAt: timestamppb.New(collected), Ttl: durationpb.New(ttl)}
	return v
}

func engineDefs() []*operatorpb.AttributeDefinition {
	link := []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK}
	return []*operatorpb.AttributeDefinition{
		{Name: "countries", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST, AppliesTo: link,
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED},
		{Name: "carbon", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE, AppliesTo: link,
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN},
		{Name: "secure", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL,
			AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_NODE},
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED},
	}
}

func compile(t *testing.T, p *registrypb.IntentTemplate) *Compiled {
	t.Helper()
	env, err := NewEnv(engineDefs())
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := env.Compile(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func link(attrs map[string]*commonpb.AttributeValue) *topologypb.Link {
	return &topologypb.Link{Key: "l", IgpMetric: 10, Attributes: attrs}
}

func TestLinkFilter(t *testing.T) {
	c := compile(t, &registrypb.IntentTemplate{LinkFilter: `link.attributes.countries.all(c, c in ["FRA", "BEL"])`})
	gc, st := c.Constraints(Options{Now: func() time.Time { return now }})
	tests := []struct {
		name  string
		attrs map[string]*commonpb.AttributeValue
		want  bool
	}{
		{"every country allowed", map[string]*commonpb.AttributeValue{"countries": strs("FRA", "BEL")}, true},
		{"one country not allowed", map[string]*commonpb.AttributeValue{"countries": strs("FRA", "DEU")}, false},
		{"no value: fail closed", nil, false},
		{"expired value: fail closed", map[string]*commonpb.AttributeValue{"countries": withTTL(strs("FRA"), now.Add(-2*time.Hour), time.Hour)}, false},
		{"value inside its ttl", map[string]*commonpb.AttributeValue{"countries": withTTL(strs("FRA"), now.Add(-time.Minute), time.Hour)}, true},
		{"ttl without a collection time cannot be shown fresh", map[string]*commonpb.AttributeValue{"countries": {Value: strs("FRA").Value, Provenance: &commonpb.Provenance{Ttl: durationpb.New(time.Hour)}}}, false},
		{"no ttl never expires", map[string]*commonpb.AttributeValue{"countries": strs("FRA")}, true},
		{"expiry is exclusive", map[string]*commonpb.AttributeValue{"countries": withTTL(strs("FRA"), now.Add(-time.Hour), time.Hour)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := gc.KeepLink(link(tc.attrs)); got != tc.want {
				t.Fatalf("keep = %v, want %v", got, tc.want)
			}
		})
	}
	if st.MissingAttribute.Load() != 4 {
		t.Fatalf("MissingAttribute = %d, want the four fail-closed exclusions", st.MissingAttribute.Load())
	}
}

func TestFailClosedIgnoresHas(t *testing.T) {
	// has() would let the expression pass an element that lacks compliance
	// data. A fail-closed attribute excludes it regardless.
	c := compile(t, &registrypb.IntentTemplate{LinkFilter: `!has(link.attributes.countries) || link.attributes.countries.all(c, c == "FRA")`})
	gc, _ := c.Constraints(Options{Now: func() time.Time { return now }})
	if gc.KeepLink(link(nil)) {
		t.Fatal("an element without a fail-closed attribute must be excluded")
	}
}

func TestFailOpenHonoursHas(t *testing.T) {
	guarded := compile(t, &registrypb.IntentTemplate{LinkFilter: `!has(link.attributes.carbon) || link.attributes.carbon < 100.0`})
	unguarded := compile(t, &registrypb.IntentTemplate{LinkFilter: `link.attributes.carbon < 100.0`})
	opts := Options{Now: func() time.Time { return now }}
	g, _ := guarded.Constraints(opts)
	u, _ := unguarded.Constraints(opts)
	if !g.KeepLink(link(nil)) {
		t.Fatal("has() lets the expression decide for a fail-open attribute")
	}
	if u.KeepLink(link(nil)) {
		t.Fatal("an unguarded read of a missing value must exclude, not read zero")
	}
	if !u.KeepLink(link(map[string]*commonpb.AttributeValue{"carbon": num(50)})) || u.KeepLink(link(map[string]*commonpb.AttributeValue{"carbon": num(150)})) {
		t.Fatal("a present value is compared")
	}
}

func TestNodeFilter(t *testing.T) {
	c := compile(t, &registrypb.IntentTemplate{NodeFilter: `node.attributes.secure && node.name != "bad"`})
	gc, _ := c.Constraints(Options{Now: func() time.Time { return now }})
	secure := &commonpb.AttributeValue{Value: &commonpb.AttributeValue_BoolValue{BoolValue: true}}
	if !gc.KeepNode(&topologypb.Node{Name: "ok", Attributes: map[string]*commonpb.AttributeValue{"secure": secure}}) {
		t.Fatal("secure node excluded")
	}
	if gc.KeepNode(&topologypb.Node{Name: "bad", Attributes: map[string]*commonpb.AttributeValue{"secure": secure}}) {
		t.Fatal("filter on the name ignored")
	}
	if gc.KeepNode(&topologypb.Node{Name: "ok"}) {
		t.Fatal("a node without the compliance attribute must be excluded")
	}
}

func TestCost(t *testing.T) {
	tests := []struct {
		name   string
		expr   string
		l      *topologypb.Link
		want   uint64
		wantOK bool
	}{
		{"built-in metric", "link.igp_metric", link(nil), 10, true},
		{"integer arithmetic", "link.igp_metric * 3u", link(nil), 30, true},
		{"double is rounded", "double(link.igp_metric) * 0.25", link(nil), 3, true}, // 2.5 rounds away from zero
		{"reported delay", "link.delay_us", &topologypb.Link{DelayUs: u32(7)}, 7, true},
		{"a reported zero delay is a real zero", "link.delay_us", &topologypb.Link{DelayUs: u32(0)}, 0, true},
		{"a missing delay is absent, never zero", "link.delay_us", &topologypb.Link{}, 0, false},
		{"guarded missing delay", "has(link.delay_us) ? link.delay_us : 1000u", &topologypb.Link{}, 1000, true},
		{"negative is no cost", "int(link.igp_metric) - 100", link(nil), 0, false},
		{"not a number", "double(link.igp_metric) / 0.0 - double(link.igp_metric) / 0.0", link(nil), 0, false},
		{"infinite", "double(link.igp_metric) / 0.0", link(nil), 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := compile(t, &registrypb.IntentTemplate{Cost: tc.expr})
			gc, _ := c.Constraints(Options{Now: func() time.Time { return now }})
			got, ok := gc.Cost(tc.l)
			if ok != tc.wantOK || (ok && got != tc.want) {
				t.Fatalf("cost = %d, %v; want %d, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestEvaluationErrorExcludesAndCounts(t *testing.T) {
	c := compile(t, &registrypb.IntentTemplate{LinkFilter: `link.igp_metric / (link.igp_metric - link.igp_metric) > 1u`})
	gc, st := c.Constraints(Options{Now: func() time.Time { return now }})
	if gc.KeepLink(link(nil)) || st.EvalErrors.Load() != 1 {
		t.Fatalf("division by zero must exclude and count: errors = %d", st.EvalErrors.Load())
	}
}

func TestIntentTemplateWithoutExpressionsConstrainsNothing(t *testing.T) {
	c := compile(t, &registrypb.IntentTemplate{})
	if c.HasConstraints() {
		t.Fatal("an empty intent template has no constraints")
	}
	gc, _ := c.Constraints(Options{Now: func() time.Time { return now }}, "a")
	if gc.KeepNode != nil || gc.KeepLink != nil || gc.Cost != nil {
		t.Fatal("natural routing must leave the topology alone")
	}
}

// TestDocumentedExamplesCompile keeps docs/design/intent-templates.md honest: every
// example in its table must compile against a registry that has the attributes
// it names.
func TestDocumentedExamplesCompile(t *testing.T) {
	env, err := NewEnv(engineDefs())
	if err != nil {
		t.Fatal(err)
	}
	examples := []*registrypb.IntentTemplate{
		{LinkFilter: `link.attributes.countries.all(c, c in ["POL", "UKR", "ROM", "FRA"])`},
		{LinkFilter: `!link.attributes.countries.exists(c, c == "BEL")`},
		{NodeFilter: `!(node.name in ["xrd03"])`},
		{Cost: `link.delay_us`},
		{Cost: `has(link.delay_us) ? link.delay_us : 1000u`},
		{LinkFilter: `!has(link.attributes.carbon) || link.attributes.carbon < 100.0`},
		{LinkFilter: `has(link.reservable_bandwidth_bps) && link.reservable_bandwidth_bps > 1000000000u`},
		{NodeFilter: `node.attributes.secure`},
	}
	for _, p := range examples {
		if _, _, err := env.Compile(p); err != nil {
			t.Errorf("%v: %v", p, err)
		}
	}
}
