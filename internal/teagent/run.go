// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"gopkg.in/yaml.v3"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/runner"
	"github.com/segmentrouting/ddte/internal/teagent/feed"
	"github.com/segmentrouting/ddte/internal/teagent/slfeed"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// TokenEnv is the environment variable that holds the agent's credential for
// the platform. It is read from the environment only: a flag shows in process
// lists and a file is easy to commit.
const TokenEnv = "DDTE_TE_AGENT_PLATFORM_TOKEN"

// RegistryTokenEnv is the environment variable that holds the agent's dev-mode
// credential for the registry, used only when no client certificate is
// configured. Environment only, like TokenEnv.
const RegistryTokenEnv = "DDTE_TE_AGENT_REGISTRY_TOKEN"

// AgentConfig is ddte-te-agent's configuration. Each key can come from a flag, an
// environment variable (DDTE_TE_AGENT_<KEY>) or the config file, in that order of
// precedence.
type AgentConfig struct {
	// Listen is the endpoint-facing gRPC listen address.
	Listen string `yaml:"listen"`
	// Dev turns on dev mode: static tokens are honored on the Endpoint API
	// (on a connection without TLS only), and the registry may be dialed with a
	// token. The platform connection is dev-style (plaintext and a token) in
	// every mode until the platform has its own mTLS.
	Dev bool `yaml:"dev"`
	// ListenTLS is the Endpoint API's server certificate, key and the CA
	// bundle that verifies client certificates. All three serve mTLS; none
	// serves plaintext, which only dev mode allows.
	ListenTLS mtls.Files `yaml:"-"`
	// TLSCert, TLSKey and TLSClientCA are ListenTLS's files.
	TLSCert     string `yaml:"tls-cert"`
	TLSKey      string `yaml:"tls-key"`
	TLSClientCA string `yaml:"tls-client-ca"`
	// PolicyFile is where the agent keeps the last policy it received, so a
	// restart while the registry is down decides from it.
	PolicyFile string `yaml:"policy-file"`
	// AllowNonLoopback lets dev mode listen beyond loopback. Static tokens
	// cross the network in clear text, so this is for lab use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// Platform is the address of ddte-platform. It is empty by default: with no
	// platform the agent has no platform connection, takes no platform token, and
	// its topology comes from another feed (the Service Layer), staying not ready
	// until one delivers.
	Platform string `yaml:"platform"`
	// PlatformToken is read from TokenEnv, never from a flag or a file.
	PlatformToken string `yaml:"-"`
	// ServicesFile maps service names to prefixes (YAML: services: {name: prefix}).
	ServicesFile string `yaml:"services-file"`
	// Registry is the address of ddte-registry, where the agent watches the
	// intent templates and the color map.
	Registry string `yaml:"registry"`
	// RegistryTLS is the agent's client certificate for the registry and the CA
	// bundle that verifies the registry. All three, or none in dev mode, which
	// then uses RegistryToken.
	RegistryTLS mtls.Files `yaml:"-"`
	// RegistryTLSCA, RegistryTLSCert and RegistryTLSKey are RegistryTLS's files.
	RegistryTLSCA   string `yaml:"registry-tls-ca"`
	RegistryTLSCert string `yaml:"registry-tls-cert"`
	RegistryTLSKey  string `yaml:"registry-tls-key"`
	// RegistryToken is the dev-mode token for the registry, from
	// RegistryTokenEnv, never a flag or a file.
	RegistryToken string `yaml:"-"`
	// TemplatesFile is where the agent keeps the last template set it received,
	// so a restart while the registry is down serves from it.
	TemplatesFile string `yaml:"templates-file"`
	// PlatformAttributes makes the agent read the platform's operator attribute
	// registry, so templates that name an attribute compile. Turn it off to run
	// without the platform's attributes: such templates are then left out and
	// requests for them are refused.
	PlatformAttributes bool `yaml:"platform-attributes"`
	// AttributePoll is how often the platform's attribute registry is read
	// (default 30 s).
	AttributePoll time.Duration `yaml:"attribute-poll"`
	// SLRouters (NAME=ADDR, repeatable) turn on the Service Layer topology
	// feed: one subscription per router, each its own source, and the agent
	// needs no platform for its topology. SLDomains (NAME=ID) override a
	// router's domain ID. SLTLSCA, SLTLSCert and SLTLSKey secure the connection
	// to the routers, SLSkipVerify accepts any router certificate and
	// SLInsecure is plaintext; the last two are for labs. SLResubscribe (default
	// 15 minutes), SLHoldDown (30 seconds) and SLKeepalive (5 minutes) tune the
	// feed. The router login is in the environment (slfeed.UsernameEnv and
	// PasswordEnv, and a per-router override), never here.
	SLRouters     []string      `yaml:"sl-router"`
	SLDomains     []string      `yaml:"sl-domain"`
	SLTLSCA       string        `yaml:"sl-tls-ca"`
	SLTLSCert     string        `yaml:"sl-tls-cert"`
	SLTLSKey      string        `yaml:"sl-tls-key"`
	SLSkipVerify  bool          `yaml:"sl-tls-skip-verify"`
	SLInsecure    bool          `yaml:"sl-insecure"`
	SLResubscribe time.Duration `yaml:"sl-resubscribe"`
	SLHoldDown    time.Duration `yaml:"sl-hold-down"`
	SLKeepalive   time.Duration `yaml:"sl-keepalive"`
	// SLFeed is the feed's configuration, built from the settings above and the
	// environment by ParseConfig; a test may set it directly.
	SLFeed *slfeed.Config `yaml:"-"`
	// TopologyDump is where the agent writes its topology on SIGUSR1, for the
	// live check that compares it with the platform's. Dev mode only; the file
	// is readable by its owner alone.
	TopologyDump string `yaml:"topology-dump"`
	// The rest tune the session layer; see Config.
	LeaseDuration         time.Duration `yaml:"lease-duration"`
	RenewInterval         time.Duration `yaml:"renew-interval"`
	StaleTimeout          time.Duration `yaml:"stale-timeout"`
	QueueSize             int           `yaml:"queue-size"`
	RequestsPerSecond     float64       `yaml:"requests-per-second"`
	Burst                 int           `yaml:"burst"`
	MaxLeasesPerPrincipal int           `yaml:"max-leases-per-principal"`
}

