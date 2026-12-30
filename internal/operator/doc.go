// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package operator implements the v0.1 subset of the Operator API: the
// attribute registry. State is held in memory in this version; the topology
// service (WP3) moves it to Postgres behind the Store.
//
// Intent templates and the color map are not here: ddte-registry serves them
// (internal/registry/templates).
package operator
