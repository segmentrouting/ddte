// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package solvers holds the path solvers: shortest path, and shortest path
// through required routers, over a graph.Topology.
//
// A constrained shortest path is the same solver run on a constrained topology
// (graph.Topology.Constrain), so there is one implementation, and the solver
// knows nothing about constraint profiles. Solvers return every optimal path,
// ordered by rule 10 of the encoding rules, so the first is the one every
// implementation chooses and the rest are the equal-cost alternatives.
//
// Solvers run on the request path, in process: they take no locks and do no
// I/O, and a Topology is immutable, so many solves can share one.
package solvers
