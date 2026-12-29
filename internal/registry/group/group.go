// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package group is ddte-registry's group registry: it names one designated TE
// agent for each association group of related requests, so disjoint or
// co-routed paths are computed together. The first agent to ask becomes the
// designated agent if there is none, and other agents relay requests to it. A
// designation is a lease: the holder renews it, and if it stops, the next
// agent to ask takes over.
package group

import "time"

// Bounds on what a request may carry. They are checked at the API boundary.
const (
	// MaxTenantBytes is the longest tenant accepted.
	MaxTenantBytes = 256
	// MaxGroupIDBytes is the longest association group ID accepted.
	MaxGroupIDBytes = 256
	// MaxAddressBytes is the longest agent address accepted: a DNS name is at
	// most 253 bytes, and a port and brackets for IPv6 add a few.
	MaxAddressBytes = 300
)

// Defaults for Options.
const (
	// DefaultLease is how long a designation lasts without a renewal.
	DefaultLease = 30 * time.Second
	// DefaultRetention is how long a designation that expired is kept before
	// the sweep deletes it.
	DefaultRetention = 24 * time.Hour
	// DefaultBatchSize bounds the designations deleted in one step of the
	// sweep, and is the default page size of the operator view.
	DefaultBatchSize = 100
	// MaxPageSize is the most groups one ListAssociationGroups call returns.
	MaxPageSize = 1000
)

// Options configures the group registry. A zero field takes its default.
type Options struct {
	// Lease is how long a designation lasts without a renewal. Agents are told
	// to renew at a third of it.
	Lease time.Duration
	// Retention is how long an expired designation is kept before the sweep
	// deletes it. The registry passes its event retention.
	Retention time.Duration
	// BatchSize bounds one step of the sweep.
	BatchSize int
}

func (o Options) withDefaults() Options {
	if o.Lease <= 0 {
		o.Lease = DefaultLease
	}
	if o.Retention <= 0 {
		o.Retention = DefaultRetention
	}
	if o.BatchSize <= 0 {
		o.BatchSize = DefaultBatchSize
	}
	return o
}
