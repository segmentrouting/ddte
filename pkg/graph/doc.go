// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package graph is the in-memory multi-topology graph, built from a topology
// snapshot plus the sequenced changes that follow it.
//
// A Graph holds the IGP routers and links. From it, Topology derives the graph
// a router computes over for one multi-topology and one algorithm: algorithm 0
// is every router and every link of the MT, a Flex-Algo is its member routers
// and the links its definition admits (RFC 9350). Flex-Algo topologies are
// never stored; they are derived on demand from the Node and Link elements.
//
// A Topology is immutable and may be shared between goroutines. Constrain
// returns a narrower one, which is how a constraint profile is applied.
package graph
