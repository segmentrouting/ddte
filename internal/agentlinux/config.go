// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package agentlinux is the Linux endpoint agent: it asks a TE agent for
// the paths in its route file and programs each answer as a seg6 encapsulation
// route through netlink. It renews leases, applies pushed replacements, and
// replays what it has installed when a session reconnects.
package agentlinux

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/mtls"
)

// TokenEnv is the environment variable that holds the agent's credential for
// the TE agent. It is read from the environment only: a flag shows in
// process lists and a file is easy to commit.
const TokenEnv = "DDTE_AGENT_LINUX_TOKEN"

// Version is reported to the TE agent in Hello.
const Version = "v0.1-dev"

// mainTable is the Linux main routing table.
const mainTable = 254

// Config is ddte-agent-linux's configuration. Each key can come from a flag,
// an environment variable (DDTE_AGENT_LINUX_<KEY>) or the config file, in that
// order of precedence.
type Config struct {
	// Agents are the TE agents to use, in order of preference.
	Agents []string `yaml:"agents"`
	// Dev turns on dev mode: plaintext gRPC and a static token, when no client
	// certificate is configured. With one, the host talks mTLS in either mode.
	Dev bool `yaml:"dev"`
	// TLS is the host's client certificate, its key and the CA bundle that
	// verifies the TE agent. All three, or none in dev mode.
	TLS mtls.Files `yaml:"-"`
	// TLSCA, TLSCert and TLSKey are TLS's files.
	TLSCA   string `yaml:"tls-ca"`
	TLSCert string `yaml:"tls-cert"`
	TLSKey  string `yaml:"tls-key"`
	// AllowNonLoopback lets dev mode talk to an agent beyond loopback. The
	// static token then crosses the network in clear text, so this is for lab
	// use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// Token is read from TokenEnv, never from a flag or a file.
	Token string `yaml:"-"`
	// RoutesFile lists the paths to keep installed (YAML).
	RoutesFile string `yaml:"routes-file"`
	// EndpointName is informational; the server never uses it for policy.
	EndpointName string `yaml:"endpoint-name"`
	// SourceAddresses are the host's data-plane addresses, declared in Hello.
	SourceAddresses []string `yaml:"source-addresses"`
	// MaxSIDDepth is the most segments the host pushes in one SRH.
	MaxSIDDepth uint32 `yaml:"max-sid-depth"`
	// EncapFlavors are the encapsulations the host declares, most preferred
	// first: "h-encaps-red" (kernel 5.7 or later) and "h-encaps".
	EncapFlavors []string `yaml:"encap-flavors"`
	// DefaultInterface and DefaultTable apply to routes that name neither.
	DefaultInterface string `yaml:"default-interface"`
	DefaultTable     int    `yaml:"default-table"`
	// RouteProtocol marks the routes the agent owns. Only routes with this
	// protocol are ever flushed or removed.
	RouteProtocol int `yaml:"route-protocol"`
	// RetryInterval is how long to wait before asking again for a path that
	// was refused, withdrawn or lost.
	RetryInterval time.Duration `yaml:"retry-interval"`
	// ReconnectDelay is the wait before the next session attempt.
	ReconnectDelay time.Duration `yaml:"reconnect-delay"`
}

// ParseConfig builds a Config from arguments, environment and an optional file.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (Config, error) {
	cfg := Config{
		Agents: []string{"127.0.0.1:8444"}, MaxSIDDepth: 8, EncapFlavors: []string{"h-encaps-red", "h-encaps"},
		DefaultTable: mainTable, RouteProtocol: 201, RetryInterval: 10 * time.Second, ReconnectDelay: 3 * time.Second,
	}
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	list := func(p *[]string) func(string) error {
		return func(v string) error {
			*p = nil
			for _, s := range strings.Split(v, ",") {
				if s = strings.TrimSpace(s); s != "" {
					*p = append(*p, s)
				}
			}
			return nil
		}
	}
	num := func(p *int) func(string) error {
		return func(v string) (err error) { *p, err = strconv.Atoi(v); return err }
	}
	dur := func(p *time.Duration) func(string) error {
		return func(v string) (err error) { *p, err = time.ParseDuration(v); return err }
	}
	keys := []config.Key{
		{Name: "agents", Usage: "TE agent addresses, comma separated, most preferred first", Set: list(&cfg.Agents)},
		{Name: "dev", Usage: "dev mode: plaintext gRPC and a static token when no client certificate is set", Boolean: true, Set: func(v string) (err error) { cfg.Dev, err = strconv.ParseBool(v); return err }},
		{Name: "allow-non-loopback", Usage: "let dev mode talk to a non-loopback agent", Boolean: true, Set: func(v string) (err error) { cfg.AllowNonLoopback, err = strconv.ParseBool(v); return err }},
		{Name: "tls-ca", Usage: "CA bundle that verifies the TE agent's certificate", Set: str(&cfg.TLSCA)},
		{Name: "tls-cert", Usage: "this host's client certificate for the TE agent", Set: str(&cfg.TLSCert)},
		{Name: "tls-key", Usage: "private key of the host's client certificate", Set: str(&cfg.TLSKey)},
		{Name: "routes-file", Usage: "the paths to keep installed (YAML)", Set: str(&cfg.RoutesFile)},
		{Name: "endpoint-name", Usage: "a name for this host, for logs", Set: str(&cfg.EndpointName)},
		{Name: "source-addresses", Usage: "this host's data-plane addresses, comma separated", Set: list(&cfg.SourceAddresses)},
		{Name: "max-sid-depth", Usage: "most segments this host pushes in one SRH (default 8)", Set: func(v string) error {
			n, err := strconv.ParseUint(v, 10, 32)
			cfg.MaxSIDDepth = uint32(n)
			return err
		}},
		{Name: "encap-flavors", Usage: "encapsulations to declare, comma separated: h-encaps-red, h-encaps", Set: list(&cfg.EncapFlavors)},
		{Name: "default-interface", Usage: "outbound interface for routes that name none", Set: str(&cfg.DefaultInterface)},
		{Name: "default-table", Usage: "routing table for routes that name none (default 254, main)", Set: num(&cfg.DefaultTable)},
		{Name: "route-protocol", Usage: "netlink protocol number marking the agent's routes (default 201)", Set: num(&cfg.RouteProtocol)},
		{Name: "retry-interval", Usage: "wait before asking again for a path that was refused (default 10s)", Set: dur(&cfg.RetryInterval)},
		{Name: "reconnect-delay", Usage: "wait before the next session attempt (default 3s)", Set: dur(&cfg.ReconnectDelay)},
	}
	err := config.Load("ddte-agent-linux", "DDTE_AGENT_LINUX_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	cfg.Token = getenv(TokenEnv)
	return cfg, cfg.Validate()
}

