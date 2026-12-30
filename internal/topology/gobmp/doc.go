// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package gobmp is the topology adapter for GoBMP messages (BGP-LS, BMP peer
// and, later, unicast and VPN prefixes). It is a decoder: it turns each JSON
// message into the records of internal/topology/normalize and hands them to a
// normalize.Normalizer, which applies the rules in
// docs/notes/jalapeno-graph-mapping.md. What is specific to GoBMP stays here:
// the JSON, the topics, BGP-LS sub-TLVs, kilobits per second, and the BMP peer
// messages, whose peer-down names a router and a remote address only.
//
// The platform's GoBMP feed is one source for the normalizer: every message,
// from every BMP router and peer, goes to it, and it never sends a Start or
// an End. This package is platform code and the TE agent never imports it.
package gobmp
