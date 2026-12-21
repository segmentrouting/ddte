// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package devauth holds the dev-mode client credential shared by DDTE's
// components: a static bearer token sent with every call.
package devauth

import (
	"context"

	"google.golang.org/grpc/credentials"
)

// Token sends a bearer token with every call. Dev mode only: the token
// travels in clear text unless the connection is secured, which is why
// RequireTransportSecurity says no and each component's configuration refuses
// a non-loopback peer without an explicit override.
type Token string

// GetRequestMetadata implements credentials.PerRPCCredentials.
func (t Token) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(t)}, nil
}

// RequireTransportSecurity implements credentials.PerRPCCredentials.
func (Token) RequireTransportSecurity() bool { return false }

var _ credentials.PerRPCCredentials = Token("")
