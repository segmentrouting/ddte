// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package runner runs a component's loops and gRPC server together, so every
// binary stops the same way: the first failure stops the rest.
package runner

import (
	"context"
	"errors"
	"net"

	"google.golang.org/grpc"
)

// ServeGRPC serves srv on lis until ctx ends, then stops it gracefully.
func ServeGRPC(ctx context.Context, srv *grpc.Server, lis net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- srv.Serve(lis) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		srv.GracefulStop()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return err
		}
		return nil
	}
}

// RunAll runs the loops together. The first to fail stops the rest, and its
// error is returned once they have all ended; a clean end of ctx returns nil.
func RunAll(ctx context.Context, runners []func(context.Context) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errs := make(chan error, len(runners))
	for _, r := range runners {
		go func() { errs <- r(ctx) }()
	}
	var first error
	for range runners {
		if err := <-errs; err != nil && !errors.Is(err, context.Canceled) && first == nil {
			first = err
			cancel()
		}
	}
	return first
}
