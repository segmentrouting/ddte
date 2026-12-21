// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slapi

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/natsconn"
)

// Router is one router to subscribe to.
type Router struct {
	Name string
	Addr string
}

// Config is the collector's configuration. Each key can come from a flag, an
// environment variable (DDTE_SLAPI_<KEY>) or the config file, in that order of
// precedence.
type Config struct {
	// Routers is a comma-separated list of name=host:port. The name becomes part
	// of the NATS subject.
	Routers string `yaml:"routers"`
	// NATSURL is the bus. Empty means do not publish (capture only).
	NATSURL string `yaml:"nats-url"`
	TLSCA   string `yaml:"tls-ca"`
	TLSCert string `yaml:"tls-cert"`
	TLSKey  string `yaml:"tls-key"`
	// SLTLSCA, SLTLSCert and SLTLSKey secure the connection to the routers.
	// Without them (and without SLInsecure) the system roots verify the router.
	SLTLSCA   string `yaml:"sl-tls-ca"`
	SLTLSCert string `yaml:"sl-tls-cert"`
	SLTLSKey  string `yaml:"sl-tls-key"`
	// SLSkipVerify accepts any certificate from the routers, for labs whose
	// routers present self-signed ones. The connection is still encrypted.
	SLSkipVerify bool `yaml:"sl-tls-skip-verify"`
	// SLUsername and SLPassword authenticate to the routers. They come only
	// from the environment (DDTE_SLAPI_USERNAME, DDTE_SLAPI_PASSWORD), never
	// from flags or the config file, so they stay out of process listings and
	// files.
	SLUsername string `yaml:"-"`
	SLPassword string `yaml:"-"`
	// SLInsecure uses plaintext to the routers. For labs only.
	SLInsecure bool `yaml:"sl-insecure"`
	// AllowNonLoopback lets SLInsecure reach a router that is not on loopback.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// Capture is a file that receives every record as JSON lines.
	Capture string `yaml:"capture"`
	// MaxMessageBytes splits larger data messages before publishing.
	MaxMessageBytes int `yaml:"max-message-bytes"`
}

var routerName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ParseConfig builds a Config from arguments, environment and an optional file.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{MaxMessageBytes: 512 << 10}
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	boolean := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	keys := []config.Key{
		{Name: "routers", Usage: "routers to subscribe to: name=host:port,name=host:port", Set: str(&cfg.Routers)},
		{Name: "nats-url", Usage: "NATS URL to publish to; empty means capture only", Set: str(&cfg.NATSURL)},
		{Name: "tls-ca", Usage: "CA certificate file for the NATS server", Set: str(&cfg.TLSCA)},
		{Name: "tls-cert", Usage: "NATS client certificate file", Set: str(&cfg.TLSCert)},
		{Name: "tls-key", Usage: "NATS client private key file", Set: str(&cfg.TLSKey)},
		{Name: "sl-tls-ca", Usage: "CA certificate file for the routers' Service Layer servers", Set: str(&cfg.SLTLSCA)},
		{Name: "sl-tls-cert", Usage: "client certificate file for the routers", Set: str(&cfg.SLTLSCert)},
		{Name: "sl-tls-key", Usage: "client private key file for the routers", Set: str(&cfg.SLTLSKey)},
		{Name: "sl-tls-skip-verify", Usage: "accept any router certificate, for self-signed lab routers", Boolean: true, Set: boolean(&cfg.SLSkipVerify)},
		{Name: "sl-insecure", Usage: "plaintext to the routers (lab only)", Boolean: true, Set: boolean(&cfg.SLInsecure)},
		{Name: "allow-non-loopback", Usage: "let -sl-insecure reach routers that are not on loopback", Boolean: true, Set: boolean(&cfg.AllowNonLoopback)},
		{Name: "capture", Usage: "file that receives every record as JSON lines", Set: str(&cfg.Capture)},
		{Name: "max-message-bytes", Usage: "split data messages larger than this before publishing", Set: func(v string) (err error) {
			cfg.MaxMessageBytes, err = strconv.Atoi(v)
			return err
		}},
	}
	err := config.Load("ddte-collector-slapi", "DDTE_SLAPI_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	cfg.SLUsername = getenv("DDTE_SLAPI_USERNAME")
	cfg.SLPassword = getenv("DDTE_SLAPI_PASSWORD")
	return cfg, cfg.Validate()
}

