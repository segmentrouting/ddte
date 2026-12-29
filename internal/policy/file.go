// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package policy is the basic policy: the operator's file of principals, what
// each may do, and how each proves who it is, with the decisions made from it.
// DDTE's TE agent and the registry use it, and the platform's identity service
// wraps it, so there is one implementation of who a caller is and what a
// request may do. It imports no platform package.
package policy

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

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// MaxIDBytes is the longest principal ID. The registry records it as the
// owner of what a caller changes.
const MaxIDBytes = 128

// File is the policy file. Tokens are stored as SHA-256 hashes so the file
// never holds a credential.
type File struct {
	// Version is reported in every decision. It is authoritative: it must
	// increase with every change to the file, and a registry serving a file
	// whose version did not increase keeps the last good one.
	Version    uint64          `yaml:"version"`
	Principals []PrincipalSpec `yaml:"principals"`
}

// CertificateSpec is one certificate identity of a principal: exactly one of
// the three fields. Matching is exact. A SubjectDN is in RFC 2253 form, the
// way Go's pkix.RDNSequence prints it (most specific name first).
type CertificateSpec struct {
	SANURI    string `yaml:"san_uri"`
	SANDNS    string `yaml:"san_dns"`
	SubjectDN string `yaml:"subject_dn"`
}

// PrincipalSpec is one principal in the policy file.
type PrincipalSpec struct {
	ID string `yaml:"id"`
	// TokenSHA256 is the hash of the principal's dev-mode static token. It is
	// optional, and ignored outside dev mode.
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
	// Agent lets the caller use the registry's agent methods, and refuses it
	// on the Endpoint API.
	Agent bool `yaml:"agent"`
	// Certificates are the mTLS client certificate identities that resolve to
	// this principal.
	Certificates []CertificateSpec `yaml:"certificates"`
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
	var f File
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
	byCert  map[certKey]*entry
	order   []*entry
}

type certKey struct{ kind, value string }

type entry struct {
	spec            PrincipalSpec
	principal       *commonpb.Principal
	operator, agent bool
	dest, src       []netip.Prefix
	intentTemplates map[string]bool
	securityGroups  map[string]bool
}

// NewPolicy validates f and indexes it.
func NewPolicy(f File) (*Policy, error) {
	p := &Policy{version: f.Version, byHash: map[string]*entry{}, byID: map[string]*entry{}, byCert: map[certKey]*entry{}}
	for i, s := range f.Principals {
		e, err := newEntry(s, f.Version)
		if err != nil {
			return nil, fmt.Errorf("principal %d (%q): %w", i, s.ID, err)
		}
		if _, dup := p.byID[s.ID]; dup {
			return nil, fmt.Errorf("principal %d: duplicate id %q", i, s.ID)
		}
		if s.TokenSHA256 != "" {
			h := strings.ToLower(s.TokenSHA256)
			if _, dup := p.byHash[h]; dup {
				return nil, fmt.Errorf("principal %d (%q): token shared with another principal", i, s.ID)
			}
			p.byHash[h] = e
		}
		for _, c := range s.Certificates {
			k, err := c.key()
			if err != nil {
				return nil, fmt.Errorf("principal %d (%q): %w", i, s.ID, err)
			}
			if other, dup := p.byCert[k]; dup {
				return nil, fmt.Errorf("principal %d (%q): certificate identity %s %q already belongs to principal %q",
					i, s.ID, k.kind, k.value, other.principal.GetPrincipalId())
			}
			p.byCert[k] = e
		}
		p.byID[s.ID] = e
		p.order = append(p.order, e)
	}
	return p, nil
}

func newEntry(s PrincipalSpec, version uint64) (*entry, error) {
	if s.ID == "" || s.Tenant == "" {
		return nil, errors.New("id and tenant are required")
	}
	if len(s.ID) > MaxIDBytes {
		return nil, fmt.Errorf("id is longer than %d bytes", MaxIDBytes)
	}
	if s.TokenSHA256 != "" {
		if raw, err := hex.DecodeString(s.TokenSHA256); err != nil || len(raw) != sha256.Size {
			return nil, errors.New("token_sha256 must be 64 hex characters")
		}
	}
	tier, err := parseTier(s.Tier)
	if err != nil {
		return nil, err
	}
	e := &entry{
		spec: s, operator: s.Operator, agent: s.Agent,
		intentTemplates: set(s.IntentTemplates),
		securityGroups:  set(s.SecurityGroups),
		principal: &commonpb.Principal{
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

func parseTier(s string) (commonpb.TrustTier, error) {
	switch s {
	case "operator_managed":
		return commonpb.TrustTier_TRUST_TIER_OPERATOR_MANAGED, nil
	case "tenant_managed":
		return commonpb.TrustTier_TRUST_TIER_TENANT_MANAGED, nil
	case "untrusted":
		return commonpb.TrustTier_TRUST_TIER_UNTRUSTED, nil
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

// key is the lookup key of a certificate identity; exactly one field is set.
func (c CertificateSpec) key() (certKey, error) {
	var ks []certKey
	if c.SANURI != "" {
		ks = append(ks, certKey{"san_uri", c.SANURI})
	}
	if c.SANDNS != "" {
		ks = append(ks, certKey{"san_dns", c.SANDNS})
	}
	if c.SubjectDN != "" {
		ks = append(ks, certKey{"subject_dn", c.SubjectDN})
	}
	if len(ks) != 1 {
		return certKey{}, errors.New("a certificate entry sets exactly one of san_uri, san_dns and subject_dn")
	}
	return ks[0], nil
}
