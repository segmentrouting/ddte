// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DSDN Authors

// Package slapi is the Service Layer collector: it subscribes to an IOS XR
// router's BGP-LS topology stream and forwards each message, unchanged, to NATS
// JetStream and to an optional capture file. It normalizes nothing; the topology
// service's adapter does that. This package and cmd/dsdn-collector-slapi are the
// only code that imports the vendored Service Layer types.
package slapi
