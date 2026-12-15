// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command dsdn-agent-linux is the Linux endpoint agent: it asks a WAN TE agent
// for the paths in its route file and programs each as a seg6 route. It needs
// CAP_NET_ADMIN. v0.1 runs in dev mode only.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/segmentrouting/dsdn/internal/agentlinux"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := run(ctx, log)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("dsdn-agent-linux failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := agentlinux.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err != nil {
		return err
	}
	routes, err := agentlinux.LoadRoutes(cfg.RoutesFile, os.ReadFile, cfg.DefaultInterface, cfg.DefaultTable)
	if err != nil {
		return err
	}
	kernel, err := agentlinux.NewKernel(cfg.RouteProtocol)
	if err != nil {
		return err
	}
	a, err := agentlinux.New(agentlinux.Options{Config: cfg, Routes: routes, Kernel: kernel, Log: log})
	if err != nil {
		return err
	}
	log.Warn("DEV MODE: plaintext gRPC and a static token; never use this outside a lab",
		"agents", cfg.Agents, "routes", len(routes))
	return a.Run(ctx)
}
