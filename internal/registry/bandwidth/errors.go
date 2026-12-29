// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package bandwidth

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// failure is a gRPC status with an ErrorDetail, as the API describes: a unary
// call that fails carries the reason in its status details. A request the
// registry cannot grant for lack of bandwidth is not a failure; it is a
// Refusal in the response.
func failure(code codes.Code, reason commonpb.Reason, msg string) error {
	st := status.New(code, msg)
	if withDetail, err := st.WithDetails(&commonpb.ErrorDetail{Reason: reason, Message: msg}); err == nil {
		st = withDetail
	}
	return st.Err()
}

// invalid is a malformed request: INVALID_ARGUMENT, REASON_INVALID_REQUEST.
func invalid(msg string) error {
	return failure(codes.InvalidArgument, commonpb.Reason_REASON_INVALID_REQUEST, msg)
}

// notFound is a request that names a reservation the registry does not hold:
// NOT_FOUND, REASON_INVALID_REQUEST.
func notFound(msg string) error {
	return failure(codes.NotFound, commonpb.Reason_REASON_INVALID_REQUEST, msg)
}

// alreadyExists is a Reserve for an owner that already holds a reservation:
// ALREADY_EXISTS, REASON_INVALID_REQUEST. Resize or Move changes it.
func alreadyExists(msg string) error {
	return failure(codes.AlreadyExists, commonpb.Reason_REASON_INVALID_REQUEST, msg)
}

// unimplemented is a feature the registry does not offer yet.
func unimplemented(msg string) error {
	return failure(codes.Unimplemented, commonpb.Reason_REASON_UNIMPLEMENTED, msg)
}

// busy is a request that could not settle its locks after maxAttempts tries.
// The caller may retry.
func busy() error {
	return status.Error(codes.Aborted, "the registry could not lock the links this request needs; retry")
}

// unavailable is a registry that is shutting down: UNAVAILABLE, so the caller
// retries against the instance that replaces it.
func unavailable(msg string) error {
	return status.Error(codes.Unavailable, msg)
}
