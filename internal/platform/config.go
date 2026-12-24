// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package platform assembles the ddte-platform services and serves them.
package platform

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/natsconn"
	"github.com/segmentrouting/ddte/internal/topology/ingest"
	"github.com/segmentrouting/ddte/internal/topology/sources"
)

// Config is ddte-platform's configuration. Each key can come from a flag, an
// environment variable (DDTE_PLATFORM_<KEY>) or the config file, in that order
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

	// PostgresDSN turns the topology service on: the graph store lives there.
	// It can hold a password, so prefer the environment variable
	// (DDTE_PLATFORM_POSTGRES_DSN) to the flag, which shows in process lists.
	// It is never logged.
	PostgresDSN string `yaml:"postgres-dsn"`
	// PostgresSchema keeps the topology tables in their own schema.
	PostgresSchema string `yaml:"postgres-schema"`
	// NATSURL is the bus. With it, the platform ingests the GoBMP feed and
	// publishes topology changes; without it, it serves what the store holds.
	NATSURL string `yaml:"nats-url"`
	// NATSStream is the JetStream stream GoBMP publishes to.
	NATSStream string `yaml:"nats-stream"`
	// NATSStreamMaxAge is how long the platform keeps messages in that
	// stream. The platform creates the stream, with limits retention, before
	// GoBMP does, because GoBMP's own stream (interest retention, 15 minutes)
	// keeps nothing for a platform that is down or restarting.
	NATSStreamMaxAge time.Duration `yaml:"nats-stream-max-age"`
	// TLSCA, TLSCert and TLSKey secure the NATS connection (mTLS with a cert).
	TLSCA   string `yaml:"tls-ca"`
	TLSCert string `yaml:"tls-cert"`
	TLSKey  string `yaml:"tls-key"`
	// SourceHoldDown is how long the elements a lost BMP peer announced stay
	// before they are removed, so a quick reconnect does not flap the topology.
	SourceHoldDown time.Duration `yaml:"source-hold-down"`
	// SourceSweepWindow is how long a BMP peer that came back, or whose BMP
	// session restarted, has to announce its elements again before the ones it
	// did not are removed.
	SourceSweepWindow time.Duration `yaml:"source-sweep-window"`
	// ChangeLogRetention is how long the topology change log is kept. A
	// consumer asking for an older sequence must take a new snapshot.
	ChangeLogRetention time.Duration `yaml:"change-log-retention"`
}

// ParseConfig builds a Config from arguments, environment and an optional file.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{Listen: "127.0.0.1:8443", NATSStream: "goBMP", NATSStreamMaxAge: ingest.DefaultStreamMaxAge, SourceHoldDown: sources.DefaultHoldDown, SourceSweepWindow: sources.DefaultSweepWindow, ChangeLogRetention: 24 * time.Hour}
	boolSet := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	keys := []config.Key{
		{Name: "listen", Usage: "gRPC listen address", Set: func(v string) error { cfg.Listen = v; return nil }},
		{Name: "dev", Usage: "dev mode: static-token identity from the policy file", Boolean: true, Set: boolSet(&cfg.Dev)},
		{Name: "policy-file", Usage: "dev-mode policy file (YAML)", Set: func(v string) error { cfg.PolicyFile = v; return nil }},
		{Name: "allow-non-loopback", Usage: "let dev mode listen on a non-loopback address", Boolean: true, Set: boolSet(&cfg.AllowNonLoopback)},
	}
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	keys = append(keys,
		config.Key{Name: "postgres-dsn", Usage: "Postgres connection string; turns the topology service on (prefer the environment variable)", Set: str(&cfg.PostgresDSN)},
		config.Key{Name: "postgres-schema", Usage: "Postgres schema for the topology tables", Set: str(&cfg.PostgresSchema)},
		config.Key{Name: "nats-url", Usage: "NATS URL; ingests the GoBMP feed and publishes topology changes", Set: str(&cfg.NATSURL)},
		config.Key{Name: "nats-stream", Usage: "JetStream stream GoBMP publishes to", Set: str(&cfg.NATSStream)},
		config.Key{Name: "nats-stream-max-age", Usage: "how long to keep GoBMP messages in the stream, for example 168h", Set: func(v string) (err error) {
			cfg.NATSStreamMaxAge, err = time.ParseDuration(v)
			return err
		}},
		config.Key{Name: "source-hold-down", Usage: "how long the elements of a lost BMP peer stay, for example 30s", Set: func(v string) (err error) {
			cfg.SourceHoldDown, err = time.ParseDuration(v)
			return err
		}},
		config.Key{Name: "source-sweep-window", Usage: "how long a BMP peer that came back has to announce its elements again, for example 5m", Set: func(v string) (err error) {
			cfg.SourceSweepWindow, err = time.ParseDuration(v)
			return err
		}},
		config.Key{Name: "tls-ca", Usage: "CA certificate file for the NATS server", Set: str(&cfg.TLSCA)},
		config.Key{Name: "tls-cert", Usage: "NATS client certificate file", Set: str(&cfg.TLSCert)},
		config.Key{Name: "tls-key", Usage: "NATS client private key file", Set: str(&cfg.TLSKey)},
		config.Key{Name: "change-log-retention", Usage: "how long to keep the topology change log, for example 24h", Set: func(v string) (err error) {
			cfg.ChangeLogRetention, err = time.ParseDuration(v)
			return err
		}},
	)
	err := config.Load("ddte-platform", "DDTE_PLATFORM_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	return cfg, cfg.Validate()
}

// NATS returns the bus connection settings.
func (c Config) NATS() natsconn.Settings {
	return natsconn.Settings{URL: c.NATSURL, CA: c.TLSCA, Cert: c.TLSCert, Key: c.TLSKey}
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
	if c.NATSURL != "" {
		if c.PostgresDSN == "" {
			return errors.New("nats-url needs postgres-dsn: the topology service stores what it ingests")
		}
		if err := c.NATS().Validate(); err != nil {
			return err
		}
	}
	if c.NATSStreamMaxAge <= 0 {
		return errors.New("nats-stream-max-age must be positive")
	}
	if c.SourceHoldDown <= 0 || c.SourceSweepWindow <= 0 {
		return errors.New("source-hold-down and source-sweep-window must be positive")
	}
	if c.ChangeLogRetention <= 0 {
		return errors.New("change-log-retention must be positive")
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
