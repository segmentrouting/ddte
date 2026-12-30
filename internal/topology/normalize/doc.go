// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package normalize turns raw topology records into the normalized elements of
// ddte.topology: nodes, links, prefixes, their advertisements, BGP speakers
// and BGP peering links. It does not know where a record came from. A decoder
// for each kind of source (GoBMP JSON in internal/topology/gobmp, Service Layer
// messages later) turns its messages into the records in this package and
// hands them to a Normalizer.
//
// It applies the rules in docs/notes/jalapeno-graph-mapping.md: one Node per
// router across IS-IS levels, links held until both nodes exist, missing
// measurements left unset, every prefix kept and classified, and BGP peering
// merged from EPE links and BGP sessions. MT IDs are masked to their low 12
// bits (the high bits of the 16-bit field are flags, such as the A flag of
// RFC 9552 section 5.2.1.1).
//
// The Normalizer keeps each source's records in an internal/topology/sources
// Tracker, keyed by the finest identity at which a source's record replaces
// its earlier one: an IS-IS level's record of a node, of a link, one SID, one
// advertisement. Merging the records for one element (the two IS-IS levels)
// stays here. The elements are rebuilt from the records the tracker reports as
// winning, so the result does not depend on the order messages arrive in.
//
// This is DDTE code: the TE agent embeds it, so it never imports the platform
// or the GoBMP decoder.
package normalize
