// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package slapitest

import (
	"context"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/test/bufconn"
)

// Memory is a Server on an in-memory listener.
type Memory struct {
	*Server
	lis *bufconn.Listener
	srv *grpc.Server
}

// NewMemory starts a Server on an in-memory listener. Stop it when done.
func NewMemory() *Memory {
	m := &Memory{Server: New(), lis: bufconn.Listen(1 << 20), srv: grpc.NewServer()}
	m.Register(m.srv)
	go func() { _ = m.srv.Serve(m.lis) }()
	return m
}

// Dial is the dial option that reaches the server. Name the address with the
// "passthrough:///" scheme, or the resolver finds nothing to dial.
func (m *Memory) Dial() grpc.DialOption {
	return grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return m.lis.DialContext(ctx) })
}

// Stop shuts the server down, closing every connection at once, as a router
// that goes away does.
func (m *Memory) Stop() { m.srv.Stop() }
