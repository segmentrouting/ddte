// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command slfake stands in for IOS XR routers' Service Layer where none is
// available: the Compose and Helm smoke tests of the TE agent's Service Layer
// feed, and a lab that wants to see the feed work without a network. For each
// -router it listens on an address and answers every subscription with the
// router's first dump from a capture made by ddte-collector-slapi (the
// success status, the Start marker, the data, the End marker), then keeps the
// stream open, as a router does.
//
//	slfake -capture lab/datasets/ddte-7-node-xrd/slapi/capture.jsonl \
//	    -router r05=0.0.0.0:57777 -router r06=0.0.0.0:57778
//
// Plaintext, with no login: it is for tests and labs, and binds to loopback
// unless -allow-non-loopback is given.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"google.golang.org/grpc"

	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/slapi"
	"github.com/segmentrouting/ddte/internal/slapi/slapitest"
)

type routers []string

func (r *routers) String() string     { return strings.Join(*r, ",") }
func (r *routers) Set(v string) error { *r = append(*r, v); return nil }

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "slfake:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("slfake", flag.ContinueOnError)
	capture := fs.String("capture", "", "a capture file (JSON lines) from ddte-collector-slapi")
	allow := fs.Bool("allow-non-loopback", false, "listen on a non-loopback address")
	var rs routers
	fs.Var(&rs, "router", "NAME=ADDR: serve the capture's first dump of router NAME on ADDR (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *capture == "" || len(rs) == 0 {
		return errors.New("-capture and at least one -router are required")
	}
	f, err := os.Open(*capture)
	if err != nil {
		return err
	}
	recs, err := slapi.ReadCapture(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("%s: %w", *capture, err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, len(rs))
	for _, item := range rs {
		name, addr, ok := strings.Cut(item, "=")
		host, _, herr := net.SplitHostPort(addr)
		if !ok || herr != nil {
			return fmt.Errorf("-router %q: want NAME=HOST:PORT", item)
		}
		if !config.IsLoopback(host) && !*allow {
			return fmt.Errorf("-router %s: %s is not loopback; pass -allow-non-loopback", name, addr)
		}
		lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		srv := serve(ctx, name, recs, log)
		go func() { errc <- srv.Serve(lis) }()
		go func() { <-ctx.Done(); srv.Stop() }()
		log.Info("serving a router's first dump", "router", name, "addr", lis.Addr().String())
	}
	select {
	case <-ctx.Done():
		return nil
	case err := <-errc:
		return err
	}
}

// serve answers each subscription for router with its first dump, then holds
// the stream open until the client goes.
func serve(ctx context.Context, router string, recs []slapi.Record, log *slog.Logger) *grpc.Server {
	s := slapitest.New()
	srv := grpc.NewServer()
	s.Register(srv)
	go func() {
		for {
			select {
			case sub := <-s.Subscriptions():
				if _, err := sub.SendDump(recs, router); err != nil {
					log.Error("sending the dump", "router", router, "error", err)
					sub.Close(err)
					continue
				}
				log.Info("sent the first dump", "router", router)
			case <-ctx.Done():
				return
			}
		}
	}()
	return srv
}
