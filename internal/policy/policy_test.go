// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package policy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testPolicy(t *testing.T) *Policy {
	t.Helper()
	p, err := NewPolicy(File{Version: 7, Principals: []PrincipalSpec{
		{
			ID: "host-a", TokenSHA256: HashToken("dummy-host"), Tenant: "acme", Tier: "operator_managed",
			SecurityGroups: []string{"web"}, IntentTemplates: []string{"low-latency"},
			DestPrefix: []string{"2001:db8:1::/48", "10.0.0.0/8"}, SrcPrefix: []string{"2001:db8:a::/64"},
			Certificates: []CertificateSpec{{SANURI: "spiffe://ddte.dev/endpoint/a"}},
		},
		{ID: "agent-1", Tenant: "platform", Tier: "operator_managed", Agent: true,
			Certificates: []CertificateSpec{{SANURI: "spiffe://ddte.dev/te-agent/1"}, {SANDNS: "agent-1.example"}}},
		{ID: "ops", TokenSHA256: HashToken("dummy-ops"), Tenant: "platform", Tier: "operator_managed", Operator: true,
			Certificates: []CertificateSpec{{SubjectDN: "CN=ops,O=ddte"}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAuthorizePath(t *testing.T) {
	p := testPolicy(t)
	req := func(tmpl, dest, src, group string) PathRequest {
		return PathRequest{IntentTemplate: tmpl, Destination: netip.MustParsePrefix(dest), Source: netip.MustParseAddr(src), SecurityGroup: group}
	}
	tests := []struct {
		name string
		id   string
		req  PathRequest
		want bool
	}{
		{"inside", "host-a", req("low-latency", "2001:db8:1:5::/64", "2001:db8:a::1", ""), true},
		{"the allowed prefix itself", "host-a", req("low-latency", "2001:db8:1::/48", "2001:db8:a::1", ""), true},
		{"a shorter prefix", "host-a", req("low-latency", "2001:db8::/32", "2001:db8:a::1", ""), false},
		{"a wider prefix, same network address", "host-a", req("low-latency", "10.0.0.0/7", "2001:db8:a::1", ""), false},
		{"IPv4 inside", "host-a", req("low-latency", "10.1.0.0/16", "2001:db8:a::1", ""), true},
		{"intent template not allowed", "host-a", req("other", "2001:db8:1::/48", "2001:db8:a::1", ""), false},
		{"source not allowed", "host-a", req("low-latency", "2001:db8:1::/48", "2001:db8:b::1", ""), false},
		{"security group allowed", "host-a", req("low-latency", "2001:db8:1::/48", "2001:db8:a::1", "web"), true},
		{"security group not allowed", "host-a", req("low-latency", "2001:db8:1::/48", "2001:db8:a::1", "db"), false},
		{"unknown principal", "ghost", req("low-latency", "2001:db8:1::/48", "2001:db8:a::1", ""), false},
	}
	for _, tc := range tests {
		if got := p.AuthorizePath(tc.id, tc.req); got != tc.want {
			t.Errorf("%s: allowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAuthorizeSessionAndGroup(t *testing.T) {
	p := testPolicy(t)
	a := netip.MustParseAddr
	if !p.AuthorizeSession("host-a", []netip.Addr{a("2001:db8:a::1"), a("2001:db8:a::2")}) {
		t.Error("session inside was denied")
	}
	if p.AuthorizeSession("host-a", []netip.Addr{a("2001:db8:a::1"), a("2001:db8:b::1")}) {
		t.Error("session with one address outside was allowed")
	}
	if !p.AuthorizeSession("host-a", nil) {
		t.Error("session with no declared addresses was denied")
	}
	if p.AuthorizeSession("ghost", nil) {
		t.Error("unknown principal was allowed")
	}
	if !p.AuthorizeAssociationGroup("host-a", "low-latency") || p.AuthorizeAssociationGroup("host-a", "x") || p.AuthorizeAssociationGroup("ghost", "low-latency") {
		t.Error("association group decision is wrong")
	}
}

func TestAuthenticateToken(t *testing.T) {
	p := testPolicy(t)
	c, ok := p.Authenticate("dummy-host")
	if !ok || c.ID() != "host-a" || c.Operator || c.Agent || c.Principal.GetPolicyVersion() != 7 {
		t.Fatalf("host token: %+v %v", c, ok)
	}
	if c, ok := p.Authenticate("dummy-ops"); !ok || !c.Operator {
		t.Fatalf("operator token: %+v %v", c, ok)
	}
	for _, tok := range []string{"", "wrong", "DUMMY-HOST"} {
		if _, ok := p.Authenticate(tok); ok {
			t.Errorf("token %q resolved", tok)
		}
	}
}

// certWith makes a certificate with the given names. It is not signed by a CA:
// AuthenticateCertificate trusts that the chain was verified already.
func certWith(t *testing.T, subject pkix.Name, uris []string, dns ...string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: subject, DNSNames: dns,
		NotBefore: time.Unix(0, 0), NotAfter: time.Unix(1<<31, 0)}
	for _, u := range uris {
		pu, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		tmpl.URIs = append(tmpl.URIs, pu)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAuthenticateCertificate(t *testing.T) {
	p := testPolicy(t)
	tests := []struct {
		name    string
		cert    *x509.Certificate
		want    string
		wantErr error
	}{
		{"a URI SAN", certWith(t, pkix.Name{CommonName: "x"}, []string{"spiffe://ddte.dev/endpoint/a"}), "host-a", nil},
		{"a DNS SAN", certWith(t, pkix.Name{}, nil, "agent-1.example"), "agent-1", nil},
		{"the subject DN", certWith(t, pkix.Name{CommonName: "ops", Organization: []string{"ddte"}}, nil), "ops", nil},
		{"two names for the same principal", certWith(t, pkix.Name{}, []string{"spiffe://ddte.dev/te-agent/1"}, "agent-1.example"), "agent-1", nil},
		{"a name that matches nothing is ignored when another matches", certWith(t, pkix.Name{}, []string{"spiffe://other/x", "spiffe://ddte.dev/endpoint/a"}), "host-a", nil},
		{"no name matches", certWith(t, pkix.Name{CommonName: "ops"}, []string{"spiffe://ddte.dev/endpoint/other"}), "", ErrCertificateUnknown},
		{"matching is exact", certWith(t, pkix.Name{}, []string{"spiffe://ddte.dev/endpoint/a/"}), "", ErrCertificateUnknown},
		{"names of two principals", certWith(t, pkix.Name{}, []string{"spiffe://ddte.dev/endpoint/a", "spiffe://ddte.dev/te-agent/1"}), "", ErrCertificateAmbiguous},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := p.AuthenticateCertificate(tc.cert)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if err == nil && c.ID() != tc.want {
				t.Fatalf("principal = %q, want %q", c.ID(), tc.want)
			}
		})
	}
}

func TestRolesComeFromTheFile(t *testing.T) {
	p := testPolicy(t)
	for id, want := range map[string][2]bool{"host-a": {false, false}, "agent-1": {false, true}, "ops": {true, false}} {
		c, ok := p.Lookup(id)
		if !ok || c.Operator != want[0] || c.Agent != want[1] {
			t.Errorf("%s: operator=%v agent=%v, want %v", id, c.Operator, c.Agent, want)
		}
	}
}

func TestParseRejectsBadFiles(t *testing.T) {
	good := HashToken("x")
	base := "{id: a, tenant: t, tier: untrusted"
	tests := []struct{ name, yaml, want string }{
		{"an identity on two principals", "principals:\n- " + base + ", certificates: [{san_uri: 'spiffe://x/a'}]}\n- {id: b, tenant: t, tier: untrusted, certificates: [{san_uri: 'spiffe://x/a'}]}\n", "already belongs"},
		{"the same DN on two principals", "principals:\n- " + base + ", certificates: [{subject_dn: 'CN=a'}]}\n- {id: b, tenant: t, tier: untrusted, certificates: [{subject_dn: 'CN=a'}]}\n", "already belongs"},
		{"an entry with two kinds", "principals:\n- " + base + ", certificates: [{san_uri: 'spiffe://x/a', san_dns: a.example}]}\n", "exactly one"},
		{"an empty entry", "principals:\n- " + base + ", certificates: [{}]}\n", "exactly one"},
		{"an unknown field", "principals:\n- " + base + ", token_sha256: " + good + ", agnet: true}\n", "agnet"},
		{"a plain token", "principals:\n- " + base + ", token_sha256: hunter2}\n", "64 hex"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePolicy([]byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

func TestProtoRoundTrip(t *testing.T) {
	p := testPolicy(t)
	for _, withTokens := range []bool{true, false} {
		m := p.Proto(withTokens)
		for _, pp := range m.GetPrincipals() {
			if got := len(pp.GetStaticTokenSha256()) > 0; got && !withTokens {
				t.Fatalf("%s: a token hash was sent outside dev mode", pp.GetPrincipal().GetPrincipalId())
			}
		}
		q, err := FromProto(m)
		if err != nil {
			t.Fatal(err)
		}
		if q.Version() != 7 {
			t.Fatalf("version = %d", q.Version())
		}
		c, ok := q.Lookup("agent-1")
		if !ok || !c.Agent {
			t.Fatalf("agent role lost: %+v", c)
		}
		if _, err := q.AuthenticateCertificate(certWith(t, pkix.Name{}, nil, "agent-1.example")); err != nil {
			t.Fatalf("certificate identity lost: %v", err)
		}
		_, tokenOK := q.Authenticate("dummy-host")
		if tokenOK != withTokens {
			t.Fatalf("token resolves = %v with tokens sent = %v", tokenOK, withTokens)
		}
		if !q.AuthorizePath("host-a", PathRequest{IntentTemplate: "low-latency", Destination: netip.MustParsePrefix("10.1.0.0/16"), Source: netip.MustParseAddr("2001:db8:a::1")}) {
			t.Fatal("the decision changed across the stream")
		}
	}
}

// The example file in deploy/dev stays valid as the format grows.
func TestTheExamplePolicyParses(t *testing.T) {
	p, err := LoadPolicyFile("../../deploy/dev/policy.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if c, ok := p.Lookup("te-agent-1"); !ok || !c.Agent {
		t.Fatalf("te-agent-1 = %+v, %v", c, ok)
	}
	if c, ok := p.Lookup("lab-operator"); !ok || !c.Operator {
		t.Fatalf("lab-operator = %+v, %v", c, ok)
	}
}
