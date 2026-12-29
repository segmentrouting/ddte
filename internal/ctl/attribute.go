// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package ctl

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

var attrTypes = map[string]operatorpb.AttributeType{
	"string":      operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
	"int":         operatorpb.AttributeType_ATTRIBUTE_TYPE_INT,
	"double":      operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE,
	"bool":        operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL,
	"string-list": operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST,
}

var elementKinds = map[string]operatorpb.ElementKind{
	"node":             operatorpb.ElementKind_ELEMENT_KIND_NODE,
	"link":             operatorpb.ElementKind_ELEMENT_KIND_LINK,
	"bgp-node":         operatorpb.ElementKind_ELEMENT_KIND_BGP_NODE,
	"bgp-peering-link": operatorpb.ElementKind_ELEMENT_KIND_BGP_PEERING_LINK,
	"prefix":           operatorpb.ElementKind_ELEMENT_KIND_PREFIX,
}

var freshness = map[string]operatorpb.FreshnessPolicy{
	"fail-closed": operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
	"fail-open":   operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN,
}

func names[V comparable](m map[string]V) string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	sort.Strings(k)
	return strings.Join(k, ", ")
}

func runAttribute(ctx context.Context, args []string, o Options) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: attribute takes list, register or set", errUsage)
	}
	verb := args[0]
	var c common
	fs := newFlags("attribute "+verb, o, &c)
	var typ, applies, fresh, desc string
	var ttl time.Duration
	if verb == "register" {
		fs.StringVar(&typ, "type", "", "value type: "+names(attrTypes))
		fs.StringVar(&applies, "applies-to", "", "element kinds, comma separated: "+names(elementKinds))
		fs.StringVar(&fresh, "freshness", "", "what a stale value does: fail-closed (excludes) or fail-open (ignored)")
		fs.DurationVar(&ttl, "ttl", 0, "default time to live of a value, for example 24h")
		fs.StringVar(&desc, "description", "", "what the attribute means")
	}
	pos, err := parse(fs, args[1:])
	if err != nil {
		return err
	}
	switch verb {
	case "list":
		if len(pos) != 0 {
			return fmt.Errorf("%w: attribute list takes no arguments", errUsage)
		}
	case "register":
		if len(pos) != 1 {
			return fmt.Errorf("%w: attribute register takes one NAME", errUsage)
		}
	case "set":
		if len(pos) != 3 {
			return fmt.Errorf("%w: attribute set takes ELEMENT_KEY NAME VALUE", errUsage)
		}
	default:
		return fmt.Errorf("%w: unknown attribute verb %q", errUsage, verb)
	}

	var def *operatorpb.AttributeDefinition
	if verb == "register" {
		if def, err = buildDefinition(pos[0], typ, applies, fresh, desc, ttl); err != nil {
			return err
		}
	}
	conn, closeConn, err := connect(o, c, c.platform, false)
	if err != nil {
		return err
	}
	defer closeConn()
	cl := operatorpb.NewAttributeServiceClient(conn)

	switch verb {
	case "register":
		r, err := cl.RegisterAttribute(ctx, &operatorpb.RegisterAttributeRequest{Definition: def})
		if err != nil {
			return fmt.Errorf("register attribute: %w", err)
		}
		if c.output == "json" {
			return printOne(o.Out, r.GetDefinition())
		}
		_, _ = fmt.Fprintf(o.Out, "attribute %s registered\n", r.GetDefinition().GetName())
	case "list":
		r, err := cl.ListAttributes(ctx, &operatorpb.ListAttributesRequest{})
		if err != nil {
			return fmt.Errorf("list attributes: %w", err)
		}
		defs := r.GetDefinitions()
		sort.Slice(defs, func(i, j int) bool { return defs[i].GetName() < defs[j].GetName() })
		if c.output == "json" {
			return printList(o.Out, defs)
		}
		rows := make([][]string, 0, len(defs))
		for _, d := range defs {
			rows = append(rows, []string{d.GetName(), lower(d.GetType().String(), "ATTRIBUTE_TYPE_"), kindList(d.GetAppliesTo()),
				lower(d.GetFreshnessPolicy().String(), "FRESHNESS_POLICY_"), ttlText(d), dash(d.GetDescription())})
		}
		table(o.Out, []string{"NAME", "TYPE", "APPLIES-TO", "FRESHNESS", "TTL", "DESCRIPTION"}, rows)
	case "set":
		// The value's type comes from the registry, so the user types a plain
		// value and the CLI cannot send a string where an integer belongs.
		defs, err := cl.ListAttributes(ctx, &operatorpb.ListAttributesRequest{})
		if err != nil {
			return fmt.Errorf("list attributes: %w", err)
		}
		var def *operatorpb.AttributeDefinition
		for _, d := range defs.GetDefinitions() {
			if d.GetName() == pos[1] {
				def = d
			}
		}
		if def == nil {
			return fmt.Errorf("attribute %q is not registered; see ddtectl attribute list", pos[1])
		}
		val, err := parseValue(def.GetType(), pos[2])
		if err != nil {
			return err
		}
		r, err := cl.SetAttributeValues(ctx, &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{
			{ElementKey: pos[0], Attribute: pos[1], Value: val},
		}})
		if err != nil {
			return fmt.Errorf("set attribute value: %w", err)
		}
		if c.output == "json" {
			return printOne(o.Out, r)
		}
		_, _ = fmt.Fprintf(o.Out, "%d applied, %d pending\n", r.GetApplied(), r.GetPending())
		if r.GetPending() > 0 {
			_, _ = fmt.Fprintln(o.Err, "pending: no element has that key yet. A mistyped key stays pending; check it against ddtectl topology show.")
		}
	}
	return nil
}

