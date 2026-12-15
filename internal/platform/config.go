// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package platform assembles the dsdn-platform services and serves them.
package platform

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/dsdn/internal/config"
)

// Config is dsdn-platform's configuration. Each key can come from a flag, an
// environment variable (DSDN_PLATFORM_<KEY>) or the config file, in that order
// of precedence.
type Config struct {
	// Listen is the gRPC listen address.
	Listen string `yaml:"listen"`
	// Dev turns on dev mode: static-token identity from PolicyFile. It is the
	// only mode implemented in v0.1.
	Dev bool `yaml:"dev"`
	// PolicyFile is the dev-mode static policy.
	PolicyFile string `yaml:"policy-file"`
	// AllowNonLoopback lets dev mode listen beyond loopback. Static tokens
	// cross the network in clear text, so this is for lab use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
}

// ParseConfig builds a Config from arguments, environment and an optional file.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{Listen: "127.0.0.1:8443"}
	boolSet := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	keys := []config.Key{
		{Name: "listen", Usage: "gRPC listen address", Set: func(v string) error { cfg.Listen = v; return nil }},
		{Name: "dev", Usage: "dev mode: static-token identity from the policy file", Boolean: true, Set: boolSet(&cfg.Dev)},
		{Name: "policy-file", Usage: "dev-mode policy file (YAML)", Set: func(v string) error { cfg.PolicyFile = v; return nil }},
		{Name: "allow-non-loopback", Usage: "let dev mode listen on a non-loopback address", Boolean: true, Set: boolSet(&cfg.AllowNonLoopback)},
	}
	err := config.Load("dsdn-platform", "DSDN_PLATFORM_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

// Validate rejects settings that cannot work or that would expose static
// tokens by accident.
func (c Config) Validate() error {
	if !c.Dev {
		return errors.New("only dev mode is implemented in v0.1: pass -dev with a -policy-file")
	}
	if c.PolicyFile == "" {
		return errors.New("dev mode needs -policy-file")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if !c.AllowNonLoopback && !isLoopback(host) {
		return fmt.Errorf("listen %q is not loopback; dev mode binds to loopback unless -allow-non-loopback is set", c.Listen)
	}
	return nil
}

// isLoopback is true only for an explicit loopback address or localhost; an
// empty host means all interfaces.
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
