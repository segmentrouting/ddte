// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

package wante

import (
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/dsdn/api/gen/go/dsdn/common/v1alpha1"
)

// apiError is a failure the Endpoint API reports. A failure with a Reason
// travels in the response body (PathResponse.error), as the API says; one
// without (a malformed request, a quota) has only a gRPC code, and travels as
// that status on the unary forms and as an ErrorDetail with an unspecified
// reason on the stream.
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

func (e *apiError) status() error { return status.Error(e.Code, e.Message) }

func invalid(msg string) *apiError {
	return &apiError{Code: codes.InvalidArgument, Message: msg}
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
