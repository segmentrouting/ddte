// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package platform

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"time"

	"google.golang.org/grpc"

	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	topologypb "github.com/segmentrouting/ddte/api/gen/go/ddte/topology/v1alpha1"
	"github.com/segmentrouting/ddte/internal/identity"
	"github.com/segmentrouting/ddte/internal/operator"
	"github.com/segmentrouting/ddte/internal/runner"
)

// Run listens on cfg.Listen and serves until ctx is cancelled.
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

// Serve serves the platform services on lis until ctx is cancelled. It takes a
// listener so tests can use an ephemeral port.
func Serve(ctx context.Context, lis net.Listener, cfg Config, log *slog.Logger) error {
	policy, err := identity.LoadPolicyFile(cfg.PolicyFile)
	if err != nil {
		_ = lis.Close()
		return err
	}
	var (
		topo *topologyParts
		sink operator.ValueSink
	)
	if cfg.PostgresDSN != "" {
		if topo, err = buildTopology(ctx, cfg, log); err != nil {
			_ = lis.Close()
			return err
		}
		defer topo.close()
		sink = valueSink{topo.svc}
	}
	opsvc, err := operator.NewService(operator.NewStore(), log, time.Now, sink)
	if err != nil {
		_ = lis.Close()
		return err
	}
	ic := identity.NewInterceptor(policy, identity.InterceptorOptions{
		Public: []string{"/ddte.identity.v1alpha1.IdentityService/"},
		// The topology API is internal: an endpoint must never see the graph.
		// In dev mode only an operator-role token may read it.
		OperatorOnly: []string{"/ddte.operator.v1alpha1.", "/ddte.registry.v1alpha1.", "/ddte.topology.v1alpha1."},
	}, log)
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(ic.Unary), grpc.ChainStreamInterceptor(ic.Stream))
	identitypb.RegisterIdentityServiceServer(srv, identity.NewService(policy, log))
	operatorpb.RegisterAttributeServiceServer(srv, opsvc)
	registrypb.RegisterIntentTemplateServiceServer(srv, opsvc)
	runners := []func(context.Context) error{func(ctx context.Context) error { return runner.ServeGRPC(ctx, srv, lis) }}
	if topo != nil {
		topologypb.RegisterTopologyServiceServer(srv, topo.svc)
		runners = append(runners, topo.runners...)
	}

	log.Warn("DEV MODE: static-token identity, plaintext gRPC; never use this outside a lab",
		"listen", lis.Addr().String(), "policy_version", policy.Version(), "topology", topo != nil)

	if err := runner.RunAll(ctx, runners); err != nil {
		return err
	}
	return ctx.Err()
}