// ParseConfig builds an AgentConfig from arguments, environment and an
// optional file.
func ParseConfig(args []string, getenv func(string) string, readFile func(string) ([]byte, error), usageOut io.Writer) (AgentConfig, error) {
	// There is no platform unless one is named: an agent started with no flags
	// has no platform connection.
	cfg := AgentConfig{Listen: "127.0.0.1:8444", Registry: "127.0.0.1:8445",
		TemplatesFile: "ddte-te-agent-templates.pb", PolicyFile: "ddte-te-agent-policy.pb", PlatformAttributes: true, AttributePoll: 30 * time.Second}
	// Attributes are the platform's, so unless a flag or the environment says
	// otherwise they are on exactly when a platform is named.
	attributesSet := false
	str := func(p *string) func(string) error { return func(v string) error { *p = v; return nil } }
	dur := func(p *time.Duration) func(string) error {
		return func(v string) (err error) { *p, err = time.ParseDuration(v); return err }
	}
	num := func(p *int) func(string) error {
		return func(v string) (err error) { *p, err = strconv.Atoi(v); return err }
	}
	boolean := func(p *bool) func(string) error {
		return func(v string) (err error) { *p, err = strconv.ParseBool(v); return err }
	}
	keys := []config.Key{
		{Name: "listen", Usage: "endpoint-facing gRPC listen address", Set: str(&cfg.Listen)},
		{Name: "dev", Usage: "dev mode: allow plaintext on the Endpoint API and static tokens", Boolean: true, Set: boolean(&cfg.Dev)},
		{Name: "allow-non-loopback", Usage: "let dev mode listen on a non-loopback address", Boolean: true, Set: boolean(&cfg.AllowNonLoopback)},
		{Name: "platform", Usage: "ddte-platform address", Set: str(&cfg.Platform)},
		{Name: "services-file", Usage: "service name to prefix map (YAML)", Set: str(&cfg.ServicesFile)},
		{Name: "registry", Usage: "ddte-registry address: intent templates and colors come from it", Set: str(&cfg.Registry)},
		{Name: "registry-tls-ca", Usage: "CA bundle that verifies the registry's certificate", Set: str(&cfg.RegistryTLSCA)},
		{Name: "registry-tls-cert", Usage: "the agent's client certificate for the registry", Set: str(&cfg.RegistryTLSCert)},
		{Name: "registry-tls-key", Usage: "private key of the agent's client certificate", Set: str(&cfg.RegistryTLSKey)},
		{Name: "tls-cert", Usage: "the Endpoint API's server certificate", Set: str(&cfg.TLSCert)},
		{Name: "tls-key", Usage: "private key of the Endpoint API's server certificate", Set: str(&cfg.TLSKey)},
		{Name: "tls-client-ca", Usage: "CA bundle that verifies endpoints' client certificates", Set: str(&cfg.TLSClientCA)},
		{Name: "policy-file", Usage: "where to keep the last policy received, so a restart with the registry down decides from it", Set: str(&cfg.PolicyFile)},
		{Name: "templates-file", Usage: "where to keep the last template set received, so a restart with the registry down serves from it", Set: str(&cfg.TemplatesFile)},
		{Name: "sl-router", Usage: "a router's Service Layer address as NAME=HOST:PORT; repeat for each router (the topology comes from the routers, with no platform)",
			SetList: func(vs []string) error { cfg.SLRouters = vs; return nil }},
		{Name: "sl-domain", Usage: "NAME=ID: the domain ID for a router's entries, in place of its instance ID; repeatable",
			SetList: func(vs []string) error { cfg.SLDomains = vs; return nil }},
		{Name: "sl-tls-ca", Usage: "CA bundle that verifies the routers' certificates (default: the system roots)", Set: str(&cfg.SLTLSCA)},
		{Name: "sl-tls-cert", Usage: "the agent's client certificate for the routers", Set: str(&cfg.SLTLSCert)},
		{Name: "sl-tls-key", Usage: "private key of the agent's client certificate for the routers", Set: str(&cfg.SLTLSKey)},
		{Name: "sl-tls-skip-verify", Usage: "accept any router certificate (labs only; warned about at startup)", Boolean: true, Set: boolean(&cfg.SLSkipVerify)},
		{Name: "sl-insecure", Usage: "plaintext to the routers (labs only; off loopback it also needs -allow-non-loopback)", Boolean: true, Set: boolean(&cfg.SLInsecure)},
		{Name: "sl-resubscribe", Usage: "how often each router's subscription is reopened to sweep what it no longer holds (default 15m)", Set: dur(&cfg.SLResubscribe)},
		{Name: "sl-hold-down", Usage: "how long a lost router's elements stay (default 30s)", Set: dur(&cfg.SLHoldDown)},
		{Name: "sl-keepalive", Usage: "gRPC keepalive time toward the routers (default 5m; a router may refuse pings sooner than its policy allows)", Set: dur(&cfg.SLKeepalive)},
		{Name: "topology-dump", Usage: "dev mode: write the agent's topology to this file on SIGUSR1, for the live check", Set: str(&cfg.TopologyDump)},
		{Name: "platform-attributes", Usage: "read the platform's operator attributes (default: on when a platform is set); off leaves out templates that name one", Boolean: true,
			Set: func(v string) error { attributesSet = true; return boolean(&cfg.PlatformAttributes)(v) }},
		{Name: "attribute-poll", Usage: "how often to read the platform's attribute registry, for example 30s", Set: dur(&cfg.AttributePoll)},
		{Name: "lease-duration", Usage: "how long a lease lasts without renewal (default 60s)", Set: dur(&cfg.LeaseDuration)},
		{Name: "renew-interval", Usage: "the renewal interval leases advertise (default 20s)", Set: dur(&cfg.RenewInterval)},
		{Name: "stale-timeout", Usage: "how long a dropped session's leases are kept (default 120s)", Set: dur(&cfg.StaleTimeout)},
		{Name: "queue-size", Usage: "responses queued per session (default 64)", Set: num(&cfg.QueueSize)},
		{Name: "requests-per-second", Usage: "per-session request rate limit (default 50)", Set: func(v string) (err error) { cfg.RequestsPerSecond, err = strconv.ParseFloat(v, 64); return err }},
		{Name: "burst", Usage: "per-session request burst (default 100)", Set: num(&cfg.Burst)},
		{Name: "max-leases-per-principal", Usage: "paths one principal may hold (default 10000)", Set: num(&cfg.MaxLeasesPerPrincipal)},
	}
	err := config.Load("ddte-te-agent", "DDTE_TE_AGENT_", keys, args, getenv, readFile, func(d *yaml.Decoder) error {
		d.KnownFields(true)
		return d.Decode(&cfg)
	}, usageOut)
	if err != nil {
		return cfg, err
	}
	if !attributesSet && cfg.Platform == "" {
		cfg.PlatformAttributes = false
	}
	if len(cfg.SLRouters) > 0 {
		sc, err := cfg.slSettings().Config(getenv, nil)
		if err != nil {
			return cfg, err
		}
		cfg.SLFeed = &sc
	}
	cfg.PlatformToken = getenv(TokenEnv)
	cfg.RegistryToken = getenv(RegistryTokenEnv)
	return cfg, cfg.Validate()
}

