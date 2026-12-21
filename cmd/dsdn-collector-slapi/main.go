// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Command dsdn-collector-slapi subscribes to IOS XR routers' Service Layer
// BGP-LS topology stream and publishes the messages to NATS JetStream, or
// records them to a capture file, or both. It normalizes nothing.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/segmentrouting/dsdn/internal/slapi"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := run(ctx, log)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp), errors.Is(err, context.Canceled):
	default:
		log.Error("collector failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	cfg, err := slapi.ParseConfig(os.Args[1:], os.Getenv, os.ReadFile, os.Stderr)
	if err != nil {
		return err
	}
	routers, err := cfg.RouterList()
	if err != nil {
		return err
	}
	slTLS, err := cfg.SLTLSConfig()
	if err != nil {
		return err
	}
	if slTLS == nil {
		log.Warn("connections to the routers are plaintext; this is for labs only")
	}
	if cfg.SLSkipVerify {
		log.Warn("router certificates are not verified (-sl-tls-skip-verify); this is for labs only")
	}

	var sinks []slapi.Sink
	if cfg.NATSURL != "" {
		tlsCfg, err := cfg.NATS().TLSConfig()
		if err != nil {
			return err
		}
		if tlsCfg == nil {
			log.Warn("NATS connection is plaintext; this is for loopback development only")
		}
		pub, err := slapi.DialNATS(ctx, cfg.NATSURL, tlsCfg, 10*time.Second)
		if err != nil {
			return err
		}
		defer func() {
			if err := pub.Close(); err != nil {
				log.Warn("closing NATS", "error", err)
			}
		}()
		sinks = append(sinks, slapi.NATSSink{Pub: pub, MaxBytes: cfg.MaxMessageBytes})
	}
	if cfg.Capture != "" {
		f, err := os.OpenFile(cfg.Capture, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fmt.Errorf("opening capture: %w", err)
		}
		defer func() {
			if err := f.Close(); err != nil {
				log.Warn("closing capture", "error", err)
			}
		}()
		sinks = append(sinks, slapi.NewCaptureSink(f))
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, len(routers))
	for _, r := range routers {
		c := &slapi.Collector{
			Router: r.Name,
			Sub:    slapi.GRPCSubscriber{Addr: r.Addr, TLS: slTLS, Username: cfg.SLUsername, Password: cfg.SLPassword},
			Sinks:  sinks,
			Log:    log,
			Now:    time.Now,
			Wait:   wait,
		}
		log.Info("subscribing", "router", r.Name, "addr", r.Addr)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := c.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
				errs <- fmt.Errorf("router %s: %w", c.Router, err)
				cancel() // a fatal error in one collector stops the rest
			}
		}()
	}
	wg.Wait()
	close(errs)
	return errors.Join(drain(errs)...)
}

func drain(ch <-chan error) []error {
	var out []error
	for e := range ch {
		out = append(out, e)
	}
	return out
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