// RouterList parses Routers.
func (c Config) RouterList() ([]Router, error) {
	var out []Router
	seen := map[string]bool{}
	for _, item := range strings.Split(c.Routers, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		name, addr, ok := strings.Cut(item, "=")
		if !ok || !routerName.MatchString(name) {
			return nil, fmt.Errorf("router %q: want name=host:port, with a name of letters, digits, - and _", item)
		}
		if _, _, err := net.SplitHostPort(addr); err != nil {
			return nil, fmt.Errorf("router %q: %w", name, err)
		}
		if seen[name] {
			return nil, fmt.Errorf("router %q is listed twice", name)
		}
		seen[name] = true
		out = append(out, Router{Name: name, Addr: addr})
	}
	return out, nil
}

// NATS returns the bus connection settings.
func (c Config) NATS() natsconn.Settings {
	return natsconn.Settings{URL: c.NATSURL, CA: c.TLSCA, Cert: c.TLSCert, Key: c.TLSKey}
}

// Validate rejects settings that cannot work or that would send traffic
// unprotected off the machine.
func (c Config) Validate() error {
	rs, err := c.RouterList()
	if err != nil {
		return err
	}
	if len(rs) == 0 {
		return errors.New("no routers: set -routers name=host:port")
	}
	if c.NATSURL == "" && c.Capture == "" {
		return errors.New("nothing to do: set -nats-url to publish, -capture to record, or both")
	}
	if c.NATSURL != "" {
		if err := c.NATS().Validate(); err != nil {
			return err
		}
	}
	if c.MaxMessageBytes <= 0 {
		return errors.New("max-message-bytes must be positive")
	}
	if (c.SLTLSCert == "") != (c.SLTLSKey == "") {
		return errors.New("sl-tls-cert and sl-tls-key must be set together")
	}
	if (c.SLUsername == "") != (c.SLPassword == "") {
		return errors.New("DDTE_SLAPI_USERNAME and DDTE_SLAPI_PASSWORD must be set together")
	}
	if c.SLSkipVerify && (c.SLInsecure || c.SLTLSCA != "") {
		return errors.New("sl-tls-skip-verify conflicts with sl-insecure and sl-tls-ca")
	}
	if c.SLInsecure {
		if c.SLTLSCA != "" || c.SLTLSCert != "" {
			return errors.New("sl-insecure conflicts with the sl-tls settings")
		}
		for _, r := range rs {
			host, _, _ := net.SplitHostPort(r.Addr)
			if !c.AllowNonLoopback && !config.IsLoopback(host) {
				return fmt.Errorf("router %s (%s) is not loopback; -sl-insecure needs -allow-non-loopback for it", r.Name, r.Addr)
			}
			if c.SLUsername != "" && !config.IsLoopback(host) {
				return fmt.Errorf("router %s (%s): credentials are never sent over plaintext off loopback", r.Name, r.Addr)
			}
		}
	}
	return nil
}

// SLTLSConfig builds the TLS configuration for the router connections, or nil
// for plaintext.
func (c Config) SLTLSConfig() (*tls.Config, error) {
	if c.SLInsecure {
		return nil, nil
	}
	if c.SLSkipVerify {
		return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}, nil //nolint:gosec // lab-only, opted into by flag and warned about at startup
	}
	return natsconn.Settings{URL: "tls://routers", CA: c.SLTLSCA, Cert: c.SLTLSCert, Key: c.SLTLSKey}.TLSConfig()
}