// slSettings is the Service Layer feed's part of the configuration.
func (c AgentConfig) slSettings() slfeed.Settings {
	return slfeed.Settings{
		Routers: c.SLRouters, Domains: c.SLDomains, TLSCA: c.SLTLSCA, TLSCert: c.SLTLSCert, TLSKey: c.SLTLSKey,
		SkipVerify: c.SLSkipVerify, Insecure: c.SLInsecure, AllowNonLoopback: c.AllowNonLoopback,
		Resubscribe: c.SLResubscribe, HoldDown: c.SLHoldDown, Keepalive: c.SLKeepalive,
	}
}

// Validate rejects settings that cannot work or that would expose static
// tokens by accident.
func (c AgentConfig) Validate() error {
	if c.TopologyDump != "" && !c.Dev {
		return errors.New("topology-dump is for dev mode only: it writes the whole topology to a file")
	}
	if c.Platform == "" {
		if c.PlatformAttributes {
			return errors.New("platform-attributes needs a platform: set platform, or turn platform-attributes off to run without the platform")
		}
	} else if c.PlatformToken == "" {
		return fmt.Errorf("the platform connection runs in dev mode until the platform has mTLS: set the platform token in the environment variable %s", TokenEnv)
	}
	if c.Registry == "" {
		return errors.New("registry is required: templates and colors come from ddte-registry")
	}
	if tls := c.registryFiles(); tls.Set() && !tls.Complete() {
		return errors.New("registry-tls-ca, registry-tls-cert and registry-tls-key go together")
	} else if !tls.Set() {
		if !c.Dev {
			return errors.New("outside dev mode the registry connection needs mTLS: set registry-tls-ca, registry-tls-cert and registry-tls-key")
		}
		if c.RegistryToken == "" {
			return fmt.Errorf("with no registry client certificate (registry-tls-*) the agent needs the dev-mode registry token in %s", RegistryTokenEnv)
		}
	}
	tls := c.listenFiles()
	if tls.Set() && !tls.Complete() {
		return errors.New("tls-cert, tls-key and tls-client-ca go together")
	}
	if !tls.Set() && !c.Dev {
		return errors.New("outside dev mode the Endpoint API needs mTLS: set tls-cert, tls-key and tls-client-ca")
	}
	if c.PolicyFile == "" {
		return errors.New("policy-file is required: the agent keeps the policy it decides from there")
	}
	if c.AttributePoll <= 0 {
		return errors.New("attribute-poll must be positive")
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if !tls.Set() && !c.AllowNonLoopback && !config.IsLoopback(host) {
		return fmt.Errorf("listen %q is not loopback; plaintext binds to loopback unless -allow-non-loopback is set", c.Listen)
	}
	return nil
}

// listenFiles is the Endpoint API's server certificate settings, from either
// the struct field or the file keys.
func (c AgentConfig) listenFiles() mtls.Files {
	if c.ListenTLS.Set() {
		return c.ListenTLS
	}
	return mtls.Files{CA: c.TLSClientCA, Cert: c.TLSCert, Key: c.TLSKey}
}

// registryFiles is the registry client certificate settings, from either the
// struct field or the file keys.
func (c AgentConfig) registryFiles() mtls.Files {
	if c.RegistryTLS.Set() {
		return c.RegistryTLS
	}
	return mtls.Files{CA: c.RegistryTLSCA, Cert: c.RegistryTLSCert, Key: c.RegistryTLSKey}
}

// LoadServices reads the service map. A file that holds anything but valid
// prefixes is refused whole.
func LoadServices(path string, readFile func(string) ([]byte, error)) (map[string]netip.Prefix, error) {
	if path == "" {
		return nil, nil
	}
	b, err := readFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Services map[string]string `yaml:"services"`
	}
	d := yaml.NewDecoder(bytesReader(b))
	d.KnownFields(true)
	if err := d.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("services file: %w", err)
	}
	out := make(map[string]netip.Prefix, len(f.Services))
	for name, p := range f.Services {
		pfx, err := netip.ParsePrefix(p)
		if err != nil {
			return nil, fmt.Errorf("services file: service %q: %w", name, err)
		}
		if !validName(name, maxNameLen) || name == "" {
			return nil, fmt.Errorf("services file: service name %q is not valid", name)
		}
		out[name] = pfx.Masked()
	}
	return out, nil
}

