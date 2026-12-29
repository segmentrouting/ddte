// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package operator

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

var fixedNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func newSvc(t *testing.T) *Service {
	t.Helper()
	s, err := NewService(NewStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Time { return fixedNow }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func countryAttr() *operatorpb.AttributeDefinition {
	return &operatorpb.AttributeDefinition{
		Name: "country_codes", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
		AppliesTo:       []operatorpb.ElementKind{operatorpb.ElementKind_ELEMENT_KIND_LINK},
		FreshnessPolicy: operatorpb.FreshnessPolicy_FRESHNESS_POLICY_FAIL_CLOSED,
		DefaultTtl:      durationpb.New(24 * time.Hour),
	}
}

func register(t *testing.T, s *Service, d *operatorpb.AttributeDefinition) {
	t.Helper()
	if _, err := s.RegisterAttribute(context.Background(), &operatorpb.RegisterAttributeRequest{Definition: d}); err != nil {
		t.Fatal(err)
	}
}

func wantCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("code = %v (%v), want %v", got, err, want)
	}
}

func TestRegisterAttribute(t *testing.T) {
	mut := func(f func(*operatorpb.AttributeDefinition)) *operatorpb.AttributeDefinition {
		d := countryAttr()
		f(d)
		return d
	}
	bad := map[string]*operatorpb.AttributeDefinition{
		"nil":                  nil,
		"upper case name":      mut(func(d *operatorpb.AttributeDefinition) { d.Name = "Country" }),
		"name with dash":       mut(func(d *operatorpb.AttributeDefinition) { d.Name = "country-codes" }),
		"empty name":           mut(func(d *operatorpb.AttributeDefinition) { d.Name = "" }),
		"cel reserved word":    mut(func(d *operatorpb.AttributeDefinition) { d.Name = "in" }),
		"no type":              mut(func(d *operatorpb.AttributeDefinition) { d.Type = 0 }),
		"unknown type":         mut(func(d *operatorpb.AttributeDefinition) { d.Type = 99 }),
		"no applies_to":        mut(func(d *operatorpb.AttributeDefinition) { d.AppliesTo = nil }),
		"no freshness policy":  mut(func(d *operatorpb.AttributeDefinition) { d.FreshnessPolicy = 0 }),
		"negative default ttl": mut(func(d *operatorpb.AttributeDefinition) { d.DefaultTtl = durationpb.New(-time.Second) }),
	}
	for name, d := range bad {
		t.Run("rejects "+name, func(t *testing.T) {
			_, err := newSvc(t).RegisterAttribute(context.Background(), &operatorpb.RegisterAttributeRequest{Definition: d})
			wantCode(t, err, codes.InvalidArgument)
		})
	}

	t.Run("accepts every element kind, prefixes included", func(t *testing.T) {
		d := countryAttr()
		d.AppliesTo = []operatorpb.ElementKind{
			operatorpb.ElementKind_ELEMENT_KIND_NODE, operatorpb.ElementKind_ELEMENT_KIND_BGP_NODE,
			operatorpb.ElementKind_ELEMENT_KIND_LINK, operatorpb.ElementKind_ELEMENT_KIND_BGP_PEERING_LINK,
			operatorpb.ElementKind_ELEMENT_KIND_PREFIX,
		}
		register(t, newSvc(t), d)
	})

	t.Run("identical re-register is idempotent, a changed one conflicts", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		register(t, s, countryAttr())
		changed := countryAttr()
		changed.Type = operatorpb.AttributeType_ATTRIBUTE_TYPE_INT
		_, err := s.RegisterAttribute(context.Background(), &operatorpb.RegisterAttributeRequest{Definition: changed})
		wantCode(t, err, codes.AlreadyExists)
		l, _ := s.ListAttributes(context.Background(), &operatorpb.ListAttributesRequest{})
		if len(l.Definitions) != 1 {
			t.Fatalf("registry has %d definitions, want 1", len(l.Definitions))
		}
	})

	t.Run("list is ordered by name", func(t *testing.T) {
		s := newSvc(t)
		for _, n := range []string{"zeta", "alpha", "mid"} {
			d := countryAttr()
			d.Name = n
			register(t, s, d)
		}
		l, _ := s.ListAttributes(context.Background(), &operatorpb.ListAttributesRequest{})
		var got []string
		for _, d := range l.Definitions {
			got = append(got, d.Name)
		}
		if strings.Join(got, ",") != "alpha,mid,zeta" {
			t.Fatalf("order = %v", got)
		}
	})
}

func strVal(v string) *commonpb.AttributeValue {
	return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringValue{StringValue: v}}
}

func assign(key, attr string, v *commonpb.AttributeValue) *operatorpb.AttributeAssignment {
	return &operatorpb.AttributeAssignment{ElementKey: key, Attribute: attr, Value: v}
}

