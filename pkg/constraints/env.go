// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package constraints

import (
	"fmt"
	"sort"

	"cel.dev/cel-go/cel"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

const celPackage = "ddte.cel"

// Env is the CEL environment for constraint expressions. It is built from the
// attribute registry, so an expression that names an unregistered attribute,
// or uses one with the wrong type, fails to compile.
type Env struct {
	node, link *cel.Env
	failOpen   map[string]bool
	// defs are the registered attributes by name.
	defs map[string]*operatorpb.AttributeDefinition
	// The message descriptors the evaluator builds activations from.
	nodeDesc, linkDesc, nodeAttrs, linkAttrs protoreflect.MessageDescriptor
}

// NewEnv builds the environment for the given attribute definitions. The node
// expression sees only attributes that apply to nodes, and the link expression
// only those that apply to links.
func NewEnv(defs []*operatorpb.AttributeDefinition) (*Env, error) {
	e := &Env{failOpen: map[string]bool{}, defs: map[string]*operatorpb.AttributeDefinition{}}
	var nodeAttrs, linkAttrs []*operatorpb.AttributeDefinition
	for _, d := range defs {
		e.defs[d.GetName()] = d
		if d.GetFreshnessPolicy() == operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_OPEN {
			e.failOpen[d.GetName()] = true
		}
		for _, k := range d.GetAppliesTo() {
			switch k {
			case operatorpb.ElementKind_ELEMENT_KIND_NODE, operatorpb.ElementKind_ELEMENT_KIND_BGP_NODE:
				nodeAttrs = appendOnce(nodeAttrs, d)
			case operatorpb.ElementKind_ELEMENT_KIND_LINK, operatorpb.ElementKind_ELEMENT_KIND_BGP_PEERING_LINK:
				linkAttrs = appendOnce(linkAttrs, d)
			}
		}
	}
	fd, err := buildFile(nodeAttrs, linkAttrs)
	if err != nil {
		return nil, err
	}
	file, err := protodesc.NewFile(fd, nil)
	if err != nil {
		return nil, fmt.Errorf("build constraint environment: %w", err)
	}
	msgs := file.Messages()
	e.nodeDesc, e.linkDesc = msgs.ByName("Node"), msgs.ByName("Link")
	e.nodeAttrs, e.linkAttrs = msgs.ByName("NodeAttributes"), msgs.ByName("LinkAttributes")
	if e.node, err = cel.NewEnv(cel.TypeDescs(file), cel.Variable("node", cel.ObjectType(celPackage+".Node"))); err != nil {
		return nil, fmt.Errorf("node environment: %w", err)
	}
	if e.link, err = cel.NewEnv(cel.TypeDescs(file), cel.Variable("link", cel.ObjectType(celPackage+".Link"))); err != nil {
		return nil, fmt.Errorf("link environment: %w", err)
	}
	return e, nil
}

func appendOnce(l []*operatorpb.AttributeDefinition, d *operatorpb.AttributeDefinition) []*operatorpb.AttributeDefinition {
	for _, x := range l {
		if x == d {
			return l
		}
	}
	return append(l, d)
}

func attrFieldType(t operatorpb.AttributeType) (descriptorpb.FieldDescriptorProto_Type, error) {
	switch t {
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING:
		return descriptorpb.FieldDescriptorProto_TYPE_STRING, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_INT:
		return descriptorpb.FieldDescriptorProto_TYPE_INT64, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_DOUBLE:
		return descriptorpb.FieldDescriptorProto_TYPE_DOUBLE, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_BOOL:
		return descriptorpb.FieldDescriptorProto_TYPE_BOOL, nil
	case operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST:
		return descriptorpb.FieldDescriptorProto_TYPE_STRING, nil
	}
	return 0, fmt.Errorf("unsupported attribute type %v", t)
}

// builtinField is a topology field an expression may read.
type builtinField struct {
	name string
	typ  descriptorpb.FieldDescriptorProto_Type
	// optional fields are absent when the collector did not report them;
	// has(link.delay_us) tests for that.
	optional bool
	repeated bool
}

// The built-in fields mirror ddte.topology.v1alpha1 Node and Link. WP4
// completes this list and documents it in docs/design/intent-templates.md.
var (
	linkBuiltins = []builtinField{
		{name: "key", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "local_node_key", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "remote_node_key", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "igp_metric", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32},
		{name: "te_metric", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "delay_us", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "delay_min_us", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "delay_max_us", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "delay_variation_us", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "max_bandwidth_bps", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT64, optional: true},
		{name: "reservable_bandwidth_bps", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT64, optional: true},
		{name: "srlgs", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, repeated: true},
		{name: "admin_group", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
	}
	nodeBuiltins = []builtinField{
		{name: "key", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "name", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "asn", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32},
		{name: "igp_router_id", typ: descriptorpb.FieldDescriptorProto_TYPE_STRING},
		{name: "srv6_capable", typ: descriptorpb.FieldDescriptorProto_TYPE_BOOL},
		{name: "max_sid_depth", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, optional: true},
		{name: "sr_algorithms", typ: descriptorpb.FieldDescriptorProto_TYPE_UINT32, repeated: true},
	}
)

func buildFile(nodeAttrs, linkAttrs []*operatorpb.AttributeDefinition) (*descriptorpb.FileDescriptorProto, error) {
	nodeA, err := attrMessage("NodeAttributes", nodeAttrs)
	if err != nil {
		return nil, err
	}
	linkA, err := attrMessage("LinkAttributes", linkAttrs)
	if err != nil {
		return nil, err
	}
	return &descriptorpb.FileDescriptorProto{
		Name:    ptr("ddte/cel/env.proto"),
		Package: ptr(celPackage),
		Syntax:  ptr("proto3"),
		MessageType: []*descriptorpb.DescriptorProto{
			nodeA, linkA,
			elementMessage("Node", nodeBuiltins, "NodeAttributes"),
			elementMessage("Link", linkBuiltins, "LinkAttributes"),
		},
	}, nil
}

// attrMessage makes a message with one optional field per attribute, so that
// has(link.attributes.x) tells a missing value from a zero one.
func attrMessage(name string, defs []*operatorpb.AttributeDefinition) (*descriptorpb.DescriptorProto, error) {
	sorted := append([]*operatorpb.AttributeDefinition(nil), defs...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].GetName() < sorted[j].GetName() })
	m := &descriptorpb.DescriptorProto{Name: ptr(name)}
	for i, d := range sorted {
		t, err := attrFieldType(d.GetType())
		if err != nil {
			return nil, fmt.Errorf("attribute %q: %w", d.GetName(), err)
		}
		if d.GetType() == operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST {
			// A list is repeated, so link.attributes.x is a list<string>.
			m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
				Name: ptr(d.GetName()), Number: ptr(int32(i + 1)), Type: t.Enum(),
				Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), JsonName: ptr(d.GetName()),
			})
			continue
		}
		addOptional(m, d.GetName(), t, int32(i+1))
	}
	return m, nil
}

