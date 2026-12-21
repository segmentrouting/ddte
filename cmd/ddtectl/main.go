// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Command ddtectl is the DDTE command-line tool: topology, attributes,
// constraint profiles and path requests. v0.1 is dev mode only.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/segmentrouting/ddte/internal/ctl"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := ctl.Run(ctx, os.Args[1:], ctl.Options{Getenv: os.Getenv, Out: os.Stdout, Err: os.Stderr, ReadFile: os.ReadFile})
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			fmt.Fprintln(os.Stderr, "ddtectl:", err)
		}
		stop()
		os.Exit(1)
	}
}
