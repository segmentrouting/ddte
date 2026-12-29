// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package mtls builds the TLS settings DDTE's components share: TLS 1.3 at
// least, and client certificates required and verified on a server. The
// certificate and key are read again when their files change, so short-lived
// certificates can be renewed without a restart. There is no revocation
// checking; see the open question on revocation in docs/open-questions.md.
//
// The CA bundle is read once, when the server or client is built. Rotating a
// CA, or adding one to the bundle, takes a restart of the component that holds
// it; only the certificate and key reload. Certificates are renewed far more
// often than CAs, and a restart is cheap because the agents and the registry
// keep what they hold on disk.
package mtls

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Files names a certificate, its private key and the CA bundle that verifies
// the peer. For a server the bundle verifies client certificates; for a
// client it verifies the server.
type Files struct {
	Cert, Key, CA string
}

// Set reports whether any file is named.
func (f Files) Set() bool { return f.Cert != "" || f.Key != "" || f.CA != "" }

// Complete reports whether all three files are named.
func (f Files) Complete() bool { return f.Cert != "" && f.Key != "" && f.CA != "" }

// keypair reloads a certificate and key when either file changes.
type keypair struct {
	cert, key string

	mu     sync.Mutex
	loaded *tls.Certificate
	stamp  [2]stamp
}

type stamp struct {
	mod  time.Time
	size int64
}

func stampOf(path string) (stamp, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}, err
	}
	return stamp{fi.ModTime(), fi.Size()}, nil
}

func (k *keypair) get() (*tls.Certificate, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	cs, err1 := stampOf(k.cert)
	ks, err2 := stampOf(k.key)
	if err := errors.Join(err1, err2); err != nil {
		if k.loaded != nil {
			return k.loaded, nil // keep serving the last good pair
		}
		return nil, err
	}
	if k.loaded != nil && k.stamp == [2]stamp{cs, ks} {
		return k.loaded, nil
	}
	c, err := tls.LoadX509KeyPair(k.cert, k.key)
	if err != nil {
		if k.loaded != nil {
			return k.loaded, nil
		}
		return nil, fmt.Errorf("load certificate and key: %w", err)
	}
	k.loaded, k.stamp = &c, [2]stamp{cs, ks}
	return k.loaded, nil
}

func pool(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CA bundle: %w", err)
	}
	p := x509.NewCertPool()
	if !p.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("CA bundle %s holds no certificate", path)
	}
	return p, nil
}

// Server returns a server configuration that requires and verifies a client
// certificate. The files are checked once now, so a bad path stops the start.
func Server(f Files) (*tls.Config, error) {
	if !f.Complete() {
		return nil, errors.New("a server needs a certificate, a key and a CA bundle for client certificates")
	}
	ca, err := pool(f.CA)
	if err != nil {
		return nil, err
	}
	kp := &keypair{cert: f.Cert, key: f.Key}
	if _, err := kp.get(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:     tls.VersionTLS13,
		ClientAuth:     tls.RequireAndVerifyClientCert,
		ClientCAs:      ca,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return kp.get() },
	}, nil
}

// Client returns a client configuration that presents a certificate and
// verifies the server against the CA bundle.
func Client(f Files) (*tls.Config, error) {
	if !f.Complete() {
		return nil, errors.New("a client needs a certificate, a key and a CA bundle for the server")
	}
	ca, err := pool(f.CA)
	if err != nil {
		return nil, err
	}
	kp := &keypair{cert: f.Cert, key: f.Key}
	if _, err := kp.get(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:           tls.VersionTLS13,
		RootCAs:              ca,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return kp.get() },
	}, nil
}