func elementMessage(name string, fields []builtinField, attrsType string) *descriptorpb.DescriptorProto {
	m := &descriptorpb.DescriptorProto{Name: ptr(name)}
	for i, f := range fields {
		n := int32(i + 1)
		switch {
		case f.optional:
			addOptional(m, f.name, f.typ, n)
		case f.repeated:
			m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
				Name: ptr(f.name), Number: ptr(n), Type: f.typ.Enum(),
				Label: descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum(), JsonName: ptr(f.name),
			})
		default:
			m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
				Name: ptr(f.name), Number: ptr(n), Type: f.typ.Enum(),
				Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: ptr(f.name),
			})
		}
	}
	m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
		Name: ptr("attributes"), Number: ptr(int32(100)),
		Type:     descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum(),
		TypeName: ptr("." + celPackage + "." + attrsType),
		Label:    descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: ptr("attributes"),
	})
	return m
}

// addOptional adds a proto3 optional field, which needs a synthetic oneof.
func addOptional(m *descriptorpb.DescriptorProto, name string, t descriptorpb.FieldDescriptorProto_Type, n int32) {
	idx := int32(len(m.OneofDecl))
	m.OneofDecl = append(m.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: ptr("_" + name)})
	m.Field = append(m.Field, &descriptorpb.FieldDescriptorProto{
		Name: ptr(name), Number: ptr(n), Type: t.Enum(), JsonName: ptr(name),
		Label:          descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
		OneofIndex:     ptr(idx),
		Proto3Optional: ptr(true),
	})
}

func ptr[T any](v T) *T { return &v }
