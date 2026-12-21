// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command ddte-te-agent is the TE agent: it serves the Endpoint API,
// computing paths over the topology and policy it reads from ddte-platform.
// v0.1 runs in dev mode only.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/segmentrouting/ddte/internal/teagent"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := teagent.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err == nil {
		var lis net.Listener
		var lc net.ListenConfig
		if lis, err = lc.Listen(ctx, "tcp", cfg.Listen); err == nil {
			err = teagent.Run(ctx, lis, cfg, os.ReadFile, log)
		}
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("ddte-te-agent failed", "error", err)
		os.Exit(1)
	}
}
