// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command ddte-replay is the replay collector. It publishes a recorded GoBMP
// dataset to NATS JetStream on the subjects GoBMP uses, so the topology
// service handles a replay exactly as it handles a live feed.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/segmentrouting/ddte/internal/replay"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := run(ctx, log)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("replay failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := replay.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err != nil {
		return err
	}
	opts := replay.Options{Dir: cfg.Dataset, Rate: cfg.Rate, Loops: cfg.Loops, Restamp: cfg.Restamp}
	if cfg.Scenario != "" {
		if opts.Scenario, err = replay.LoadScenario(cfg.Scenario); err != nil {
			return err
		}
	}
	tlsCfg, err := cfg.TLSConfig()
	if err != nil {
		return err
	}
	if tlsCfg == nil {
		log.Warn("NATS connection is plaintext; this is for loopback development only")
	}
	pub, err := replay.DialNATS(ctx, replay.NATSOptions{URL: cfg.NATSURL, TLS: tlsCfg, Timeout: 10 * time.Second})
	if err != nil {
		return err
	}
	defer func() {
		if err := pub.Close(); err != nil {
			log.Warn("closing NATS", "error", err)
		}
	}()
	log.Info("replaying", "dataset", cfg.Dataset, "rate", cfg.Rate, "loops", cfg.Loops, "restamp", cfg.Restamp)
	if err := replay.New(pub, replay.SystemClock{}, opts).Run(ctx); err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	log.Info("replay finished")
	return nil
}
