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
	"time"

	"gopkg.in/yaml.v3"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/registry/bandwidth"
	"github.com/segmentrouting/ddte/internal/registry/group"
	"github.com/segmentrouting/ddte/internal/registry/policy"
)

// bandwidthOptions is the part of the configuration the bandwidth registry
// uses.
func (c Config) bandwidthOptions() bandwidth.Options {
	return bandwidth.Options{
		SweepInterval:    c.SweepInterval,
		EventRetention:   c.EventRetention,
		CapacityHoldDown: c.CapacityHoldDown,
	}
}

// groupOptions is the part of the configuration the group registry uses.
func (c Config) groupOptions() group.Options {
	return group.Options{Lease: c.DesignationLease, Retention: c.EventRetention}
}

// Config is ddte-registry's configuration. Each key can come from a flag, an
// environment variable (DDTE_REGISTRY_<KEY>) or the config file, in that order
// of precedence.
type Config struct {
	// Listen is the gRPC listen address.
	Listen string `yaml:"listen"`
	// Dev turns on dev mode: static tokens from the policy file are accepted,
	// and with no TLS files the listener is plaintext and must be loopback.
	// Without it the registry serves mTLS only and takes identities from
	// client certificates.
	Dev bool `yaml:"dev"`
	// AllowNonLoopback lets a dev-mode plaintext listener bind beyond
	// loopback. For lab use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// PolicyFile is the basic policy: the principals, their roles and
	// certificate identities. The registry polls it and reloads on SIGHUP.
	PolicyFile string `yaml:"policy-file"`
	// PolicyPoll is how often the policy file is checked for a change.
	PolicyPoll time.Duration `yaml:"policy-poll"`
	// TLSCert, TLSKey and TLSClientCA make the listener mTLS: TLS 1.3, and a
	// client certificate required and verified against TLSClientCA. Needed
	// outside dev mode; in dev mode all three or none.
	TLSCert     string `yaml:"tls-cert"`
	TLSKey      string `yaml:"tls-key"`
	TLSClientCA string `yaml:"tls-client-ca"`
	// PostgresDSN is the registry's own database. It can hold a password, so
	// prefer the environment variable (DDTE_REGISTRY_POSTGRES_DSN) to the
	// flag, which shows in process lists. It is never logged.
	PostgresDSN string `yaml:"postgres-dsn"`
	// PostgresSchema keeps the registry's tables in their own schema.
	PostgresSchema string `yaml:"postgres-schema"`
	// SweepInterval is how often the registry releases expired reservations,
	// enforces the capacity hold-down and prunes old events.
	SweepInterval time.Duration `yaml:"sweep-interval"`
	// EventRetention is how long preemption and expiry events are kept in the
	// database.
	EventRetention time.Duration `yaml:"event-retention"`
	// CapacityHoldDown is how long a link's reported capacity must stay below
	// the bandwidth held on it before reservations are preempted to fit.
	CapacityHoldDown time.Duration `yaml:"capacity-hold-down"`
	// DesignationLease is how long an association group's designated agent
	// keeps its designation without renewing; agents renew at a third of it.
	DesignationLease time.Duration `yaml:"designation-lease"`
	// Platform is the address of ddte-platform, which is optional. With one,
	// a template that names an operator attribute is checked against the
	// platform's attribute registry; without one it is refused.
	Platform string `yaml:"platform"`
	// PlatformToken is the dev-mode token for the platform, read from
	// PlatformTokenEnv, never from a flag or a file.
	PlatformToken string `yaml:"-"`
}

// PlatformTokenEnv is the environment variable that holds the registry's
// credential for the platform.
const PlatformTokenEnv = "DDTE_REGISTRY_PLATFORM_TOKEN"

