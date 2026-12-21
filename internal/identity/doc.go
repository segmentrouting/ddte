// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package identity is the identity and policy service. In v0.1 it runs in dev
// mode only: a static policy file maps static tokens to principals. It
// implements the internal IdentityService and a gRPC interceptor that
// authenticates every call once, so the v1 Envoy gateway can later supply a
// verified identity in place of a token without changing the services.
package identity