// flavors maps the configured names to API values.
var flavors = map[string]commonpb.EncapFlavor{
	"h-encaps":     commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS,
	"h-encaps-red": commonpb.EncapFlavor_ENCAP_FLAVOR_H_ENCAPS_RED,
}

// Validate rejects settings that cannot work or that would expose the static
// token by accident.
func (c Config) Validate() error {
	tls := c.tlsFiles()
	if tls.Set() && !tls.Complete() {
		return errors.New("tls-ca, tls-cert and tls-key go together")
	}
	if !tls.Set() {
		if !c.Dev {
			return errors.New("outside dev mode the TE agent connection needs mTLS: set tls-ca, tls-cert and tls-key")
		}
		if c.Token == "" {
			return fmt.Errorf("dev mode with no client certificate needs the token in the environment variable %s", TokenEnv)
		}
	}
	if len(c.Agents) == 0 {
		return errors.New("agents is required")
	}
	for _, a := range c.Agents {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			return fmt.Errorf("agent %q: %w", a, err)
		}
		if !tls.Set() && !c.AllowNonLoopback && !config.IsLoopback(host) {
			return fmt.Errorf("agent %q is not loopback; dev mode sends its token in clear text, so it talks only to loopback unless -allow-non-loopback is set", a)
		}
	}
	if c.RoutesFile == "" {
		return errors.New("routes-file is required")
	}
	if len(c.EncapFlavors) == 0 {
		return errors.New("encap-flavors is empty")
	}
	for _, f := range c.EncapFlavors {
		if _, ok := flavors[f]; !ok {
			return fmt.Errorf("encap-flavors: %q is not h-encaps-red or h-encaps", f)
		}
	}
	for _, s := range c.SourceAddresses {
		if _, err := parseAddr(s); err != nil {
			return fmt.Errorf("source-addresses: %w", err)
		}
	}
	if c.DefaultTable < 1 || c.DefaultTable > 252 && c.DefaultTable != mainTable {
		return fmt.Errorf("default-table %d is not a usable table", c.DefaultTable)
	}
	if c.RouteProtocol < 1 || c.RouteProtocol > 255 {
		return fmt.Errorf("route-protocol %d is outside 1 to 255", c.RouteProtocol)
	}
	if c.RetryInterval <= 0 || c.ReconnectDelay < 0 {
		return errors.New("retry-interval must be positive and reconnect-delay not negative")
	}
	return nil
}

// capabilities is what the host declares in Hello.
func (c Config) capabilities() *commonpb.Capabilities {
	caps := &commonpb.Capabilities{
		MaxSidDepth:       c.MaxSIDDepth,
		UsidModes:         []commonpb.UsidMode{commonpb.UsidMode_USID_MODE_UN, commonpb.UsidMode_USID_MODE_UA},
		UsidFormat:        &commonpb.SidStructure{LocatorBlockLength: 32, LocatorNodeLength: 16, FunctionLength: 16},
		ProgrammingTarget: commonpb.ProgrammingTarget_PROGRAMMING_TARGET_LINUX_SEG6,
	}
	for _, f := range c.EncapFlavors {
		caps.EncapFlavors = append(caps.EncapFlavors, flavors[f])
	}
	return caps
}

// tlsFiles is the client certificate settings, from either the struct field or
// the file keys.
func (c Config) tlsFiles() mtls.Files {
	if c.TLS.Set() {
		return c.TLS
	}
	return mtls.Files{CA: c.TLSCA, Cert: c.TLSCert, Key: c.TLSKey}
}
