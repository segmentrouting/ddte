// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package bandwidth is ddte-registry's bandwidth registry: it admits
// reservations on every link of a path or none, with priorities and
// preemption, in one database transaction. It works on links and amounts only;
// it reads no topology and never sees a segment list.
package bandwidth

import "github.com/segmentrouting/ddte/internal/registry/caller"

// Bounds on what a request may carry. They keep one request from locking or
// storing an unreasonable amount, and are checked at the API boundary.
const (
	// MaxLinksPerRequest is the most links one request may name. A path is a
	// few dozen links; a weighted reservation sums several paths onto one list.
	MaxLinksPerRequest = 512
	// MaxLinkKeyBytes is the longest link key accepted. Keys name a domain, a
	// topology, both nodes and both interfaces.
	MaxLinkKeyBytes = 1024
	// MaxBandwidthBps is the largest amount on a link, and the largest
	// capacity a report may state: 2^50 bit/s, over a petabit per second.
	MaxBandwidthBps = uint64(1) << 50
	// MaxConfirmOwners is the most owners one Confirm may list.
	MaxConfirmOwners = 10000
	// MaxAgentNameBytes is the longest caller name recorded.
	MaxAgentNameBytes = caller.MaxAgentNameBytes
	// Priorities run from 0 (strongest) to MaxPriority (weakest).
	MaxPriority = 7
	// maxAttempts is how many times a request widens its set of locked links
	// and tries again, when the reservations it preempts hold links it had not
	// locked yet.
	maxAttempts = 8
)
