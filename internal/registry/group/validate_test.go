// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package group

import (
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

func TestValidateKey(t *testing.T) {
	good := func() *registrypb.AssociationKey {
		return &registrypb.AssociationKey{Tenant: "t", Type: commonpb.AssociationType_ASSOCIATION_TYPE_DISJOINT, Id: "g"}
	}
	tests := []struct {
		name   string
		mutate func(*registrypb.AssociationKey)
		nilKey bool
		ok     bool
	}{
		{name: "disjoint", ok: true},
		{name: "co-routed", mutate: func(k *registrypb.AssociationKey) { k.Type = commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED }, ok: true},
		{name: "no key", nilKey: true},
		{name: "unspecified type", mutate: func(k *registrypb.AssociationKey) { k.Type = commonpb.AssociationType_ASSOCIATION_TYPE_UNSPECIFIED }},
		{name: "unknown type", mutate: func(k *registrypb.AssociationKey) { k.Type = 99 }},
		{name: "empty tenant", mutate: func(k *registrypb.AssociationKey) { k.Tenant = "" }},
		{name: "empty id", mutate: func(k *registrypb.AssociationKey) { k.Id = "" }},
		{name: "longest tenant", mutate: func(k *registrypb.AssociationKey) { k.Tenant = strings.Repeat("a", MaxTenantBytes) }, ok: true},
		{name: "tenant too long", mutate: func(k *registrypb.AssociationKey) { k.Tenant = strings.Repeat("a", MaxTenantBytes+1) }},
		{name: "longest id", mutate: func(k *registrypb.AssociationKey) { k.Id = strings.Repeat("a", MaxGroupIDBytes) }, ok: true},
		{name: "id too long", mutate: func(k *registrypb.AssociationKey) { k.Id = strings.Repeat("a", MaxGroupIDBytes+1) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k := good()
			if tc.mutate != nil {
				tc.mutate(k)
			}
			if tc.nilKey {
				k = nil
			}
			_, err := validateKey(k)
			if tc.ok != (err == nil) {
				t.Fatalf("validateKey = %v, want ok=%v", err, tc.ok)
			}
			if err != nil && status.Code(err) != codes.InvalidArgument {
				t.Errorf("code = %v, want InvalidArgument", status.Code(err))
			}
		})
	}
}

func TestValidateAddress(t *testing.T) {
	tests := []struct {
		addr string
		ok   bool
	}{
		{"te-agent-1.example.net:9000", true},
		{"10.0.0.1:1", true},
		{"[2001:db8::1]:65535", true},
		{"", false},
		{"no-port", false},
		{":9000", false},
		{"host:", false},
		{"host:0", false},
		{"host:65536", false},
		{"host:http", false},
		{"2001:db8::1:9000", false},
		{strings.Repeat("a", MaxAddressBytes) + ":1", false},
	}
	for _, tc := range tests {
		err := validateAddress(tc.addr)
		if tc.ok != (err == nil) {
			t.Errorf("validateAddress(%q) = %v, want ok=%v", tc.addr, err, tc.ok)
		}
	}
}

func TestPageTokenRoundTrips(t *testing.T) {
	k := key{tenant: "t\u00e9", typ: commonpb.AssociationType_ASSOCIATION_TYPE_CO_ROUTED, id: "g/1"}
	got, err := parseToken(makeToken(k))
	if err != nil || got == nil || *got != k {
		t.Fatalf("round trip = %v, %v; want %v", got, err, k)
	}
	if got, err := parseToken(""); got != nil || err != nil {
		t.Errorf("empty token = %v, %v; want none", got, err)
	}
	if _, err := parseToken("not a token!"); err == nil {
		t.Error("a malformed token was accepted")
	}
}
