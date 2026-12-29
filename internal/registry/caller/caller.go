// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package caller is what the registry's services share about who is calling
// and how a failed call is reported. Until the registry authenticates callers
// (roadmap 20, package 6) the identity is the dev-mode name the caller gives;
// after that it comes from the certificate, and only this package changes.
package caller

import (
	"context"
	"strings"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	commonpb "github.com/segmentrouting/ddte/api/gen/go/ddte/common/v1alpha1"
)

// AgentMetadata is the gRPC metadata key a caller names itself in. It is the
// dev-mode identity, trusted as stated.
const AgentMetadata = "x-ddte-agent"

// DevAgent is the identity recorded when a caller gives none.
const DevAgent = "dev"

// MaxAgentNameBytes is the longest caller name recorded.
const MaxAgentNameBytes = 128

// Identity is the calling agent's identity: the dev-mode metadata value if it
// is a short printable string, else DevAgent.
func Identity(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	v := md.Get(AgentMetadata)
	if len(v) == 0 {
		return DevAgent
	}
	name := strings.TrimSpace(v[0])
	if name == "" || len(name) > MaxAgentNameBytes {
		return DevAgent
	}
	for _, r := range name {
		if r > unicode.MaxASCII || !unicode.IsPrint(r) {
			return DevAgent
		}
	}
	return name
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
