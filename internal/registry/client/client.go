// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package client is the TE agent's view of ddte-registry: the bandwidth and
// group services and the two watch streams, behind one interface (Registry),
// so the agent imports this package and never the server. Package fake, below
// it, implements the same interface in memory for tests, and the contract
// tests run one table of behaviors against both it and the real registry, so
// the fake cannot drift from the server.
//
// Unary calls return gRPC errors unchanged: a caller that needs the reason
// reads it from the status details (internal/registry/caller documents them).
// A refusal for lack of bandwidth is not an error but a Refusal in the
// response, naming the links and what they have available.
package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	registrypb "github.com/segmentrouting/ddte/api/gen/go/ddte/registry/v1alpha1"
	"github.com/segmentrouting/ddte/internal/config"
	"github.com/segmentrouting/ddte/internal/devauth"
	"github.com/segmentrouting/ddte/internal/mtls"
)

// Registry is what an agent asks of the registry. *Client implements it over
// gRPC and fake.Registry in memory.
type Registry interface {
	Reserve(ctx context.Context, req *registrypb.ReserveRequest) (*registrypb.ReserveResponse, error)
	Resize(ctx context.Context, req *registrypb.ResizeRequest) (*registrypb.ResizeResponse, error)
	Move(ctx context.Context, req *registrypb.MoveRequest) (*registrypb.MoveResponse, error)
	Release(ctx context.Context, req *registrypb.ReleaseRequest) (*registrypb.ReleaseResponse, error)
	// Confirm says which of the owners' reservations the registry holds.
	Confirm(ctx context.Context, req *registrypb.ConfirmRequest) (*registrypb.ConfirmResponse, error)

	Designate(ctx context.Context, req *registrypb.DesignateRequest) (*registrypb.DesignateResponse, error)
	Renew(ctx context.Context, req *registrypb.RenewRequest) (*registrypb.RenewResponse, error)
	GetDesignation(ctx context.Context, req *registrypb.GetDesignationRequest) (*registrypb.GetDesignationResponse, error)

	// WatchAvailable calls onUpdate for every message of the availability
	// stream until ctx ends, and returns ctx's error. The stream starts with a
	// snapshot, and so does every stream the client opens again after losing
	// one: a message with Snapshot set replaces what the caller holds.
	//
	// A lost stream is opened again with backoff. onLive (which may be nil) is
	// called each time a subscription goes live, before any of its messages
	// are delivered: with a nil cause the first time, and after each reconnect
	// with the error that ended the previous stream.
	WatchAvailable(ctx context.Context, onUpdate func(*registrypb.WatchAvailableResponse), onLive func(cause error)) error

	// WatchPreemptions is the same for the notices of reservations the registry
	// released without the holder asking. Notices are not replayed, so when
	// onLive reports a reconnect (a non-nil cause) the caller must Confirm every
	// reservation it holds and treat the ones the registry reports missing as
	// released (docs/design/registry.md, Availability). Confirming from onLive is
	// safe: the subscription is already live, so nothing released after the
	// Confirm is lost. Confirming on the first call is harmless too.
	WatchPreemptions(ctx context.Context, onNotice func(*registrypb.WatchPreemptionsResponse), onLive func(cause error)) error
}

// Options tunes a Client. The zero value is usable.
type Options struct {
	// Log receives a line when a stream is lost. It never receives a token,
	// a key or a certificate: only the stream's name, the error and the delay.
	Log *slog.Logger
	// MinBackoff and MaxBackoff bound the wait before a lost stream is opened
	// again. The wait doubles from the minimum, and starts over once a stream
	// is live. The defaults are 1s and 30s.
	MinBackoff, MaxBackoff time.Duration
	// Sleep waits d or until ctx ends; tests replace it so they never sleep.
	Sleep func(ctx context.Context, d time.Duration) error
}

const (
	defaultMinBackoff = time.Second
	defaultMaxBackoff = 30 * time.Second
)

// Client is a Registry over gRPC.
type Client struct {
	bw     registrypb.BandwidthServiceClient
	grp    registrypb.GroupServiceClient
	opts   Options
	closer func() error
}