func TestSetAttributeValues(t *testing.T) {
	t.Run("stores values and fills provenance", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		resp, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{
			assign("link-1", "country_codes", strVal("BEL,FRA")),
			assign("link-2", "country_codes", strVal("DEU")),
		}})
		if err != nil || resp.Pending != 2 || resp.Applied != 0 {
			t.Fatalf("resp = %v, err = %v", resp, err)
		}
		v, ok := s.store.Value("link-1", "country_codes")
		if !ok || v.GetStringValue() != "BEL,FRA" {
			t.Fatalf("value = %v", v)
		}
		p := v.Provenance
		if p.Source != "operator" || !p.CollectedAt.AsTime().Equal(fixedNow) || p.Ttl.AsDuration() != 24*time.Hour || p.Confidence != 1 {
			t.Fatalf("provenance = %v", p)
		}
	})

	t.Run("the last assignment for an element and attribute wins and counts once", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		resp, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{
			assign("link-1", "country_codes", strVal("BEL")),
			assign("link-1", "country_codes", strVal("FRA")),
		}})
		if err != nil || resp.Pending != 1 || resp.Applied != 0 {
			t.Fatalf("resp = %v, err = %v", resp, err)
		}
		if v, _ := s.store.Value("link-1", "country_codes"); v.GetStringValue() != "FRA" {
			t.Fatalf("value = %v, want FRA", v)
		}
	})

	t.Run("a list attribute takes a list and nothing else", func(t *testing.T) {
		s := newSvc(t)
		def := countryAttr()
		def.Name, def.Type = "countries", operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING_LIST
		register(t, s, def)
		list := func(v ...string) *commonpb.AttributeValue {
			return &commonpb.AttributeValue{Value: &commonpb.AttributeValue_StringListValue{StringListValue: &commonpb.StringList{Values: v}}}
		}
		set := func(v *commonpb.AttributeValue) error {
			_, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{assign("l", "countries", v)}})
			return err
		}
		if err := set(list("FRA", "BEL")); err != nil {
			t.Fatal(err)
		}
		if err := set(list()); err != nil {
			t.Fatalf("an empty list is a value: %v", err)
		}
		wantCode(t, set(strVal("FRA")), codes.InvalidArgument)
		big := make([]string, maxListItems+1)
		wantCode(t, set(list(big...)), codes.InvalidArgument)
		wantCode(t, set(list(strings.Repeat("x", maxStringValue+1))), codes.InvalidArgument)
		// And a list value for a string attribute is refused.
		register(t, s, &operatorpb.AttributeDefinition{Name: "zone", Type: operatorpb.AttributeType_ATTRIBUTE_TYPE_STRING,
			AppliesTo: def.AppliesTo, FreshnessPolicy: def.FreshnessPolicy})
		_, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{assign("l", "zone", list("FRA"))}})
		wantCode(t, err, codes.InvalidArgument)
	})

	t.Run("keeps provenance the operator supplied", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		at := timestamppb.New(fixedNow.Add(-time.Hour))
		v := strVal("BEL")
		v.Provenance = &commonpb.Provenance{Source: "registry-import", CollectedAt: at, Ttl: durationpb.New(time.Minute), Confidence: 0.5}
		if _, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{assign("l", "country_codes", v)}}); err != nil {
			t.Fatal(err)
		}
		got, _ := s.store.Value("l", "country_codes")
		if got.Provenance.Source != "registry-import" || !got.Provenance.CollectedAt.AsTime().Equal(at.AsTime()) ||
			got.Provenance.Ttl.AsDuration() != time.Minute || got.Provenance.Confidence != 0.5 {
			t.Fatalf("provenance = %v", got.Provenance)
		}
	})

	t.Run("a later value replaces the earlier one", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		for _, v := range []string{"BEL", "NLD"} {
			if _, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{assign("l", "country_codes", strVal(v))}}); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := s.store.Value("l", "country_codes"); got.GetStringValue() != "NLD" {
			t.Fatalf("value = %v", got)
		}
	})

	badCases := map[string][]*operatorpb.AttributeAssignment{
		"unregistered attribute": {assign("l", "nope", strVal("x"))},
		"wrong type":             {assign("l", "country_codes", &commonpb.AttributeValue{Value: &commonpb.AttributeValue_IntValue{IntValue: 3}})},
		"no value":               {assign("l", "country_codes", nil)},
		"empty value":            {assign("l", "country_codes", &commonpb.AttributeValue{})},
		"empty element key":      {assign("", "country_codes", strVal("x"))},
		"huge element key":       {assign(strings.Repeat("k", maxKeyLen+1), "country_codes", strVal("x"))},
		"huge string":            {assign("l", "country_codes", strVal(strings.Repeat("x", maxStringValue+1)))},
		"confidence above one": {assign("l", "country_codes", &commonpb.AttributeValue{
			Value: &commonpb.AttributeValue_StringValue{StringValue: "x"}, Provenance: &commonpb.Provenance{Confidence: 1.5}})},
		"negative ttl": {assign("l", "country_codes", &commonpb.AttributeValue{
			Value: &commonpb.AttributeValue_StringValue{StringValue: "x"}, Provenance: &commonpb.Provenance{Ttl: durationpb.New(-time.Second)}})},
	}
	for name, as := range badCases {
		t.Run("rejects "+name, func(t *testing.T) {
			s := newSvc(t)
			register(t, s, countryAttr())
			_, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: as})
			wantCode(t, err, codes.InvalidArgument)
		})
	}

	t.Run("a bad assignment stores nothing from the batch", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		_, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: []*operatorpb.AttributeAssignment{
			assign("good", "country_codes", strVal("BEL")),
			assign("bad", "nope", strVal("x")),
		}})
		wantCode(t, err, codes.InvalidArgument)
		if _, ok := s.store.Value("good", "country_codes"); ok {
			t.Fatal("first assignment was stored although the batch failed")
		}
	})

	t.Run("rejects an oversized batch", func(t *testing.T) {
		s := newSvc(t)
		register(t, s, countryAttr())
		as := make([]*operatorpb.AttributeAssignment, maxAssignments+1)
		for i := range as {
			as[i] = assign("l", "country_codes", strVal("x"))
		}
		_, err := s.SetAttributeValues(context.Background(), &operatorpb.SetAttributeValuesRequest{Assignments: as})
		wantCode(t, err, codes.InvalidArgument)
	})
}
