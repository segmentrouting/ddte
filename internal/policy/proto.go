// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package policy

import (
	"fmt"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
)

// Proto returns the policy as the registry streams it to agents. Static token
// hashes are included only if withTokens is set, which is dev mode: outside
// it the registry never sends them, so an agent has nothing to ignore.
func (p *Policy) Proto(withTokens bool) *registrypb.Policy {
	out := &registrypb.Policy{Version: p.version}
	for _, e := range p.order {
		pp := &registrypb.PolicyPrincipal{Principal: e.principal, Operator: e.operator, Agent: e.agent}
		for _, c := range e.spec.Certificates {
			switch {
			case c.SANURI != "":
				pp.Certificates = append(pp.Certificates, &registrypb.CertificateIdentity{Kind: &registrypb.CertificateIdentity_SanUri{SanUri: c.SANURI}})
			case c.SANDNS != "":
				pp.Certificates = append(pp.Certificates, &registrypb.CertificateIdentity{Kind: &registrypb.CertificateIdentity_SanDns{SanDns: c.SANDNS}})
			case c.SubjectDN != "":
				pp.Certificates = append(pp.Certificates, &registrypb.CertificateIdentity{Kind: &registrypb.CertificateIdentity_SubjectDn{SubjectDn: c.SubjectDN}})
			}
		}
		if withTokens && e.spec.TokenSHA256 != "" {
			pp.StaticTokenSha256 = []string{e.spec.TokenSHA256}
		}
		out.Principals = append(out.Principals, pp)
	}
	return out
}

// FromProto rebuilds a Policy from what the registry streamed, with the same
// validation as a file. The version is the message's.
func FromProto(m *registrypb.Policy) (*Policy, error) {
	f := File{Version: m.GetVersion()}
	for i, pp := range m.GetPrincipals() {
		pr := pp.GetPrincipal()
		tier, err := tierName(pr.GetTrustTier())
		if err != nil {
			return nil, fmt.Errorf("principal %d: %w", i, err)
		}
		s := PrincipalSpec{
			ID: pr.GetPrincipalId(), Tenant: pr.GetTenantId(), Tier: tier,
			SecurityGroups: pr.GetSecurityGroups(), IntentTemplates: pr.GetAllowedIntentTemplates(),
			DestPrefix: pr.GetAllowedDestinationPrefixes(), SrcPrefix: pr.GetAllowedSourcePrefixes(),
			Attachment: pr.GetAttachmentNodeKey(), Operator: pp.GetOperator(), Agent: pp.GetAgent(),
		}
		if len(pp.GetStaticTokenSha256()) > 0 {
			s.TokenSHA256 = pp.GetStaticTokenSha256()[0]
		}
		for _, c := range pp.GetCertificates() {
			s.Certificates = append(s.Certificates, CertificateSpec{SANURI: c.GetSanUri(), SANDNS: c.GetSanDns(), SubjectDN: c.GetSubjectDn()})
		}
		f.Principals = append(f.Principals, s)
	}
	return NewPolicy(f)
}

func tierName(t commonpb.TrustTier) (string, error) {
	switch t {
	case commonpb.TrustTier_TRUST_TIER_OPERATOR_MANAGED:
		return "operator_managed", nil
	case commonpb.TrustTier_TRUST_TIER_TENANT_MANAGED:
		return "tenant_managed", nil
	case commonpb.TrustTier_TRUST_TIER_UNTRUSTED:
		return "untrusted", nil
	}
	return "", fmt.Errorf("trust tier %v is not a tier a policy file can hold", t)
}

// WithoutTokens returns the policy with its static token hashes removed. An
// agent outside dev mode applies it to whatever the registry sends, so a
// registry that forgot to drop the hashes cannot make them usable.
func (p *Policy) WithoutTokens() (*Policy, error) {
	return FromProto(p.Proto(false))
}
