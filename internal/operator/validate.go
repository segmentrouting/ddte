// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package operator

import (
	"math"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// Input limits, enforced at the API boundary.
const (
	maxAssignments   = 10000
	maxKeyLen        = 512
	maxStringValue   = 1024
	maxListItems     = 256
	maxExprLen       = 4096
	maxWaypoints     = 64
	maxDescriptorLen = 1024
)

var (
	attrNameRE           = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	intentTemplateNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	// CEL reserved words cannot be field names in `link.attributes.<name>`.
	celReserved = map[string]bool{
		"true": true, "false": true, "null": true, "in": true, "as": true, "break": true,
		"const": true, "continue": true, "else": true, "for": true, "function": true,
		"if": true, "import": true, "let": true, "loop": true, "package": true,
		"namespace": true, "return": true, "var": true, "void": true, "while": true,
	}
)

func invalid(format string, args ...any) error {
	return status.Errorf(codes.InvalidArgument, format, args...)
}

func validateDefinition(d *operatorpb.AttributeDefinition) error {
	switch {
	case d == nil:
		return invalid("definition is required")
	case !attrNameRE.MatchString(d.GetName()):
		return invalid("name must be lower snake case, starting with a letter, up to 63 characters")
	case celReserved[d.GetName()]:
		return invalid("name %q is a CEL reserved word", d.GetName())
	case d.GetType() == operatorpb.AttributeType_ATTRIBUTE_TYPE_UNSPECIFIED || operatorpb.AttributeType_name[int32(d.GetType())] == "":
		return invalid("type is required")
	case len(d.GetAppliesTo()) == 0:
		return invalid("applies_to needs at least one element kind")
	case d.GetFreshnessPolicy() == operatorpb.FreshnessPolicy_FRESHNESS_POLICY_UNSPECIFIED ||
		operatorpb.FreshnessPolicy_name[int32(d.GetFreshnessPolicy())] == "":
		// No default: whether stale means excluded or ignored is a policy choice.
		return invalid("freshness_policy is required")
	case d.GetDefaultTtl() != nil && (d.GetDefaultTtl().CheckValid() != nil || d.GetDefaultTtl().AsDuration() < 0):
		return invalid("default_ttl must be a non-negative duration")
	case len(d.GetDescription()) > maxDescriptorLen:
		return invalid("description is too long")
	}
	for _, k := range d.GetAppliesTo() {
		if k == operatorpb.ElementKind_ELEMENT_KIND_UNSPECIFIED || operatorpb.ElementKind_name[int32(k)] == "" {
			return invalid("applies_to has an invalid element kind")
		}
		if k == operatorpb.ElementKind_ELEMENT_KIND_PREFIX {
			// The CEL environment has node and link variables only.
			return invalid("applies_to: prefix attributes are not supported in v0.1")
		}
	}
	return nil
}

func validateAssignment(a *operatorpb.AttributeAssignment, def *operatorpb.AttributeDefinition) error {
	if a.GetElementKey() == "" || len(a.GetElementKey()) > maxKeyLen {
		return invalid("element_key is required and at most %d bytes", maxKeyLen)
	}
	v := a.GetValue()
	if v == nil || v.GetValue() == nil {
		return invalid("value is required")
	}
	if !valueMatches(v, def.GetType()) {
		return invalid("value for %q must be of type %s", a.GetAttribute(), def.GetType())
	}
	if s, ok := v.GetValue().(*commonpb.AttributeValue_StringValue); ok && len(s.StringValue) > maxStringValue {
		return invalid("string value is too long")
	}
	if l, ok := v.GetValue().(*commonpb.AttributeValue_StringListValue); ok {
		if len(l.StringListValue.GetValues()) > maxListItems {
			return invalid("list value has more than %d items", maxListItems)
		}
		for _, item := range l.StringListValue.GetValues() {
			if len(item) > maxStringValue {
				return invalid("a list item is too long")
			}
		}
	}
	if p := v.GetProvenance(); p != nil {
		if p.GetTtl() != nil && (p.GetTtl().CheckValid() != nil || p.GetTtl().AsDuration() < 0) {
			return invalid("provenance ttl must be a non-negative duration")
		}
		if p.GetCollectedAt() != nil && p.GetCollectedAt().CheckValid() != nil {
			return invalid("provenance collected_at is invalid")
		}
		if c := p.GetConfidence(); c < 0 || c > 1 || math.IsNaN(float64(c)) {
			return invalid("provenance confidence must be between 0 and 1")
		}
	}
	return nil
}

func valueMatches(v *commonpb.AttributeValue, t operatorpb.AttributeType) bool {
	switch v.GetValue().(type) {
	case *commonpb.AttributeValue_StringValue:
		return t == operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING
	case *commonpb.AttributeValue_IntValue:
		return t == operatorpb.AttributeType_ATTRIBUTE_TYPE_INT
	case *commonpb.AttributeValue_DoubleValue:
		return t == operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE
	case *commonpb.AttributeValue_BoolValue:
		return t == operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL
	case *commonpb.AttributeValue_StringListValue:
		return t == operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST
	}
	return false
}

// validateIntentTemplateshape checks everything except the CEL expressions.
func validateIntentTemplateshape(p *operatorpb.IntentTemplate) error {
	switch {
	case p == nil:
		return invalid("intent template is required")
	case !intentTemplateNameRE.MatchString(p.GetName()):
		return invalid("name must be lower case letters, digits, '-' or '_', starting with a letter, up to 63 characters")
	case len(p.GetDescription()) > maxDescriptorLen:
		return invalid("description is too long")
	case len(p.GetNodeFilter()) > maxExprLen || len(p.GetLinkFilter()) > maxExprLen || len(p.GetCost()) > maxExprLen:
		return invalid("expression is longer than %d bytes", maxExprLen)
	case p.GetFlexAlgo() != 0 && (p.GetFlexAlgo() < 128 || p.GetFlexAlgo() > 255):
		return invalid("flex_algo must be 0 (unset) or in 128..255")
	case commonpb.Diversity_name[int32(p.GetDefaultDiversity())] == "":
		return invalid("default_diversity is not a known value")
	case len(p.GetWaypointNodeKeys()) > maxWaypoints:
		return invalid("at most %d waypoints", maxWaypoints)
	}
	seen := map[string]bool{}
	for _, w := range p.GetWaypointNodeKeys() {
		if strings.TrimSpace(w) == "" || len(w) > maxKeyLen {
			return invalid("waypoint_node_keys entries must be non-empty and at most %d bytes", maxKeyLen)
		}
		if seen[w] {
			return invalid("waypoint %q appears twice", w)
		}
		seen[w] = true
	}
	return nil
}
