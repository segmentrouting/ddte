// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package slapi

import (
	"context"
	"crypto/tls"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"

	sl "github.com/segmentrouting/dsdn/third_party/cisco-service-layer/gen/go"
)

// Stream is an open subscription.
type Stream interface {
	// Recv returns the next message, or an error when the stream ends.
	Recv() (*sl.SLBgplsTopoNotifMsg, error)
	// Close ends the subscription and releases the connection.
	Close() error
}

// Subscriber opens subscriptions to one router.
type Subscriber interface {
	Subscribe(ctx context.Context) (Stream, error)
}

// GRPCSubscriber subscribes over gRPC. A nil TLS means plaintext, which the
// configuration allows only for labs.
type GRPCSubscriber struct {
	Addr string
	TLS  *tls.Config
	// Username and Password, when set, are sent as the "username" and
	// "password" call metadata that IOS XR's gRPC servers check. They are never
	// logged or included in errors.
	Username, Password string
	// Dial, if set, replaces the default dialer; tests use it to reach an
	// in-memory server.
	Dial []grpc.DialOption
}

// Subscribe opens SLBgplsTopoNotifStream with an empty match filter, which asks
// for everything.
func (g GRPCSubscriber) Subscribe(ctx context.Context) (Stream, error) {
	creds := credentials.TransportCredentials(insecure.NewCredentials())
	if g.TLS != nil {
		creds = credentials.NewTLS(g.TLS)
	}
	opts := append([]grpc.DialOption{grpc.WithTransportCredentials(creds)}, g.Dial...)
	conn, err := grpc.NewClient(g.Addr, opts...)
	if err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", g.Addr, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	if g.Username != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "username", g.Username, "password", g.Password)
	}
	st, err := sl.NewSLBgplsTopoClient(conn).SLBgplsTopoNotifStream(ctx, &sl.SLBgplsTopoNotifReqMsg{})
	if err != nil {
		cancel()
		_ = conn.Close()
		return nil, fmt.Errorf("subscribing on %s: %w", g.Addr, err)
	}
	return &grpcStream{st: st, cancel: cancel, conn: conn}, nil
}

type grpcStream struct {
	st     sl.SLBgplsTopo_SLBgplsTopoNotifStreamClient
	cancel context.CancelFunc
	conn   *grpc.ClientConn
}

func (s *grpcStream) Recv() (*sl.SLBgplsTopoNotifMsg, error) { return s.st.Recv() }

func (s *grpcStream) Close() error {
	s.cancel()
	return s.conn.Close()
}