func buildDefinition(name, typ, applies, fresh, desc string, ttl time.Duration) (*operatorpb.AttributeDefinition, error) {
	t, ok := attrTypes[typ]
	if !ok {
		return nil, fmt.Errorf("%w: --type must be one of %s", errUsage, names(attrTypes))
	}
	def := &operatorpb.AttributeDefinition{Name: name, Type: t, Description: desc}
	for _, k := range strings.Split(applies, ",") {
		kind, ok := elementKinds[strings.TrimSpace(k)]
		if !ok {
			return nil, fmt.Errorf("%w: --applies-to takes a comma separated list of %s", errUsage, names(elementKinds))
		}
		def.AppliesTo = append(def.AppliesTo, kind)
	}
	if fresh != "" {
		f, ok := freshness[fresh]
		if !ok {
			return nil, fmt.Errorf("%w: --freshness must be one of %s", errUsage, names(freshness))
		}
		def.FreshnessPolicy = f
	}
	if ttl > 0 {
		def.DefaultTtl = durationpb.New(ttl)
	}
	return def, nil
}

func parseValue(t operatorpb.AttributeType, s string) (*commonpb.AttributeValue, error) {
	switch t {
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING:
		return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: s}}, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_INT:
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not an integer", s)
		}
		return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_IntValue{IntValue: n}}, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE:
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", s)
		}
		return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_DoubleValue{DoubleValue: f}}, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL:
		b, err := strconv.ParseBool(s)
		if err != nil {
			return nil, fmt.Errorf("%q is not true or false", s)
		}
		return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_BoolValue{BoolValue: b}}, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST:
		var vs []string
		if s != "" {
			for _, v := range strings.Split(s, ",") {
				vs = append(vs, strings.TrimSpace(v))
			}
		}
		return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: vs}}}, nil
	}
	return nil, fmt.Errorf("attribute has an unsupported type %v", t)
}

// lower turns an enum name into the spelling the flags use: no prefix, lower
// case, dashes.
func lower(s, prefix string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(s, prefix)), "_", "-")
}

func kindList(ks []operatorpb.ElementKind) string {
	s := make([]string, len(ks))
	for i, k := range ks {
		s[i] = lower(k.String(), "ELEMENT_KIND_")
	}
	return strings.Join(s, ",")
}

func ttlText(d *operatorpb.AttributeDefinition) string {
	if d.GetDefaultTtl() == nil {
		return "-"
	}
	return d.GetDefaultTtl().AsDuration().String()
}
