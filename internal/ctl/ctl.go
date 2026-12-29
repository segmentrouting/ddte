// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package ctl implements ddtectl, the DDTE command-line tool. It is modeled on
// kubectl: a noun and a verb (`ddtectl intent-template create ...`), tables for people
// and -o json for scripts. v0.1 is dev mode only: a static token from the
// environment and plaintext gRPC.
package ctl

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/mtls"
)

// Environment variables ddtectl reads. The token is never a flag: a flag shows
// in process lists and shell history.
const (
	TokenEnv    = "DDTE_CTL_TOKEN"
	PlatformEnv = "DDTE_CTL_PLATFORM"
	RegistryEnv = "DDTE_CTL_REGISTRY"
	AgentEnv    = "DDTE_CTL_AGENT"
	// TLSCAEnv, TLSCertEnv and TLSKeyEnv are the same as --tls-ca, --tls-cert
	// and --tls-key.
	TLSCAEnv   = "DDTE_CTL_TLS_CA"
	TLSCertEnv = "DDTE_CTL_TLS_CERT"
	TLSKeyEnv  = "DDTE_CTL_TLS_KEY"
	// AllowRemoteEnv set to "true" is the same as --allow-non-loopback, for a
	// container that reaches the servers over a private network.
	AllowRemoteEnv = "DDTE_CTL_ALLOW_NON_LOOPBACK"
)

const (
	defaultPlatform = "127.0.0.1:8443"
	defaultRegistry = "127.0.0.1:8445"
	defaultAgent    = "127.0.0.1:8444"
)

// Dialer opens a connection to addr that sends token with every call. Tests
// replace it; the default is plaintext gRPC with a bearer token (dev mode).
type Dialer func(addr, token string) (grpc.ClientConnInterface, func() error, error)

// Options are what Run needs from its surroundings, so tests need no real
// environment, terminal or network.
type Options struct {
	Getenv func(string) string
	Out    io.Writer
	Err    io.Writer
	// ReadFile reads the files named by -f.
	ReadFile func(string) ([]byte, error)
	// Dial is optional.
	Dial Dialer
	// DialTLS is optional. It opens an mTLS connection that presents a client
	// certificate; the default is the real thing.
	DialTLS func(addr string, f mtls.Files) (grpc.ClientConnInterface, func() error, error)
}

func defaultDialTLS(addr string, f mtls.Files) (grpc.ClientConnInterface, func() error, error) {
	tc, err := mtls.Client(f)
	if err != nil {
		return nil, nil, err
	}
	c, err := grpc.NewClient(addr, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
	if err != nil {
		return nil, nil, err
	}
	return c, c.Close, nil
}

func defaultDial(addr, token string) (grpc.ClientConnInterface, func() error, error) {
	c, err := grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(devauth.Token(token)))
	if err != nil {
		return nil, nil, err
	}
	return c, c.Close, nil
}

// errUsage marks an error that should be followed by the usage text.
var errUsage = errors.New("usage")

const usage = `ddtectl talks to the DDTE registry, a TE agent and, for topology and attributes, a platform (dev mode).

Usage:
  ddtectl topology show [nodes|links|prefixes] [--layer LAYER]
  ddtectl attribute list
  ddtectl attribute register NAME --type TYPE --applies-to KINDS [--freshness POLICY] [--ttl DURATION] [--description TEXT]
  ddtectl attribute set ELEMENT_KEY NAME VALUE
  ddtectl intent-template list
  ddtectl intent-template get NAME
  ddtectl intent-template create NAME [--flex-algo N] [--node-filter CEL] [--link-filter CEL] [--cost CEL] [--waypoint KEY]... [--exact]
  ddtectl intent-template create -f FILE
  ddtectl intent-template delete NAME
  ddtectl color list
  ddtectl color get COLOR
  ddtectl color set COLOR --intent-template NAME [--setup-priority N] [--hold-priority N] [--bandwidth BPS] [--association disjoint|co-routed]
  ddtectl color delete COLOR
  ddtectl path request DESTINATION --intent-template NAME [--source ADDR] [--bandwidth BPS]

Common flags:
  --registry ADDR        the registry, for intent-template and color (default 127.0.0.1:8445, or DDTE_CTL_REGISTRY)
  --platform ADDR        the platform, for topology and attribute (default 127.0.0.1:8443, or DDTE_CTL_PLATFORM)
  --agent ADDR           the TE agent, for path request (default 127.0.0.1:8444, or DDTE_CTL_AGENT)
  --tls-ca FILE          CA bundle that verifies the registry or the TE agent (default DDTE_CTL_TLS_CA)
  --tls-cert FILE        your client certificate for the registry or the TE agent (default DDTE_CTL_TLS_CERT)
  --tls-key FILE         its private key (default DDTE_CTL_TLS_KEY)
  --allow-non-loopback   talk to a non-loopback address; the token then crosses the network in clear text
  -o table|json          output format (default table)

With --tls-ca, --tls-cert and --tls-key (all three) the registry and the TE agent
are reached over mTLS and the certificate is the identity; no token is sent to
them. Use an operator's certificate for the registry and an endpoint's for path
request. The platform is always reached with the token (dev mode).

The token comes from DDTE_CTL_TOKEN: an operator token for topology, attribute,
intent template and color; an endpoint's token for path request.
`