// ParseConfig reads the configuration from the config file named by -config
// or DDTE_REGISTRY_CONFIG, the environment, and args, in increasing order of
// precedence, and validates it.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{
		Listen:           "127.0.0.1:8445",
		SweepInterval:    bandwidth.DefaultSweepInterval,
		EventRetention:   bandwidth.DefaultEventRetention,
		CapacityHoldDown: bandwidth.DefaultCapacityHoldDown,
		DesignationLease: group.DefaultLease,
		PolicyPoll:       policy.DefaultPoll,
	}
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	boolean := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	duration := func(p *time.Duration) func(string) error {
		return func(v string) (err error) { *p, err = time.ParseDuration(v); return err }
	}
	keys := []config.Key{
		{Name: "listen", Usage: "gRPC listen address", Set: str(&cfg.Listen)},
		{Name: "dev", Usage: "dev mode: loopback, no transport security", Boolean: true, Set: boolean(&cfg.Dev)},
		{Name: "allow-non-loopback", Usage: "let dev mode listen beyond loopback (lab use only)", Boolean: true, Set: boolean(&cfg.AllowNonLoopback)},
		{Name: "postgres-dsn", Usage: "the registry's Postgres connection string (prefer the environment variable)", Set: str(&cfg.PostgresDSN)},
		{Name: "postgres-schema", Usage: "Postgres schema for the registry's tables", Set: str(&cfg.PostgresSchema)},
		{Name: "sweep-interval", Usage: "how often expired reservations are released, the capacity hold-down enforced and old events pruned (default 10s)", Set: duration(&cfg.SweepInterval)},
		{Name: "event-retention", Usage: "how long preemption and expiry events are kept (default 24h)", Set: duration(&cfg.EventRetention)},
		{Name: "capacity-hold-down", Usage: "how long a link's capacity must stay below what is held before reservations are preempted (default 5m)", Set: duration(&cfg.CapacityHoldDown)},
		{Name: "platform", Usage: "ddte-platform address, optional: checks operator attribute names in intent templates", Set: str(&cfg.Platform)},
		{Name: "policy-file", Usage: "the basic policy file: principals, roles and certificate identities", Set: str(&cfg.PolicyFile)},
		{Name: "policy-poll", Usage: "how often the policy file is checked for a change (default 10s)", Set: duration(&cfg.PolicyPoll)},
		{Name: "tls-cert", Usage: "server certificate (PEM)", Set: str(&cfg.TLSCert)},
		{Name: "tls-key", Usage: "server private key (PEM)", Set: str(&cfg.TLSKey)},
		{Name: "tls-client-ca", Usage: "CA bundle that verifies client certificates", Set: str(&cfg.TLSClientCA)},
		{Name: "designation-lease", Usage: "how long an association group's designated agent keeps its designation without renewing (default 30s)", Set: duration(&cfg.DesignationLease)},
	}
	err := config.Load("ddte-registry", "DDTE_REGISTRY_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	cfg.PlatformToken = getenv(PlatformTokenEnv)
	return cfg, cfg.Validate()
}

// Validate rejects settings that cannot work or that would expose the dev-mode
// listener by accident.
func (c Config) Validate() error {
	tls := mtls.Files{Cert: c.TLSCert, Key: c.TLSKey, CA: c.TLSClientCA}
	if !c.Dev && !tls.Complete() {
		return errors.New("outside dev mode the registry needs -tls-cert, -tls-key and -tls-client-ca: it serves mTLS only")
	}
	if tls.Set() && !tls.Complete() {
		return errors.New("-tls-cert, -tls-key and -tls-client-ca go together")
	}
	if c.PolicyFile == "" {
		return errors.New("the registry needs -policy-file: every method checks the caller's role against it")
	}
	for name, d := range map[string]time.Duration{
		"policy-poll": c.PolicyPoll, "sweep-interval": c.SweepInterval, "event-retention": c.EventRetention, "capacity-hold-down": c.CapacityHoldDown, "designation-lease": c.DesignationLease,
	} {
		if d <= 0 {
			return fmt.Errorf("%s must be positive, got %s", name, d)
		}
	}
	if c.Platform != "" && c.PlatformToken == "" {
		return fmt.Errorf("the platform connection runs in dev mode and needs the platform token in the environment variable %s when a platform is configured", PlatformTokenEnv)
	}
	if c.PostgresDSN == "" {
		return errors.New("the registry needs -postgres-dsn: its state lives in its own database")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if !tls.Complete() && !c.AllowNonLoopback && !config.IsLoopback(host) {
		return fmt.Errorf("listen %q is not loopback; a plaintext dev-mode listener binds to loopback unless -allow-non-loopback is set", c.Listen)
	}
	return nil
}
