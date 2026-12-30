// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command ddte-registry is DDTE's one central service: the bandwidth registry,
// the group registry, intent templates and the color map, and the basic
// policy. It runs with no platform and no NATS, on its own Postgres database.
// The design is docs/design/registry.md; docs/handoffs/ddte-registry.md says
// what was built.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/segmentrouting/ddte/internal/registry"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := registry.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err == nil {
		err = registry.Run(ctx, cfg, log)
	}
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("ddte-registry failed", "error", err)
		os.Exit(1)
	}
}
