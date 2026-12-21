// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package identity

import (
	"context"
	"log/slog"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type callerKey struct{}

// CallerFromContext returns the caller the interceptor authenticated.
func CallerFromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

// InterceptorOptions selects which services skip authentication and which
// need the operator role. Entries are full-method prefixes such as
// "/ddte.operator.v1alpha1.".
type InterceptorOptions struct {
	// Public methods are served without a token. The internal IdentityService
	// is listed here: its Authenticate call is how a credential is checked,
	// and in v1 it is reachable only over mTLS between components.
	Public []string
	// OperatorOnly methods need a principal whose policy entry has operator.
	OperatorOnly []string
}

// Interceptor is the single place a request's identity is extracted. It reads
// a bearer token from the "authorization" metadata, so the v1 gateway can
// replace this one type with one that trusts a verified identity header.
type Interceptor struct {
	policy *Policy
	opts   InterceptorOptions
	log    *slog.Logger
}

// NewInterceptor returns an Interceptor over a policy.
func NewInterceptor(p *Policy, opts InterceptorOptions, log *slog.Logger) *Interceptor {
	return &Interceptor{policy: p, opts: opts, log: log}
}

// Unary is a grpc.UnaryServerInterceptor.
func (i *Interceptor) Unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
	ctx, err := i.check(ctx, info.FullMethod)
	if err != nil {
		return nil, err
	}
	return h(ctx, req)
}

// Stream is a grpc.StreamServerInterceptor.
func (i *Interceptor) Stream(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, h grpc.StreamHandler) error {
	ctx, err := i.check(ss.Context(), info.FullMethod)
	if err != nil {
		return err
	}
	return h(srv, &wrappedStream{ServerStream: ss, ctx: ctx})
}

type wrappedStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedStream) Context() context.Context { return w.ctx }

func (i *Interceptor) check(ctx context.Context, method string) (context.Context, error) {
	if hasPrefix(i.opts.Public, method) {
		return ctx, nil
	}
	c, ok := i.policy.Authenticate(bearer(ctx))
	if !ok {
		i.log.Warn("unauthenticated call", "method", method)
		return nil, status.Error(codes.Unauthenticated, "credential does not resolve")
	}
	if hasPrefix(i.opts.OperatorOnly, method) && !c.Operator {
		i.log.Info("operator call denied", "principal_id", c.Principal.GetPrincipalId(), "method", method)
		return nil, OutOfPolicy()
	}
	return context.WithValue(ctx, callerKey{}, c), nil
}

func hasPrefix(prefixes []string, method string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(method, p) {
			return true
		}
	}
	return false
}

// bearer returns the token from "authorization: Bearer <token>", or "".
func bearer(ctx context.Context) string {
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
