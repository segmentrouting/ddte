// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

package teagent

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// apiError is a failure the Endpoint API reports. One with a Reason travels in
// the response body (PathResponse.error), so the Session stream stays open;
// one without (the agent is starting, the identity service is down) has only a
// gRPC code, and ends a unary call with that status.
type apiError struct {
	Reason     commonpb.Reason
	Code       codes.Code
	Message    string
	RequiredSD uint32
}

func (e *apiError) Error() string { return e.Message }

func (e *apiError) detail() *commonpb.ErrorDetail {
	return &commonpb.ErrorDetail{Reason: e.Reason, Message: e.Message, RequiredSidDepth: e.RequiredSD}
}

// status is the error as a gRPC status, with the ErrorDetail attached when
// there is a reason to report.
func (e *apiError) status() error {
	st := status.New(e.Code, e.Message)
	if e.Reason != commonpb.Reason_REASON_UNSPECIFIED {
		if withDetail, err := st.WithDetails(e.detail()); err == nil {
			st = withDetail
		}
	}
	return st.Err()
}

func invalid(msg string) *apiError {
	return reasoned(commonpb.Reason_REASON_INVALID_REQUEST, codes.InvalidArgument, msg)
}

func exhausted(msg string) *apiError {
	return reasoned(commonpb.Reason_REASON_RESOURCE_EXHAUSTED, codes.ResourceExhausted, msg)
}

func unavailable(msg string) *apiError {
	return &apiError{Code: codes.Unavailable, Message: msg}
}

func reasoned(r commonpb.Reason, c codes.Code, msg string) *apiError {
	return &apiError{Reason: r, Code: c, Message: msg}
}

// outOfPolicy never says which rule denied the request.
func outOfPolicy() *apiError {
	return reasoned(commonpb.Reason_REASON_OUT_OF_POLICY, codes.PermissionDenied, "request is outside policy")
}

func noPath(msg string) *apiError {
	return reasoned(commonpb.Reason_REASON_NO_PATH, codes.NotFound, msg)
}