var _ Registry = (*Client)(nil)

// New returns a Client over a connection the caller dialed and closes.
func New(conn grpc.ClientConnInterface, opts Options) *Client {
	return &Client{bw: registrypb.NewBandwidthServiceClient(conn), grp: registrypb.NewGroupServiceClient(conn), opts: opts.withDefaults()}
}

func (o Options) withDefaults() Options {
	if o.Log == nil {
		o.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if o.MinBackoff <= 0 {
		o.MinBackoff = defaultMinBackoff
	}
	if o.MaxBackoff < o.MinBackoff {
		o.MaxBackoff = max(defaultMaxBackoff, o.MinBackoff)
	}
	return o
}

// DialConfig says how to reach the registry.
type DialConfig struct {
	// TLS is the agent's client certificate, key and the CA that signed the
	// registry's certificate. The registry maps the certificate to a principal
	// with the agent role.
	TLS mtls.Files
	// DevToken is the dev-mode static token, used only when TLS is not set. It
	// travels in clear text, so it is refused for a non-loopback address
	// unless AllowNonLoopback is set. It is never logged.
	DevToken         string
	AllowNonLoopback bool
}

// Dial connects to the registry at addr and returns a Client; Close releases
// the connection.
func Dial(addr string, cfg DialConfig, opts Options) (*Client, error) {
	var creds []grpc.DialOption
	switch {
	case cfg.TLS.Set():
		tc, err := mtls.Client(cfg.TLS)
		if err != nil {
			return nil, fmt.Errorf("registry client TLS: %w", err)
		}
		creds = append(creds, grpc.WithTransportCredentials(credentials.NewTLS(tc)))
	case cfg.DevToken != "":
		if !cfg.AllowNonLoopback && !config.IsLoopback(hostOf(addr)) {
			return nil, fmt.Errorf("%s is not a loopback address; dev mode sends the token in clear text", addr)
		}
		creds = append(creds, grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithPerRPCCredentials(devauth.Token(cfg.DevToken)))
	default:
		return nil, errors.New("registry client needs TLS files or a dev-mode token")
	}
	conn, err := grpc.NewClient(addr, creds...)
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", addr, err)
	}
	c := New(conn, opts)
	c.closer = conn.Close
	return c, nil
}

func hostOf(addr string) string {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			h := addr[:i]
			if len(h) > 1 && h[0] == '[' {
				h = h[1 : len(h)-1]
			}
			return h
		}
	}
	return addr
}

// Close releases the connection Dial opened. It does nothing for a Client made
// by New.
func (c *Client) Close() error {
	if c.closer == nil {
		return nil
	}
	return c.closer()
}

// Reserve reserves bandwidth on every link of the request or none.
func (c *Client) Reserve(ctx context.Context, req *registrypb.ReserveRequest) (*registrypb.ReserveResponse, error) {
	return c.bw.Reserve(ctx, req)
}

// Resize changes the amount on every link of a reservation, atomically.
func (c *Client) Resize(ctx context.Context, req *registrypb.ResizeRequest) (*registrypb.ResizeResponse, error) {
	return c.bw.Resize(ctx, req)
}

// Move changes which links a reservation is on, make before break.
func (c *Client) Move(ctx context.Context, req *registrypb.MoveRequest) (*registrypb.MoveResponse, error) {
	return c.bw.Move(ctx, req)
}

// Release releases a reservation. It succeeds if the owner holds none.
func (c *Client) Release(ctx context.Context, req *registrypb.ReleaseRequest) (*registrypb.ReleaseResponse, error) {
	return c.bw.Release(ctx, req)
}

// Confirm says which of the owners' reservations the registry holds.
func (c *Client) Confirm(ctx context.Context, req *registrypb.ConfirmRequest) (*registrypb.ConfirmResponse, error) {
	return c.bw.Confirm(ctx, req)
}

// Designate makes the caller the group's designated agent if it has none.
func (c *Client) Designate(ctx context.Context, req *registrypb.DesignateRequest) (*registrypb.DesignateResponse, error) {
	return c.grp.Designate(ctx, req)
}

