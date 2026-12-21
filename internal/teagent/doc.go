// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package teagent is the TE agent: it serves the Endpoint API and answers a
// request by running the computation library over an in-memory topology.
//
// The agent is stateless in the sense that matters: everything it holds
// (paths, leases, the class cache) is rebuilt from the topology feed and from
// the endpoints' Replay. Resolver turns endpoint addresses into routers;
// Service is the EndpointService server (the session stream and the unary
// forms), its lease table, its path-class cache and its identity interceptor.
package teagent
