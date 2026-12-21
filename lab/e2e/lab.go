// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 The DDTE Authors

// Package e2e holds what the end-to-end lab test and the checks on the lab's
// files share: the lab's addresses, the intent templates the test registers
// and the carriers it expects to see on the wire. The expected carriers are
// worked out by hand from lab/e2e/topology.yaml and params.yaml (see the
// comments on each) and checked against DDTE's own computation in a unit test,
// so the traffic test and the library cannot quietly drift apart.
package e2e

import (
	operatorpb "github.com/segmentrouting/ddte/api/gen/go/ddte/operator/v1alpha1"
)

// The lab's hosts and the destination the test sends to.
const (
	HostASource = "2001:db8:aa::2"
	HostBAddr   = "2001:db8:bb::2"
	HostANet    = "2001:db8:aa::/64"
	HostBNet    = "2001:db8:bb::/64"
)

// The intent templates the test registers, by name.
const (
	IntentTemplateLowDelay = "low-delay"
	IntentTemplateAvoidR2  = "avoid-r2"
)

// IntentTemplates returns the intent templates the test registers.
func IntentTemplates() []*operatorpb.IntentTemplate {
	return []*operatorpb.IntentTemplate{
		// Flex-Algo 128 minimizes delay, so the intent template is only a Flex-Algo
		// selection and the path is r1-r3-r4-r5 (1.5 ms) over r1-r2-r5 (10 ms).
		{Name: IntentTemplateLowDelay, FlexAlgo: 128},
		// Natural routing, but not through r2: the only path left is
		// r1-r3-r4-r5, which is not the IGP's shortest, so it takes waypoints.
		{Name: IntentTemplateAvoidR2, NodeFilter: `!(node.name in ["r2"])`},
	}
}

// What the packets must carry.
//
// Low delay: one uN, r5's in algorithm 128's block. Every router forwards it by
// algorithm 128's shortest paths, which run through r3 and r4, so the headend
// pushes a single address and no SRH (brief rule 1).
//
// Avoid r2: the path r1-r3-r4-r5 is not a shortest path in algorithm 0 (cost 30
// against 20 through r2), so it takes waypoints (brief rule 2). Two uN SIDs
// suffice: r3, then r5, because r1 reaches r3 directly and r3's shortest path to
// r5 runs through r4. They share one carrier, fc00:0:3:5::. r3 consumes its own
// uSID, which shifts the carrier, and forwards fc00:0:5:: toward r5 via r4.
const (
	CarrierLowDelay = "fc00:1:5::"
	CarrierAvoidR2  = "fc00:0:3:5::"
	// AfterR3 is the destination address r4 and r5 see in the avoid-r2 case,
	// after r3's uN shifted the carrier.
	AfterR3 = "fc00:0:5::"
)
