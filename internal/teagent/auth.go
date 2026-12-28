// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"

	identitypb "github.com/segmentrouting/ddte/api/gen/go/ddte/identity/v1alpha1"
)

type principalKey struct{}

// authTimeout bounds one call to the identity service, so a slow identity
// service cannot hold every endpoint call open.
const authTimeout = 5 * time.Second

// Authenticator is the single place an endpoint's identity is established. It
// reads a bearer token from the "authorization" metadata and has the identity
// service resolve it to a principal, which later code reads from the context.
// The tenant is the principal's, never a request field. A production gateway
// replaces this one type with one that trusts a verified identity.
type Authenticator struct {
	identity identitypb.IdentityServiceClient
	log      *slog.Logger
}

// NewAuthenticator returns an Authenticator over an identity client.
func NewAuthenticator(id identitypb.IdentityServiceClient, log *slog.Logger) *Authenticator {
	if log == nil {
		log = slog.Default()
	}
	return &Authenticator{identity: id, log: log}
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
	tok := bearerToken(ctx)
	if tok == "" {
		return nil, status.Error(codes.Unauthenticated, "a bearer token is required")
	}
	cctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	resp, err := a.identity.Authenticate(cctx, &identitypb.AuthenticateRequest{
		Credential: &identitypb.Credential{Kind: &identitypb.Credential_StaticToken{StaticToken: tok}},
	})
	if err != nil {
		if status.Code(err) == codes.Unauthenticated {
			return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
		}
		// Neither the token nor the identity service's error text is passed on.
		a.log.Warn("identity service unavailable", "code", status.Code(err))
		return nil, status.Error(codes.Unavailable, "authentication is unavailable")
	}
	if resp.GetPrincipal().GetPrincipalId() == "" {
		return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
	}
	return context.WithValue(ctx, principalKey{}, resp.GetPrincipal()), nil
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
