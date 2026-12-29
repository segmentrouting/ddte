// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package mtlstest makes a throwaway certificate authority and the
// certificates tests need. Nothing here is for production.
package mtlstest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/segmentrouting/ddte/internal/mtls"
)

// PKI is one CA and the files it issued, in a temporary directory.
type PKI struct {
	t   *testing.T
	dir string
	ca  *x509.Certificate
	key *ecdsa.PrivateKey
	n   int64
	// CAFile is the CA certificate in PEM.
	CAFile string
}

// New makes a CA.
func New(t *testing.T) *PKI {
	t.Helper()
	key := newKey(t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ddte test CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	p := &PKI{t: t, dir: t.TempDir(), ca: ca, key: key, n: 1}
	p.CAFile = p.write("ca.pem", "CERTIFICATE", der)
	return p
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func (p *PKI) write(name, typ string, der []byte) string {
	path := filepath.Join(p.dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		p.t.Fatal(err)
	}
	return path
}

// Server issues a server certificate for the DNS names and loopback.
func (p *PKI) Server(name string, dns ...string) mtls.Files {
	return p.issue(name, x509.ExtKeyUsageServerAuth, nil, dns)
}

// ServerAt issues a server certificate that also names the given IP addresses,
// for a test whose clients dial one.
func (p *PKI) ServerAt(name string, ips ...net.IP) mtls.Files {
	return p.issueIPs(name, pkix.Name{CommonName: name}, x509.ExtKeyUsageServerAuth, nil, nil, ips)
}

// Client issues a client certificate with a URI name, for example
// "spiffe://ddte.dev/te-agent/a". The subject is a common name that matches
// no principal, so the URI is what identifies it.
func (p *PKI) Client(name, uri string) mtls.Files {
	u, err := url.Parse(uri)
	if err != nil {
		p.t.Fatal(err)
	}
	return p.issue(name, x509.ExtKeyUsageClientAuth, []*url.URL{u}, nil)
}

// ClientWith issues a client certificate with the given subject and names.
func (p *PKI) ClientWith(name string, subject pkix.Name, uris []string, dns []string) mtls.Files {
	var us []*url.URL
	for _, s := range uris {
		u, err := url.Parse(s)
		if err != nil {
			p.t.Fatal(err)
		}
		us = append(us, u)
	}
	return p.issueFull(name, subject, x509.ExtKeyUsageClientAuth, us, dns)
}

func (p *PKI) issue(name string, usage x509.ExtKeyUsage, uris []*url.URL, dns []string) mtls.Files {
	return p.issueFull(name, pkix.Name{CommonName: name}, usage, uris, dns)
}

func (p *PKI) issueFull(name string, subject pkix.Name, usage x509.ExtKeyUsage, uris []*url.URL, dns []string) mtls.Files {
	return p.issueIPs(name, subject, usage, uris, dns, nil)
}

func (p *PKI) issueIPs(name string, subject pkix.Name, usage x509.ExtKeyUsage, uris []*url.URL, dns []string, ips []net.IP) mtls.Files {
	p.t.Helper()
	p.n++
	key := newKey(p.t)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(p.n), Subject: subject,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
		URIs: uris, DNSNames: append([]string{"localhost"}, dns...), IPAddresses: append([]net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}, ips...),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.ca, &key.PublicKey, p.key)
	if err != nil {
		p.t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		p.t.Fatal(err)
	}
	return mtls.Files{
		Cert: p.write(name+".pem", "CERTIFICATE", der),
		Key:  p.write(name+".key", "EC PRIVATE KEY", kder),
		CA:   p.CAFile,
	}
}
