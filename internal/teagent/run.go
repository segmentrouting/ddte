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
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"gopkg.in/yaml.v3"

	endpointpb "github.com/segmentrouting/ddte/api/gen/go/ddte/endpoint/v1alpha1"
	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/runner"
	"github.com/segmentrouting/ddte/pkg/graph"
)

// TokenEnv is the environment variable that holds the agent's credential for
// the platform. It is read from the environment only: a flag shows in process
// lists and a file is easy to commit.
const TokenEnv = "DDTE_TE_AGENT_PLATFORM_TOKEN"

// AgentConfig is ddte-te-agent's configuration. Each key can come from a flag, an
// environment variable (DDTE_TE_AGENT_<KEY>) or the config file, in that order of
// precedence.
type AgentConfig struct {
	// Listen is the endpoint-facing gRPC listen address.
	Listen string `yaml:"listen"`
	// Dev turns on dev mode: plaintext gRPC and a static operator-role token
	// toward the platform. It is the only mode implemented in v0.1.
	Dev bool `yaml:"dev"`
	// AllowNonLoopback lets dev mode listen beyond loopback. Static tokens
	// cross the network in clear text, so this is for lab use only.
	AllowNonLoopback bool `yaml:"allow-non-loopback"`
	// Platform is the address of ddte-platform.
	Platform string `yaml:"platform"`
	// PlatformToken is read from TokenEnv, never from a flag or a file.
	PlatformToken string `yaml:"-"`
	// ServicesFile maps service names to prefixes (YAML: services: {name: prefix}).
	ServicesFile string `yaml:"services-file"`
	// RegistryPoll is how often the registry and intent templates are read (default 30 s).
	RegistryPoll time.Duration `yaml:"registry-poll"`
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
	cfg := AgentConfig{Listen: "127.0.0.1:8444", Platform: "127.0.0.1:8443", RegistryPoll: 30 * time.Second}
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
		{Name: "dev", Usage: "dev mode: plaintext gRPC and a static token toward the platform", Boolean: true, Set: boolean(&cfg.Dev)},
		{Name: "allow-non-loopback", Usage: "let dev mode listen on a non-loopback address", Boolean: true, Set: boolean(&cfg.AllowNonLoopback)},
		{Name: "platform", Usage: "ddte-platform address", Set: str(&cfg.Platform)},
		{Name: "services-file", Usage: "service name to prefix map (YAML)", Set: str(&cfg.ServicesFile)},
		{Name: "registry-poll", Usage: "how often to read the attribute registry and intent templates, for example 30s", Set: dur(&cfg.RegistryPoll)},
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
	cfg.PlatformToken = getenv(TokenEnv)
	return cfg, cfg.Validate()
}

// Validate rejects settings that cannot work or that would expose static
// tokens by accident.
func (c AgentConfig) Validate() error {
	if !c.Dev {
		return errors.New("only dev mode is implemented in v0.1: pass -dev")
	}
	if c.PlatformToken == "" {
		return fmt.Errorf("dev mode needs the platform token in the environment variable %s", TokenEnv)
	}
	if c.Platform == "" {
		return errors.New("platform is required")
	}
	if c.RegistryPoll <= 0 {
		return errors.New("registry-poll must be positive")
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

// Run serves the agent on listen until ctx ends. It takes a listener so tests
// can use an ephemeral port, and the platform address and file reader so they
// can point it at a test platform.
func Run(ctx context.Context, lis net.Listener, cfg AgentConfig, readFile func(string) ([]byte, error), log *slog.Logger) error {
	services, err := LoadServices(cfg.ServicesFile, readFile)
	if err != nil {
		_ = lis.Close()
		return err
	}
	conn, err := grpc.NewClient(cfg.Platform,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(devauth.Token(cfg.PlatformToken)))
	if err != nil {
		_ = lis.Close()
		return fmt.Errorf("platform: %w", err)
	}
	defer func() { _ = conn.Close() }()

	idc := identitypb.NewIdentityServiceClient(conn)
	g := graph.New()
	svc, err := New(Options{
		Graph: g, Services: services, Identity: idc, Log: log,
		Config: Config{
			LeaseDuration: cfg.LeaseDuration, RenewInterval: cfg.RenewInterval, StaleTimeout: cfg.StaleTimeout,
			QueueSize: cfg.QueueSize, RequestsPerSecond: cfg.RequestsPerSecond, Burst: cfg.Burst,
			MaxLeasesPerPrincipal: cfg.MaxLeasesPerPrincipal, DevMode: cfg.Dev,
		},
	})
	if err != nil {
		_ = lis.Close()
		return err
	}
	feed := &Feed{
		Client: topologypb.NewTopologyServiceClient(conn), Graph: g, Log: log,
		OnReload: svc.Reloaded, OnChange: svc.Changed,
	}
	reg := &RegistrySync{
		Attributes: operatorpb.NewAttributeServiceClient(conn), IntentTemplates: registrypb.NewIntentTemplateServiceClient(conn),
		Interval: cfg.RegistryPoll, Apply: svc.SetRegistry, Log: log,
	}
	auth := NewAuthenticator(idc, log)
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(auth.Unary), grpc.ChainStreamInterceptor(auth.Stream))
	endpointpb.RegisterEndpointServiceServer(srv, svc)

	log.Warn("DEV MODE: plaintext gRPC and static tokens; never use this outside a lab",
		"listen", lis.Addr().String(), "platform", cfg.Platform, "services", len(services))
	err = runner.RunAll(ctx, []func(context.Context) error{
		feed.Run, reg.Run, svc.Run,
		func(ctx context.Context) error { return runner.ServeGRPC(ctx, srv, lis) },
		func(ctx context.Context) error { return markReady(ctx, svc, feed, reg, log) },
	})
	if err != nil {
		return err
	}
	return ctx.Err()
}

// markReady lets the agent serve once it holds a topology and a registry.
func markReady(ctx context.Context, svc *Service, feed *Feed, reg *RegistrySync, log *slog.Logger) error {
	for _, c := range []<-chan struct{}{feed.Ready(), reg.Ready()} {
		select {
		case <-c:
		case <-ctx.Done():
			return nil
		}
	}
	svc.MarkReady()
	log.Info("ready: topology and registry loaded")
	<-ctx.Done()
	return nil
}

func bytesReader(b []byte) io.Reader { return bytes.NewReader(b) }
