// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package dataset reads and writes recorded BGP-LS datasets: one JSON Lines
// file of GoBMP messages per topic, plus a manifest of the counts a correct
// load must produce. The replay collector publishes these files, and tests
// compare the topology service's graph with the manifest.
package dataset
