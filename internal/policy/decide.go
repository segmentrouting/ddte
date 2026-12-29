// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package policy

import (
	"crypto/x509"
	"errors"
	"net/netip"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// Caller is an authenticated caller: the principal plus its roles.
type Caller struct {
	Principal *commonpb.Principal
	// Operator is true if the principal may use the operator API.
	Operator bool
	// Agent is true if the principal is a TE agent.
	Agent bool
}

// ID is the principal's ID.
func (c Caller) ID() string { return c.Principal.GetPrincipalId() }

// Version is the policy version carried in every decision.
func (p *Policy) Version() uint64 { return p.version }

// Authenticate resolves a static token. Tokens are compared by hash, so no
// credential is held in memory or in the policy file. Callers use it only in
// dev mode.
func (p *Policy) Authenticate(token string) (Caller, bool) {
	if token == "" {
		return Caller{}, false
	}
	e, ok := p.byHash[HashToken(token)]
	if !ok {
		return Caller{}, false
	}
	return e.caller(), true
}

// ErrCertificateAmbiguous is returned when one certificate's names resolve to
// two different principals. Neither is chosen.
var ErrCertificateAmbiguous = errors.New("the certificate's names resolve to more than one principal")

// ErrCertificateUnknown is returned when none of a certificate's names
// resolves to a principal.
var ErrCertificateUnknown = errors.New("the certificate resolves to no principal")

// AuthenticateCertificate resolves a verified client certificate. The caller
// has already checked the chain; this maps the certificate's URI and DNS
// subject alternative names and its subject DN, each matched exactly, to a
// principal. Names that match nothing are ignored as long as one matches.
func (p *Policy) AuthenticateCertificate(cert *x509.Certificate) (Caller, error) {
	var found *entry
	match := func(k certKey) error {
		e, ok := p.byCert[k]
		if !ok {
			return nil
		}
		if found != nil && found != e {
			return ErrCertificateAmbiguous
		}
		found = e
		return nil
	}
	for _, u := range cert.URIs {
		if err := match(certKey{"san_uri", u.String()}); err != nil {
			return Caller{}, err
		}
	}
	for _, d := range cert.DNSNames {
		if err := match(certKey{"san_dns", d}); err != nil {
			return Caller{}, err
		}
	}
	if err := match(certKey{"subject_dn", cert.Subject.ToRDNSequence().String()}); err != nil {
		return Caller{}, err
	}
	if found == nil {
		return Caller{}, ErrCertificateUnknown
	}
	return found.caller(), nil
}

func (e *entry) caller() Caller {
	return Caller{Principal: e.principal, Operator: e.operator, Agent: e.agent}
}

// Lookup returns the caller for a principal ID, as the identity service needs
// when it is asked about a principal that authenticated elsewhere.
func (p *Policy) Lookup(id string) (Caller, bool) {
	e, ok := p.byID[id]
	if !ok {
		return Caller{}, false
	}
	return e.caller(), true
}

// PathRequest is what the policy decides about a path request.
type PathRequest struct {
	IntentTemplate string
	// Destination is the destination prefix the request resolved to.
	Destination   netip.Prefix
	Source        netip.Addr
	SecurityGroup string
}

// AuthorizeSession reports whether the principal may use all of the declared
// data-plane source addresses. An unknown principal is denied.
func (p *Policy) AuthorizeSession(id string, sources []netip.Addr) bool {
	e, ok := p.byID[id]
	if !ok {
		return false
	}
	allowed := true
	for _, a := range sources {
		if !covers(e.src, a) {
			allowed = false
		}
	}
	return allowed
}

// AuthorizePath reports whether the path request is inside the principal's
// policy. Every check runs, so the time taken does not reveal which one failed.
func (p *Policy) AuthorizePath(id string, r PathRequest) bool {
	e, ok := p.byID[id]
	if !ok {
		return false
	}
	allowed := e.intentTemplates[r.IntentTemplate]
	allowed = coversPrefix(e.dest, r.Destination.Masked()) && allowed
	allowed = covers(e.src, r.Source) && allowed
	if r.SecurityGroup != "" {
		allowed = e.securityGroups[r.SecurityGroup] && allowed
	}
	return allowed
}

// AuthorizeAssociationGroup reports whether the principal may use the intent
// template for an association group.
func (p *Policy) AuthorizeAssociationGroup(id, intentTemplate string) bool {
	e, ok := p.byID[id]
	return ok && e.intentTemplates[intentTemplate]
}

func covers(allowed []netip.Prefix, a netip.Addr) bool {
	for _, p := range allowed {
		if p.Contains(a.Unmap()) || p.Contains(a) {
			return true
		}
	}
	return false
}

// coversPrefix reports whether q lies inside one of the allowed prefixes, so
// an allowed 2001:db8::/32 permits 2001:db8:1::/48 but not the reverse.
func coversPrefix(allowed []netip.Prefix, q netip.Prefix) bool {
	for _, p := range allowed {
		if p.Addr().Is4() == q.Addr().Is4() && p.Bits() <= q.Bits() && p.Contains(q.Addr()) {
			return true
		}
	}
	return false
}