// Run executes one ddtectl command. args excludes the program name.
func Run(ctx context.Context, args []string, o Options) error {
	if o.Dial == nil {
		o.Dial = defaultDial
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = io.WriteString(o.Out, usage)
		return nil
	}
	var err error
	switch args[0] {
	case "topology":
		err = runTopology(ctx, args[1:], o)
	case "attribute":
		err = runAttribute(ctx, args[1:], o)
	case "intent-template":
		err = runIntentTemplate(ctx, args[1:], o)
	case "color":
		err = runColor(ctx, args[1:], o)
	case "path":
		err = runPath(ctx, args[1:], o)
	default:
		err = fmt.Errorf("%w: unknown command %q", errUsage, args[0])
	}
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if errors.Is(err, errUsage) {
		_, _ = io.WriteString(o.Err, usage)
	}
	return err
}

// common holds the flags every command takes.
type common struct {
	platform, registry, agent string
	allowRemote               bool
	output                    string
	tls                       mtls.Files
}

// newFlags returns a flag set with the common flags registered.
func newFlags(name string, o Options, c *common) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(o.Err)
	fs.StringVar(&c.registry, "registry", envOr(o, RegistryEnv, defaultRegistry), "the registry address")
	fs.StringVar(&c.platform, "platform", envOr(o, PlatformEnv, defaultPlatform), "the platform address")
	fs.StringVar(&c.agent, "agent", envOr(o, AgentEnv, defaultAgent), "the TE agent address")
	fs.BoolVar(&c.allowRemote, "allow-non-loopback", o.Getenv(AllowRemoteEnv) == "true", "talk to a non-loopback address (the token travels in clear text)")
	fs.StringVar(&c.tls.CA, "tls-ca", o.Getenv(TLSCAEnv), "CA bundle that verifies the registry or the TE agent")
	fs.StringVar(&c.tls.Cert, "tls-cert", o.Getenv(TLSCertEnv), "client certificate for the registry")
	fs.StringVar(&c.tls.Key, "tls-key", o.Getenv(TLSKeyEnv), "private key of the client certificate")
	fs.StringVar(&c.output, "o", "table", "output format: table or json")
	return fs
}

func envOr(o Options, key, def string) string {
	if v := o.Getenv(key); v != "" {
		return v
	}
	return def
}

// parse is flag parsing that allows flags after positional arguments, as
// kubectl does: `intent-template create low-delay --flex-algo 128`. Flags and
// positionals may interleave; a literal -- ends flags.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// connect checks the address and the token, then dials. The returned function
// closes the connection.
func connect(o Options, c common, addr string, mtlsOK bool) (grpc.ClientConnInterface, func(), error) {
	if c.output != "table" && c.output != "json" {
		return nil, nil, fmt.Errorf("%w: -o must be table or json, not %q", errUsage, c.output)
	}
	if mtlsOK && c.tls.Set() {
		if !c.tls.Complete() {
			return nil, nil, fmt.Errorf("%w: --tls-ca, --tls-cert and --tls-key go together", errUsage)
		}
		dial := o.DialTLS
		if dial == nil {
			dial = defaultDialTLS
		}
		conn, closeFn, err := dial(addr, c.tls)
		if err != nil {
			return nil, nil, fmt.Errorf("connect to %s: %w", addr, err)
		}
		return conn, func() { _ = closeFn() }, nil
	}
	token := o.Getenv(TokenEnv)
	if token == "" {
		return nil, nil, fmt.Errorf("set %s to your dev-mode token", TokenEnv)
	}
	host := addr
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		host = strings.Trim(addr[:i], "[]")
	}
	if !c.allowRemote && !config.IsLoopback(host) {
		return nil, nil, fmt.Errorf("%s is not a loopback address; dev mode sends the token in clear text, so pass --allow-non-loopback to go on", addr)
	}
	conn, closeFn, err := o.Dial(addr, token)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to %s: %w", addr, err)
	}
	return conn, func() { _ = closeFn() }, nil
}
