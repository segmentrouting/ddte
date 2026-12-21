// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package identity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"

	"gopkg.in/yaml.v3"

	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
)

// PolicyFile is the dev-mode static policy. Tokens are stored as SHA-256
// hashes so the file never holds a credential.
type PolicyFile struct {
	// Version is reported in every decision; bump it when the file changes.
	Version    uint64          `yaml:"version"`
	Principals []PrincipalSpec `yaml:"principals"`
}

// PrincipalSpec is one principal in the policy file.
type PrincipalSpec struct {
	ID              string   `yaml:"id"`
	TokenSHA256     string   `yaml:"token_sha256"`
	Tenant          string   `yaml:"tenant"`
	Tier            string   `yaml:"tier"` // operator_managed, tenant_managed or untrusted
	SecurityGroups  []string `yaml:"security_groups"`
	IntentTemplates []string `yaml:"allowed_intent_templates"`
	DestPrefix      []string `yaml:"allowed_destination_prefixes"`
	SrcPrefix       []string `yaml:"allowed_source_prefixes"`
	Attachment      string   `yaml:"attachment_node_key"`
	// Operator lets the caller use the operator API. It is not part of the
	// Principal message, which is what endpoint agents see.
	Operator bool `yaml:"operator"`
}

// HashToken returns the hex SHA-256 of a token, the form the policy file holds.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// LoadPolicyFile reads and validates a policy file.
func LoadPolicyFile(path string) (*Policy, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read policy file: %w", err)
	}
	return ParsePolicy(b)
}

// ParsePolicy parses and validates policy file contents. Unknown fields are
// errors, so a misspelled rule cannot silently allow or deny the wrong thing.
func ParsePolicy(b []byte) (*Policy, error) {
	var f PolicyFile
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("parse policy file: %w", err)
	}
	return NewPolicy(f)
}

// Policy is a validated policy, safe for concurrent use because it is never
// modified after construction.
type Policy struct {
	version uint64
	byHash  map[string]*entry
	byID    map[string]*entry
}

type entry struct {
	principal       *identitypb.Principal
	operator        bool
	dest, src       []netip.Prefix
	intentTemplates map[string]bool
	securityGroups  map[string]bool
}

// NewPolicy validates f and indexes it.
func NewPolicy(f PolicyFile) (*Policy, error) {
	p := &Policy{version: f.Version, byHash: map[string]*entry{}, byID: map[string]*entry{}}
	for i, s := range f.Principals {
		e, err := newEntry(s, f.Version)
		if err != nil {
			return nil, fmt.Errorf("principal %d (%q): %w", i, s.ID, err)
		}
		h := strings.ToLower(s.TokenSHA256)
		if _, dup := p.byHash[h]; dup {
			return nil, fmt.Errorf("principal %d (%q): token shared with another principal", i, s.ID)
		}
		if _, dup := p.byID[s.ID]; dup {
			return nil, fmt.Errorf("principal %d: duplicate id %q", i, s.ID)
		}
		p.byHash[h], p.byID[s.ID] = e, e
	}
	return p, nil
}

func newEntry(s PrincipalSpec, version uint64) (*entry, error) {
	if s.ID == "" || s.Tenant == "" {
		return nil, errors.New("id and tenant are required")
	}
	if raw, err := hex.DecodeString(s.TokenSHA256); err != nil || len(raw) != sha256.Size {
		return nil, errors.New("token_sha256 must be 64 hex characters")
	}
	tier, err := parseTier(s.Tier)
	if err != nil {
		return nil, err
	}
	e := &entry{
		operator:        s.Operator,
		intentTemplates: set(s.IntentTemplates),
		securityGroups:  set(s.SecurityGroups),
		principal: &identitypb.Principal{
			PrincipalId: s.ID, TenantId: s.Tenant, TrustTier: tier,
			SecurityGroups: s.SecurityGroups, AllowedIntentTemplates: s.IntentTemplates,
			AllowedDestinationPrefixes: s.DestPrefix, AllowedSourcePrefixes: s.SrcPrefix,
			AttachmentNodeKey: s.Attachment, PolicyVersion: version,
		},
	}
	if e.dest, err = parsePrefixes(s.DestPrefix); err != nil {
		return nil, fmt.Errorf("allowed_destination_prefixes: %w", err)
	}
	if e.src, err = parsePrefixes(s.SrcPrefix); err != nil {
		return nil, fmt.Errorf("allowed_source_prefixes: %w", err)
	}
	return e, nil
}

func parseTier(s string) (identitypb.TrustTier, error) {
	switch s {
	case "operator_managed":
		return identitypb.TrustTier_TRUST_TIER_OPERATOR_MANAGED, nil
	case "tenant_managed":
		return identitypb.TrustTier_TRUST_TIER_TENANT_MANAGED, nil
	case "untrusted":
		return identitypb.TrustTier_TRUST_TIER_UNTRUSTED, nil
	}
	return 0, fmt.Errorf("tier %q: want operator_managed, tenant_managed or untrusted", s)
}

func parsePrefixes(in []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(in))
	for _, s := range in {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func set(l []string) map[string]bool {
	m := make(map[string]bool, len(l))
	for _, s := range l {
		m[s] = true
	}
	return m
}
