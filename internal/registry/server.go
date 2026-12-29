// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package registry

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/mtls"
	"github.com/segmentrouting/ddte/internal/registry/bandwidth"
	"github.com/segmentrouting/ddte/internal/registry/group"
	"github.com/segmentrouting/ddte/internal/registry/policy"
	"github.com/segmentrouting/ddte/internal/registry/store"
	"github.com/segmentrouting/ddte/internal/registry/templates"
	"github.com/segmentrouting/ddte/internal/runner"
)

// Run opens the registry's database, listens on cfg.Listen and serves until
// ctx is cancelled.
func Run(ctx context.Context, cfg Config, log *slog.Logger) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	var lc net.ListenConfig
	lis, err := lc.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	return Serve(ctx, lis, cfg, log)
}

// Serve serves the registry on lis until ctx is cancelled. It takes a listener
// so tests can use an ephemeral port. It closes lis.
func Serve(ctx context.Context, lis net.Listener, cfg Config, log *slog.Logger) error {
	st, err := store.Open(ctx, store.Options{DSN: cfg.PostgresDSN, Schema: cfg.PostgresSchema})
	if err != nil {
		_ = lis.Close()
		return fmt.Errorf("open the registry database: %w", err)
	}
	defer st.Close()

	pol, err := policy.Load(cfg.PolicyFile, policy.Options{Dev: cfg.Dev, Poll: cfg.PolicyPoll}, log)
	if err != nil {
		_ = lis.Close()
		return err
	}
	auth := &authenticator{policy: pol, dev: cfg.Dev, log: log}
	serverOpts := []grpc.ServerOption{grpc.ChainUnaryInterceptor(auth.unary), grpc.ChainStreamInterceptor(auth.stream)}
	tlsFiles := mtls.Files{Cert: cfg.TLSCert, Key: cfg.TLSKey, CA: cfg.TLSClientCA}
	if tlsFiles.Complete() {
		tc, err := mtls.Server(tlsFiles)
		if err != nil {
			_ = lis.Close()
			return fmt.Errorf("tls: %w", err)
		}
		serverOpts = append(serverOpts, grpc.Creds(credentials.NewTLS(tc)))
	}
	srv := grpc.NewServer(serverOpts...)
	registrypb.RegisterPolicyServiceServer(srv, pol)
	healthpb.RegisterHealthServer(srv, health{st})
	tplOpts := templates.Options{}
	if cfg.Platform != "" {
		// Optional: the connection is lazy, so a platform that is down never
		// stops the registry from starting or serving.
		conn, err := grpc.NewClient(cfg.Platform,
			grpc.WithTransportCredentials(insecure.NewCredentials()),
			grpc.WithPerRPCCredentials(devauth.Token(cfg.PlatformToken)))
		if err != nil {
			_ = lis.Close()
			return fmt.Errorf("platform: %w", err)
		}
		defer func() { _ = conn.Close() }()
		tplOpts.Attributes = templates.PlatformAttributes{Client: operatorpb.NewAttributeServiceClient(conn)}
	}
	tpl := templates.New(st, log, tplOpts)
	registrypb.RegisterIntentTemplateServiceServer(srv, tpl)
	gr := group.NewWith(st, log, cfg.groupOptions())
	registrypb.RegisterGroupServiceServer(srv, gr)
	registrypb.RegisterRegistryViewServiceServer(srv, group.NewView(st, cfg.groupOptions()))
	bwOpts := cfg.bandwidthOptions()
	// One timer drives the registry's housekeeping: the group designations
	// that expired long ago are deleted on the bandwidth sweep.
	bwOpts.AlsoSweep = append(bwOpts.AlsoSweep, gr.Sweep)
	bw := bandwidth.NewWith(st, log, bwOpts)
	registrypb.RegisterBandwidthServiceServer(srv, bw)
	if err := checkRoles(srv); err != nil {
		_ = lis.Close()
		return err
	}
	switch {
	case cfg.Dev && !tlsFiles.Complete():
		log.Warn("DEV MODE: plaintext gRPC and static-token identities; never use this outside a lab", "listen", lis.Addr().String())
	case cfg.Dev:
		log.Warn("DEV MODE with TLS: client certificates are required, so static tokens are not used", "listen", lis.Addr().String())
	default:
		log.Info("serving mTLS", "listen", lis.Addr().String())
	}
	if err := runner.RunAll(ctx, []func(context.Context) error{
		func(ctx context.Context) error { return runner.ServeGRPC(ctx, srv, lis) },
		// The streams and the sweep. When ctx ends, Run ends every stream, so
		// the graceful stop above does not wait on them.
		bw.Run,
		tpl.Run,
		pol.Run,
		func(ctx context.Context) error { return reloadOnSIGHUP(ctx, pol) },
	}); err != nil {
		return err
	}
	return ctx.Err()
}

// health answers the standard gRPC health check: SERVING only while the
// database answers, so an orchestrator does not send traffic to a registry
// that cannot reserve anything.
type health struct{ st *store.Store }

// Check implements grpc.health.v1.Health.
func (h health) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	if err := h.st.Ping(ctx); err != nil {
		return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_NOT_SERVING}, nil
	}
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

// List implements grpc.health.v1.Health.
func (health) List(context.Context, *healthpb.HealthListRequest) (*healthpb.HealthListResponse, error) {
	return nil, status.Error(codes.Unimplemented, "list is not implemented")
}

// Watch implements grpc.health.v1.Health; callers poll Check instead.
func (health) Watch(*healthpb.HealthCheckRequest, healthpb.Health_WatchServer) error {
	return status.Error(codes.Unimplemented, "watch is not implemented")
}

// reloadOnSIGHUP reloads the policy file when the process gets SIGHUP, so an
// operator need not wait for the next poll.
func reloadOnSIGHUP(ctx context.Context, pol *policy.Service) error {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)
	for {
		select {
		case <-ch:
			pol.Trigger()
		case <-ctx.Done():
			return nil
		}
	}
}