// Renew extends the caller's designation.
func (c *Client) Renew(ctx context.Context, req *registrypb.RenewRequest) (*registrypb.RenewResponse, error) {
	return c.grp.Renew(ctx, req)
}

// GetDesignation returns the group's designated agent, if any.
func (c *Client) GetDesignation(ctx context.Context, req *registrypb.GetDesignationRequest) (*registrypb.GetDesignationResponse, error) {
	return c.grp.GetDesignation(ctx, req)
}

// WatchAvailable streams per-link availability, reconnecting as Registry says.
func (c *Client) WatchAvailable(ctx context.Context, onUpdate func(*registrypb.WatchAvailableResponse), onLive func(error)) error {
	return Watch(ctx, c.opts, "available", func(ctx context.Context) (Stream[registrypb.WatchAvailableResponse], error) {
		s, err := c.bw.WatchAvailable(ctx, &registrypb.WatchAvailableRequest{})
		return grpcStream[registrypb.WatchAvailableResponse]{s}, err
	}, onUpdate, onLive)
}

// WatchPreemptions streams the notices of released reservations, reconnecting
// as Registry says.
func (c *Client) WatchPreemptions(ctx context.Context, onNotice func(*registrypb.WatchPreemptionsResponse), onLive func(error)) error {
	return Watch(ctx, c.opts, "preemptions", func(ctx context.Context) (Stream[registrypb.WatchPreemptionsResponse], error) {
		s, err := c.bw.WatchPreemptions(ctx, &registrypb.WatchPreemptionsRequest{})
		return grpcStream[registrypb.WatchPreemptionsResponse]{s}, err
	}, onNotice, onLive)
}

// Stream is one open watch stream. Live blocks until the server says the
// subscription is live (gRPC: the response headers) or the stream fails;
// Recv returns the next message or the error that ended the stream.
type Stream[T any] interface {
	Live() error
	Recv() (*T, error)
}

// grpcStream adapts a gRPC server stream. The server sends headers as soon as
// the subscription is live, so waiting for them is how the client knows.
type grpcStream[T any] struct {
	s interface {
		grpc.ClientStream
		Recv() (*T, error)
	}
}

// Live waits for the headers. A stream the server refused ends with only
// trailers, which Header reports as no metadata and no error; the status is
// then in what Recv returns, and returns at once because the stream is over.
func (g grpcStream[T]) Live() error {
	md, err := g.s.Header()
	if err != nil {
		return err
	}
	if md == nil {
		if _, err := g.s.Recv(); err != nil {
			return err
		}
		return errors.New("the stream sent a message before its headers")
	}
	return nil
}

func (g grpcStream[T]) Recv() (*T, error) { return g.s.Recv() }

// Watch runs one stream until ctx ends, opening it again after each loss with
// the backoff of o, and delivers its messages. It calls onLive each time a
// subscription goes live and before that stream's first message, with a nil
// cause the first time and the error that ended the previous stream after.
// The fake uses it too, so reconnecting behaves the same in tests.
func Watch[T any](ctx context.Context, o Options, name string, open func(context.Context) (Stream[T], error), deliver func(*T), onLive func(error)) error {
	o = o.withDefaults()
	backoff := o.MinBackoff
	var cause error
	everLive := false
	for {
		err := func() error {
			sctx, cancel := context.WithCancel(ctx)
			defer cancel()
			s, err := open(sctx)
			if err != nil {
				return err
			}
			if err := s.Live(); err != nil {
				return err
			}
			backoff = o.MinBackoff
			if onLive != nil {
				if !everLive {
					onLive(nil) // not a reconnect, even if earlier attempts failed
				} else {
					onLive(cause)
				}
			}
			everLive = true
			for {
				m, err := s.Recv()
				if err != nil {
					return err
				}
				deliver(m)
			}
		}()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		cause = err
		o.Log.Warn("the registry stream ended; reconnecting", "stream", name, "error", err, "in", backoff.String())
		if err := sleep(ctx, o, backoff); err != nil {
			return err
		}
		backoff = min(backoff*2, o.MaxBackoff)
	}
}

func sleep(ctx context.Context, o Options, d time.Duration) error {
	if o.Sleep != nil {
		return o.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