// dialRegistry connects to the registry: mTLS with the agent's client
// certificate, whose identity the registry maps to a principal with the agent
// role, or in dev mode the static token.
func dialRegistry(cfg AgentConfig) (*grpc.ClientConn, error) {
	if f := cfg.registryFiles(); f.Set() {
		tc, err := mtls.Client(f)
		if err != nil {
			return nil, err
		}
		return grpc.NewClient(cfg.Registry, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
	}
	return grpc.NewClient(cfg.Registry, grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(devauth.Token(cfg.RegistryToken)))
}

// Run serves the agent on listen until ctx ends. It takes a listener so tests
// can use an ephemeral port, and the platform address and file reader so they
// can point it at a test platform.
func Run(ctx context.Context, lis net.Listener, cfg AgentConfig, readFile func(string) ([]byte, error), log *slog.Logger) error {
	return RunFeeds(ctx, lis, cfg, readFile, log)
}

// RunFeeds is Run with topology feeds besides the platform's. They come first
// in the builder's order, so the first of them is the active feed, and the
// platform's, if configured, follows as the fallback.
func RunFeeds(ctx context.Context, lis net.Listener, cfg AgentConfig, readFile func(string) ([]byte, error), log *slog.Logger, feeds ...feed.Feed) error {
	services, err := LoadServices(cfg.ServicesFile, readFile)
	if err != nil {
		_ = lis.Close()
		return err
	}
	// The platform is optional: with no address, and no attributes read from it,
	// the agent starts with no topology feed from it.
	var conn *grpc.ClientConn
	if cfg.Platform != "" {
		conn, err = grpc.NewClient(cfg.Platform,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithPerRPCCredentials(devauth.Token(cfg.PlatformToken)))
		if err != nil {
			_ = lis.Close()
			return fmt.Errorf("platform: %w", err)
		}
		defer func() { _ = conn.Close() }()
	}
	rconn, err := dialRegistry(cfg)
	if err != nil {
		_ = lis.Close()
		return fmt.Errorf("registry: %w", err)
	}
	defer func() { _ = rconn.Close() }()

	psync := &PolicySync{
		Client: registrypb.NewPolicyServiceClient(rconn), Path: cfg.PolicyFile, Dev: cfg.Dev, Log: log,
	}
	g := graph.New()
	epoch := NewEpoch()
	svc, err := New(Options{
		Graph: g, Services: services, Policy: psync, Log: log, Epoch: epoch,
		Config: Config{
			LeaseDuration: cfg.LeaseDuration, RenewInterval: cfg.RenewInterval, StaleTimeout: cfg.StaleTimeout,
			QueueSize: cfg.QueueSize, RequestsPerSecond: cfg.RequestsPerSecond, Burst: cfg.Burst,
			MaxLeasesPerPrincipal: cfg.MaxLeasesPerPrincipal, DevMode: cfg.Dev, PlatformAttributes: cfg.PlatformAttributes,
		},
	})
	if err != nil {
		_ = lis.Close()
		return err
	}
	builder := &TopologyBuilder{Graph: g, Epoch: epoch, OnReload: svc.Reloaded, OnChange: svc.Changed, Log: log}
	if cfg.SLFeed != nil {
		sc := *cfg.SLFeed
		sc.Log = log
		sf, err := slfeed.New(sc)
		if err != nil {
			_ = lis.Close()
			return fmt.Errorf("service layer feed: %w", err)
		}
		builder.Feeds = append(builder.Feeds, sf)
	}
	builder.Feeds = append(builder.Feeds, feeds...)
	if conn != nil {
		builder.Feeds = append(builder.Feeds, &Feed{Client: topologypb.NewTopologyServiceClient(conn), Log: log})
	}
	tsync := &TemplateSync{
		Client: registrypb.NewIntentTemplateServiceClient(rconn), Path: cfg.TemplatesFile,
		Apply: svc.SetTemplates, Log: log,
	}
	// The platform's attributes are optional: without them the agent runs, and
	// is ready, with the templates that name none of them.
	var attrs *AttributeSync
	if cfg.PlatformAttributes {
		attrs = &AttributeSync{
			Client: operatorpb.NewAttributeServiceClient(conn), Interval: cfg.AttributePoll,
			Apply: svc.SetAttributes, Log: log,
		}
	}
	auth := NewAuthenticator(psync, cfg.Dev, log)
	opts := []grpc.ServerOption{grpc.ChainUnaryInterceptor(auth.Unary), grpc.ChainStreamInterceptor(auth.Stream)}
	if f := cfg.listenFiles(); f.Set() {
		tc, err := mtls.Server(f)
		if err != nil {
			_ = lis.Close()
			return fmt.Errorf("endpoint listener: %w", err)
		}
		opts = append(opts, grpc.Creds(credentials.NewTLS(tc)))
	}
	srv := grpc.NewServer(opts...)
	endpointpb.RegisterEndpointServiceServer(srv, svc)

	warnDevConnections(log, cfg, lis.Addr().String())
	if cfg.SLSkipVerify {
		log.Warn("the Service Layer connections do not verify the routers' certificates (sl-tls-skip-verify); never use this outside a lab")
	}
	if cfg.SLInsecure {
		log.Warn("the Service Layer connections are plaintext (sl-insecure); never use this outside a lab")
	}
	svc.SetWaiting(func() string { return waitingFor(builder, tsync, psync, attrs) })
	svc.SetFrozen(builder.Frozen)
	runners := []func(context.Context) error{
		builder.Run, tsync.Run, psync.Run, svc.Run,
		func(ctx context.Context) error { return runner.ServeGRPC(ctx, srv, lis) },
		func(ctx context.Context) error { return markReady(ctx, svc, builder, tsync, psync, attrs, log) },
	}
	if attrs != nil {
		runners = append(runners, attrs.Run)
	}
	if cfg.Dev && cfg.TopologyDump != "" {
		runners = append(runners, func(ctx context.Context) error { return dumpOnSignal(ctx, builder, cfg.TopologyDump, log) })
	}
	err = runner.RunAll(ctx, runners)
	if err != nil {
		return err
	}
	return ctx.Err()
}

// warnDevConnections says, once at startup, which connections run in dev mode.
// The platform connection always does until the platform has mTLS.
func warnDevConnections(log *slog.Logger, cfg AgentConfig, listen string) {
	if cfg.Platform != "" {
		log.Warn("DEV MODE connection: the platform connection is plaintext with a static token; never use this outside a lab",
			"platform", cfg.Platform)
	}
	if !cfg.listenFiles().Set() {
		log.Warn("DEV MODE connection: the Endpoint API is plaintext and accepts static tokens; never use this outside a lab",
			"listen", listen)
	}
	if !cfg.registryFiles().Set() {
		log.Warn("DEV MODE connection: the registry connection is plaintext with a static token; never use this outside a lab",
			"registry", cfg.Registry)
	}
}

// waitingFor names what the agent has not loaded yet.
func waitingFor(builder *TopologyBuilder, tsync *TemplateSync, psync *PolicySync, attrs *AttributeSync) string {
	var w []string
	if t := builder.Waiting(); t != "" {
		w = append(w, t)
	}
	for _, c := range []struct {
		name string
		ch   <-chan struct{}
	}{{"intent templates", tsync.Ready()}, {"policy", psync.Ready()}} {
		select {
		case <-c.ch:
		default:
			w = append(w, c.name)
		}
	}
	if attrs != nil {
		select {
		case <-attrs.Ready():
		default:
			w = append(w, "platform attributes")
		}
	}
	if len(w) == 0 {
		return ""
	}
	return "waiting for " + strings.Join(w, ", ")
}

// markReady lets the agent serve once it holds a topology, a template set and a
// policy (from the registry or its disk copy), and the platform's attributes if
// it reads them. With no policy it never becomes ready: every decision would
// fail closed anyway, and "starting" says why.
func markReady(ctx context.Context, svc *Service, builder *TopologyBuilder, tsync *TemplateSync, psync *PolicySync, attrs *AttributeSync, log *slog.Logger) error {
	waits := []<-chan struct{}{builder.Ready(), tsync.Ready(), psync.Ready()}
	if attrs != nil {
		waits = append(waits, attrs.Ready())
	}
	for _, c := range waits {
		select {
		case <-c:
		case <-ctx.Done():
			return nil
		}
	}
	svc.MarkReady()
	log.Info("ready: topology, templates and policy loaded", "feed", builder.Active(), "policy", psync.Status().Detail())
	<-ctx.Done()
	return nil
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }
