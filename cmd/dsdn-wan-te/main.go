// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command dsdn-wan-te is the WAN TE agent: it serves the Endpoint API,
// computing paths over the topology and policy it reads from dsdn-platform.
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

	"github.com/segmentrouting/dsdn/internal/wante"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := wante.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err == nil {
		var lis net.Listener
		var lc net.ListenConfig
		if lis, err = lc.Listen(ctx, "tcp", cfg.Listen); err == nil {
			err = wante.Run(ctx, lis, cfg, os.ReadFile, log)
		}
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("dsdn-wan-te failed", "error", err)
		os.Exit(1)
	}
}
