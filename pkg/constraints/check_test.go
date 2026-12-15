// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package constraints

import (
	"strings"
	"testing"

	operatorpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/operator/v1alpha1"
)

func testDefs() []*operatorpb.AttributeDefinition {
	link := []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK}
	return []*operatorpb.AttributeDefinition{
		{Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING, AppliesTo: link,
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED},
		{Name: "carbon", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE, AppliesTo: link,
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN},
		{Name: "secure", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL,
			AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_NODE},
			FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED},
	}
}

func TestCheckProfile(t *testing.T) {
	env, err := NewEnv(testDefs())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name     string
		profile  *operatorpb.ConstraintProfile
		wantErr  string
		wantWarn string
	}{
		{name: "empty profile is natural routing", profile: &operatorpb.ConstraintProfile{}},
		{name: "registered string attribute", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.attributes.country_codes == 'BEL'"}},
		{name: "built-in cost", profile: &operatorpb.ConstraintProfile{Cost: "link.igp_metric"}},
		{name: "optional built-in with has", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "has(link.delay_us) && link.delay_us < 5000u"}},
		{name: "node attribute on a node", profile: &operatorpb.ConstraintProfile{
			NodeFilter: "node.attributes.secure"}},
		{name: "unknown attribute", wantErr: "link_filter", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.attributes.nope == 'x'"}},
		{name: "type mismatch", wantErr: "link_filter", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.attributes.country_codes == 3"}},
		{name: "filter is not bool", wantErr: "want bool", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.igp_metric"}},
		{name: "cost is not numeric", wantErr: "want int, uint or double", profile: &operatorpb.ConstraintProfile{
			Cost: "link.key"}},
		{name: "link attribute is not visible on a node", wantErr: "node_filter", profile: &operatorpb.ConstraintProfile{
			NodeFilter: "node.attributes.country_codes == 'BEL'"}},
		{name: "syntax error", wantErr: "link_filter", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.attributes.country_codes =="}},
		{name: "fail-open without has warns", wantWarn: `"carbon"`, profile: &operatorpb.ConstraintProfile{
			Cost: "link.attributes.carbon"}},
		{name: "fail-open guarded by has does not warn", profile: &operatorpb.ConstraintProfile{
			Cost: "has(link.attributes.carbon) ? link.attributes.carbon : 0.0"}},
		{name: "fail-closed without has does not warn", profile: &operatorpb.ConstraintProfile{
			LinkFilter: "link.attributes.country_codes == 'BEL'"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			warns, err := env.CheckProfile(tc.profile)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantWarn == "" && len(warns) != 0 {
				t.Fatalf("unexpected warnings: %v", warns)
			}
			if tc.wantWarn != "" && (len(warns) != 1 || !strings.Contains(warns[0], tc.wantWarn)) {
				t.Fatalf("warnings = %v, want one containing %q", warns, tc.wantWarn)
			}
		})
	}
}
