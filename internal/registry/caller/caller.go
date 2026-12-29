// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package caller is what the registry's services share about who is calling
// and how a failed call is reported. The registry's interceptor authenticates
// every call (from the verified client certificate, or in dev mode a static
// token), checks the method's role, and puts the Caller in the context; the
// services read it here and never see a credential.
package caller

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// Caller is an authenticated caller.
type Caller struct {
	// ID is the principal's ID from the policy file.
	ID string
	// Operator and Agent are the principal's roles.
	Operator, Agent bool
}

type key struct{}

// NewContext returns ctx carrying c. The interceptor does this once the
// caller is authenticated; tests use it to call a service directly.
func NewContext(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, key{}, c)
}

// FromContext returns the authenticated caller.
func FromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(key{}).(Caller)
	return c, ok
}

// Identity is the calling principal's ID, or "" for a call that was not
// authenticated, which the interceptor never lets reach a service.
func Identity(ctx context.Context) string {
	c, _ := FromContext(ctx)
	return c.ID
}

// Failure is a gRPC status with an ErrorDetail, as the API describes: a unary
// call that fails carries the reason in its status details.
func Failure(code codes.Code, reason commonpb.Reason, msg string) error {
	st := status.New(code, msg)
	if withDetail, err := st.WithDetails(&commonpb.ErrorDetail{Reason: reason, Message: msg}); err == nil {
		st = withDetail
	}
	return st.Err()
}

// Invalid is a malformed request: INVALID_ARGUMENT, REASON_INVALID_REQUEST.
func Invalid(msg string) error {
	return Failure(codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST, msg)
}
