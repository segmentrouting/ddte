// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"log/slog"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
	"github.com/segmentrouting/ddte/internal/policy"
)

type principalKey struct{}

// Authenticator is the single place an endpoint's identity is established, and
// it asks no other service. On a TLS connection the caller is the principal the
// held policy maps the verified client certificate to. In dev mode, and only on
// a connection without TLS, a bearer token in the "authorization" metadata is
// resolved by hash against the same policy. The tenant is the principal's,
// never a request field. A principal with the agent role is refused: it is a
// TE agent's identity toward the registry, not an endpoint's. Streams are
// authenticated once, when they open, so a policy change reaches an open
// stream at its next request, not at once.
type Authenticator struct {
	policy PolicySource
	dev    bool
	log    *slog.Logger
}

// NewAuthenticator returns an Authenticator over the agent's policy. Static
// tokens are honored only if dev is set.
func NewAuthenticator(src PolicySource, dev bool, log *slog.Logger) *Authenticator {
	if log == nil {
		log = slog.Default()
	}
	return &Authenticator{policy: src, dev: dev, log: log}
}

// Unary is a grpc.UnaryServerInterceptor.
func (a *Authenticator) Unary(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	ctx, err := a.authenticate(ctx)
	if err != nil {
		return nil, err
	}
	return h(ctx, req)
}

// Stream is a grpc.StreamServerInterceptor. The stream is authenticated once,
// when it opens.
func (a *Authenticator) Stream(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
	ctx, err := a.authenticate(ss.Context())
	if err != nil {
		return err
	}
	return h(srv, &principalStream{ServerStream: ss, ctx: ctx})
}

type principalStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (p *principalStream) Context() context.Context { return p.ctx }

func (a *Authenticator) authenticate(ctx context.Context) (context.Context, error) {
	pol := a.policy.Current()
	if pol == nil {
		return nil, status.Error(codes.Unavailable, "authentication is unavailable: no policy is held")
	}
	c, ok := a.identify(ctx, pol)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
	}
	if c.Agent {
		return nil, outOfPolicy().status()
	}
	return context.WithValue(ctx, principalKey{}, c.Principal), nil
}

// identify resolves the connection's credential. The certificate is the only
// credential on a TLS connection: a bearer token sent over one is ignored.
// Neither the credential nor the reason it failed is reported or logged.
func (a *Authenticator) identify(ctx context.Context, pol *policy.Policy) (policy.Caller, bool) {
	if p, ok := peer.FromContext(ctx); ok {
		if ti, ok := p.AuthInfo.(credentials.TLSInfo); ok {
			chains := ti.State.VerifiedChains
			if len(chains) == 0 || len(chains[0]) == 0 {
				return policy.Caller{}, false
			}
			c, err := pol.AuthenticateCertificate(chains[0][0])
			return c, err == nil
		}
	}
	if !a.dev {
		return policy.Caller{}, false
	}
	return pol.Authenticate(bearerToken(ctx))
}

// bearerToken returns the token from "authorization: Bearer <token>", or "".
func bearerToken(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return ""
	}
	for _, v := range md.Get("authorization") {
		if tok, found := strings.CutPrefix(v, "Bearer "); found {
			return tok
		}
	}
	return ""
}

// callerOf returns the principal the interceptor authenticated. A call that
// reaches a handler without one means the interceptor is missing, which is a
// wiring error and is refused.
func (s *Service) callerOf(ctx context.Context) (*commonpb.Principal, error) {
	p, ok := ctx.Value(principalKey{}).(*commonpb.Principal)
	if !ok || p == nil {
		return nil, status.Error(codes.Unauthenticated, "not authenticated")
	}
	return p, nil
}
