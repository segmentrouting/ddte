// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package natsconn holds the NATS connection settings shared by every
// component that talks to the bus: the replay collector and the platform.
package natsconn

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// Settings say how to reach NATS.
type Settings struct {
	URL string
	// CA is a PEM file of certificates that sign the server's certificate.
	CA string
	// Cert and Key are the client certificate and key, for mTLS.
	Cert, Key string
}

// Validate rejects settings that cannot work, or that would send traffic
// unprotected off the machine.
func (s Settings) Validate() error {
	if (s.Cert == "") != (s.Key == "") {
		return errors.New("tls-cert and tls-key must be set together")
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return fmt.Errorf("nats-url: %w", err)
	}
	if !s.UsesTLS() && !isLoopback(u.Hostname()) {
		return fmt.Errorf("nats-url %q is not loopback and no TLS is configured; set tls-ca (and tls-cert, tls-key for mTLS)", s.URL)
	}
	return nil
}

// UsesTLS reports whether the connection will be secured.
func (s Settings) UsesTLS() bool {
	return s.CA != "" || s.Cert != "" || strings.HasPrefix(s.URL, "tls://")
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// TLSConfig builds the client TLS configuration, or nil for plaintext.
func (s Settings) TLSConfig() (*tls.Config, error) {
	if !s.UsesTLS() {
		return nil, nil
	}
	t := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.CA != "" {
		pem, err := os.ReadFile(s.CA)
		if err != nil {
			return nil, err
		}
		t.RootCAs = x509.NewCertPool()
		if !t.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no certificate", s.CA)
		}
	}
	if s.Cert != "" {
		pair, err := tls.LoadX509KeyPair(s.Cert, s.Key)
		if err != nil {
			return nil, err
		}
		t.Certificates = []tls.Certificate{pair}
	}
	return t, nil
}
