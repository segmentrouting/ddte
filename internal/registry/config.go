// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package registry assembles ddte-registry, DDTE's one central service, and
// serves it. It runs with no platform process.
package registry

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/config"
)

// Config is ddte-registry's configuration. Each key can come from a flag, an
// environment variable (DDTE_REGISTRY_<KEY>) or the config file, in that order
// of precedence.
type Config struct {
	// Listen is the gRPC listen address.
	Listen string `yaml:"listen"`
	// Dev turns on dev mode: a loopback listener with no transport security.
	// It is the only mode implemented so far; mTLS and the registry's roles
	// arrive with the basic policy.
	Dev bool `yaml:"dev"`
	// AllowNonLoopback lets dev mode listen beyond loopback. Dev mode has no
	// transport security, so this is for lab use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// PostgresDSN is the registry's own database. It can hold a password, so
	// prefer the environment variable (DDTE_REGISTRY_POSTGRES_DSN) to the
	// flag, which shows in process lists. It is never logged.
	PostgresDSN string `yaml:"postgres-dsn"`
	// PostgresSchema keeps the registry's tables in their own schema.
	PostgresSchema string `yaml:"postgres-schema"`
}

// ParseConfig reads the configuration from the config file named by -config
// or DDTE_REGISTRY_CONFIG, the environment, and args, in increasing order of
// precedence, and validates it.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{Listen: "127.0.0.1:8444"}
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	boolean := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	keys := []config.Key{
		{Name: "listen", Usage: "gRPC listen address", Set: str(&cfg.Listen)},
		{Name: "dev", Usage: "dev mode: loopback, no transport security", Boolean: true, Set: boolean(&cfg.Dev)},
		{Name: "allow-non-loopback", Usage: "let dev mode listen beyond loopback (lab use only)", Boolean: true, Set: boolean(&cfg.AllowNonLoopback)},
		{Name: "postgres-dsn", Usage: "the registry's Postgres connection string (prefer the environment variable)", Set: str(&cfg.PostgresDSN)},
		{Name: "postgres-schema", Usage: "Postgres schema for the registry's tables", Set: str(&cfg.PostgresSchema)},
	}
	err := config.Load("ddte-registry", "DDTE_REGISTRY_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

// Validate rejects settings that cannot work or that would expose the dev-mode
// listener by accident.
func (c Config) Validate() error {
	if !c.Dev {
		return errors.New("only dev mode is implemented so far: pass -dev")
	}
	if c.PostgresDSN == "" {
		return errors.New("the registry needs -postgres-dsn: its state lives in its own database")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if !c.AllowNonLoopback && !config.IsLoopback(host) {
		return fmt.Errorf("listen %q is not loopback; dev mode binds to loopback unless -allow-non-loopback is set", c.Listen)
	}
	return nil
}
