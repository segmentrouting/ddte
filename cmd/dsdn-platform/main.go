// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command dsdn-platform is the DSDN platform: identity and policy and the
// operator API today, and the topology service (WP3) later. v0.1 runs in dev
// mode only.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/segmentrouting/dsdn/internal/platform"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := platform.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err == nil {
		err = platform.Run(ctx, cfg, log)
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("dsdn-platform failed", "error", err)
		os.Exit(1)
	}
}
