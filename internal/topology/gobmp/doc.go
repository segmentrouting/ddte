// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package gobmp is the topology adapter for GoBMP messages (BGP-LS, BMP peer
// and, later, unicast and VPN prefixes). It applies the rules in
// docs/notes/jalapeno-graph-mapping.md: one Node per router across IS-IS
// levels, links held until both nodes exist, missing measurements left unset,
// every prefix kept and classified, and BGP peering merged from EPE links and
// BMP peer messages.
package gobmp
